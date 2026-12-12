package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sgl-project/sglang-omni/Voxt/internal/llm"
	"github.com/sgl-project/sglang-omni/Voxt/internal/providers"
	"github.com/sgl-project/sglang-omni/Voxt/internal/settings"
)

// pickPolishPort tries preferred on 127.0.0.1 first and falls back to an
// OS-assigned free loopback port if another process already holds preferred.
func pickPolishPort(preferred int) int {
	if preferred > 0 {
		if ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(preferred)); err == nil {
			_ = ln.Close()
			return preferred
		}
	}
	if ln, err := net.Listen("tcp", "127.0.0.1:0"); err == nil {
		port := ln.Addr().(*net.TCPAddr).Port
		_ = ln.Close()
		return port
	}
	return preferred
}

// polishHealthPoll is how often waitPolishHealth checks /health while the
// bundled voxt_polish_cpp server boots.
var polishHealthPoll = 50 * time.Millisecond

// waitPolishHealth polls http://127.0.0.1:<port>/health directly (bypassing
// any HTTP proxy) until the server returns 200 OK, ctx ends, or procDone closes.
func waitPolishHealth(ctx context.Context, port int, procDone <-chan struct{}) bool {
	client := &http.Client{
		Timeout:   500 * time.Millisecond,
		Transport: &http.Transport{Proxy: nil},
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/health", port)
	ticker := time.NewTicker(polishHealthPoll)
	defer ticker.Stop()
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err == nil {
			if resp, rerr := client.Do(req); rerr == nil {
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					return true
				}
			}
		}
		select {
		case <-ctx.Done():
			return false
		case <-procDone:
			return false
		case <-ticker.C:
		}
	}
}

type polishEngineRun struct {
	tierID      string
	cancel      context.CancelFunc
	readyMu     sync.Mutex
	ready       chan struct{}
	readyClosed bool
	done        chan struct{}
}

func (e *polishEngineRun) readyChan() <-chan struct{} {
	e.readyMu.Lock()
	defer e.readyMu.Unlock()
	if e.ready == nil {
		e.ready = make(chan struct{})
	}
	return e.ready
}

func (e *polishEngineRun) markReady() {
	e.readyMu.Lock()
	defer e.readyMu.Unlock()
	if e.ready == nil {
		e.ready = make(chan struct{})
	}
	if !e.readyClosed {
		close(e.ready)
		e.readyClosed = true
	}
}

func (e *polishEngineRun) resetReady() {
	e.readyMu.Lock()
	defer e.readyMu.Unlock()
	if e.ready == nil || e.readyClosed {
		e.ready = make(chan struct{})
		e.readyClosed = false
	}
}

// isBundledPolishProvider reports whether p points at Utter's bundled
// voxt_polish_cpp custom provider endpoint.
func isBundledPolishProvider(p settings.Provider) bool {
	return p.ID == llm.Custom && strings.TrimRight(strings.TrimSpace(p.Endpoint), "/") == polishEndpoint
}

// waitPolishEndpoint waits for any in-flight tier switch or engine startup to
// become ready (bounded by ctx) and returns the active loopback /v1 base URL.
func (a *app) waitPolishEndpoint(ctx context.Context) (string, error) {
	for {
		a.polish.mu.Lock()
		sw := a.polish.switching
		eng := a.polish.engine
		port := a.polish.activePort
		a.polish.mu.Unlock()

		if sw != nil {
			select {
			case <-sw:
				continue
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		if eng != nil {
			readyCh := eng.readyChan()
			select {
			case <-readyCh:
			case <-eng.done:
			case <-ctx.Done():
				return "", ctx.Err()
			}
			a.polish.mu.Lock()
			if a.polish.switching != nil || (a.polish.engine != nil && a.polish.engine != eng) {
				a.polish.mu.Unlock()
				continue
			}
			// If the engine crashed and began a restart while we woke up,
			// eng.readyChan() now points to a fresh unclosed channel: loop and
			// wait for the restarted process to become healthy.
			if a.polish.engine == eng && eng.readyChan() != readyCh {
				a.polish.mu.Unlock()
				continue
			}
			port = a.polish.activePort
			a.polish.mu.Unlock()
		}
		if port <= 0 {
			return polishEndpoint, nil
		}
		return fmt.Sprintf("http://127.0.0.1:%d/v1", port), nil
	}
}

// bundledPolishChat routes Utter's bundled polish LLM calls to the active
// dynamic loopback port after waiting for any in-flight tier switch, and tells
// compose to place <glossary> in the user message because voxt_polish_cpp uses
// a pinned system prompt.
type bundledPolishChat struct {
	app        *app
	provider   settings.Provider
	key        string
	httpClient *http.Client
}

func (c *bundledPolishChat) GlossaryInUser() bool { return true }

func (c *bundledPolishChat) Chat(ctx context.Context, req llm.Request) (llm.Response, error) {
	ep, err := c.app.waitPolishEndpoint(ctx)
	if err != nil {
		return llm.Response{}, err
	}
	p := c.provider
	p.Endpoint = ep
	chat, err := providers.Open(p, c.key, c.httpClient)
	if err != nil {
		return llm.Response{}, err
	}
	return chat.Chat(ctx, req)
}
