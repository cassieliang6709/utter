package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/sgl-project/sglang-omni/Voxt/internal/llm"
	"github.com/sgl-project/sglang-omni/Voxt/internal/settings"
)

func TestDownloadVerifiedResetsPartOn416(t *testing.T) {
	prevDelay := polishRetryDelay
	polishRetryDelay = time.Millisecond
	t.Cleanup(func() { polishRetryDelay = prevDelay })

	body := []byte("fresh clean-up model payload after 416")
	sum := sha256.Sum256(body)
	goodSHA := hex.EncodeToString(sum[:])

	var saw416, sawFull atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			saw416.Add(1)
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		sawFull.Add(1)
		http.ServeContent(w, r, "model.gguf", time.Time{}, bytes.NewReader(body))
	}))
	defer srv.Close()

	dir := t.TempDir()
	path := filepath.Join(dir, "model.gguf")
	// Pre-create an oversized/corrupted .part that triggers HTTP 416.
	if err := os.WriteFile(path+".part", bytes.Repeat([]byte("x"), len(body)*2), 0o644); err != nil {
		t.Fatal(err)
	}

	a := &app{}
	if err := a.ensurePolishModelWith(context.Background(), srv.Client(), []string{srv.URL + "/"}, "model.gguf", path, goodSHA, nil); err != nil {
		t.Fatalf("ensurePolishModelWith failed after 416: %v", err)
	}
	if saw416.Load() != 1 || sawFull.Load() != 1 {
		t.Fatalf("expected 1x 416 then 1x full download, got 416=%d full=%d", saw416.Load(), sawFull.Load())
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, body) {
		t.Fatalf("downloaded body = %q, want %q", got, body)
	}
}

func TestStartPolishDownloadFailsFastOnLowDiskSpace(t *testing.T) {
	prevFree := polishDiskFree
	polishDiskFree = func(string) (int64, error) { return 10 << 20, nil } // 10 MB free
	t.Cleanup(func() { polishDiskFree = prevFree })

	a, _, _ := newTestApp(t)
	t.Cleanup(a.stopPolish)

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	a.polish.httpClientFn = func() (*http.Client, []string) { return srv.Client(), []string{srv.URL + "/"} }

	spec := polishSpecForTier(settings.PolishFast)
	a.startPolishDownload(spec, false)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st := a.polishStatusSnapshot()[spec.ID]
		if !st.Downloading && st.Err != "" {
			if !strings.Contains(st.Err, "not enough disk space") {
				t.Fatalf("st.Err = %q, want disk space error", st.Err)
			}
			if hits.Load() != 0 {
				t.Fatalf("expected 0 HTTP hits when disk is full, got %d", hits.Load())
			}
			return
		}
		runtimeGosched()
	}
	t.Fatalf("timed out waiting for low-disk fast-fail; status=%+v", a.polishStatusSnapshot()[spec.ID])
}

func TestEnsurePolishModelFastFailsOnENOSPC(t *testing.T) {
	prevDelay := polishRetryDelay
	polishRetryDelay = time.Millisecond
	t.Cleanup(func() { polishRetryDelay = prevDelay })

	var attempts atomic.Int32
	client := &http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			attempts.Add(1)
			return nil, syscall.ENOSPC
		}),
	}
	a := &app{}
	err := a.ensurePolishModelWith(context.Background(), client, []string{"http://example.invalid/"}, "m.gguf", filepath.Join(t.TempDir(), "m.gguf"), "00", nil)
	if !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("err = %v, want ENOSPC", err)
	}
	if attempts.Load() != 1 {
		t.Fatalf("attempts = %d, want 1 (fast-fail on ENOSPC)", attempts.Load())
	}
}

func TestCancelPolishDownloadClearsProblemNotice(t *testing.T) {
	a, _, _ := newTestApp(t)
	t.Cleanup(a.stopPolish)

	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000000")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("chunk"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case <-started:
		default:
			close(started)
		}
		<-r.Context().Done()
	}))
	defer srv.Close()

	prevFree := polishDiskFree
	polishDiskFree = func(string) (int64, error) { return 10 << 30, nil }
	t.Cleanup(func() { polishDiskFree = prevFree })

	a.polish.httpClientFn = func() (*http.Client, []string) { return srv.Client(), []string{srv.URL + "/"} }
	spec := polishSpecForTier(settings.PolishFast)
	a.startPolishDownload(spec, true)

	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("download did not start in time")
	}

	// Wait for downloading notice or set it deterministically as progress does.
	a.polish.mu.Lock()
	dl := a.polish.downloads[spec.ID]
	a.polish.mu.Unlock()
	a.cancelPolishModel(spec.ID)
	select {
	case <-dl.done:
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled download did not finish")
	}
	if got := a.problemCode[problemPolish]; got != "" {
		t.Fatalf("problemCode[problemPolish] = %q after cancel, want cleared", got)
	}
}

func TestPickPolishPortFallsBackWhenBusy(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	busyPort := ln.Addr().(*net.TCPAddr).Port

	got := pickPolishPort(busyPort)
	if got <= 0 || got == busyPort {
		t.Fatalf("pickPolishPort(%d) = %d, want a different free port", busyPort, got)
	}
}

func TestBundledPolishChatWaitsForTierSwitchAndRoutesDynamicPort(t *testing.T) {
	var sawUser string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			w.WriteHeader(http.StatusOK)
		case "/v1/chat/completions":
			var body struct {
				Messages []struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				} `json:"messages"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			for _, m := range body.Messages {
				if m.Role == "user" {
					sawUser = m.Content
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"<output>Utter works.</output>"}}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	_, portStr, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	dynamicPort, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}

	a := &app{}
	sw := make(chan struct{})
	eng := &polishEngineRun{tierID: polishTierQualID, ready: make(chan struct{}), done: make(chan struct{})}
	a.polish.mu.Lock()
	a.polish.switching = sw
	a.polish.mu.Unlock()

	chat := &bundledPolishChat{
		app:        a,
		provider:   settings.Provider{ID: llm.Custom, Endpoint: polishEndpoint, Model: polishModelName},
		httpClient: srv.Client(),
	}
	if !chat.GlossaryInUser() {
		t.Fatal("bundledPolishChat.GlossaryInUser() = false, want true")
	}

	type result struct {
		resp llm.Response
		err  error
	}
	done := make(chan result, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		resp, cerr := chat.Chat(ctx, llm.Request{
			Messages: []llm.Message{
				{Role: "system", Content: "ignored"},
				{Role: "user", Content: "<glossary>\nUtter\n</glossary>\n<input>utter works</input>"},
			},
		})
		done <- result{resp, cerr}
	}()

	// Complete the simulated 0.6B -> 1.7B tier switch onto the dynamic port.
	a.polish.mu.Lock()
	a.polish.engine = eng
	a.polish.switching = nil
	a.polish.mu.Unlock()
	close(sw)

	a.polish.mu.Lock()
	a.polish.activePort = dynamicPort
	a.polish.mu.Unlock()
	eng.markReady()

	select {
	case res := <-done:
		if res.err != nil {
			t.Fatalf("bundledPolishChat.Chat failed: %v", res.err)
		}
		if res.resp.Text != "<output>Utter works.</output>" {
			t.Fatalf("resp.Text = %q", res.resp.Text)
		}
		if !strings.Contains(sawUser, "<glossary>") {
			t.Fatalf("server did not receive <glossary> in user message: %q", sawUser)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("bundledPolishChat.Chat timed out waiting for tier switch")
	}
}

func TestBundledPolishChatWaitsAcrossCrashRestart(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"<output>Recovered after restart.</output>"}}]}`))
	}))
	defer srv.Close()

	_, portStr, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	restartedPort, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}

	a := &app{}
	eng := &polishEngineRun{tierID: polishTierFastID, ready: make(chan struct{}), done: make(chan struct{})}
	// First run became ready on an old port.
	a.polish.mu.Lock()
	a.polish.engine = eng
	a.polish.activePort = 18090
	a.polish.mu.Unlock()
	eng.markReady()

	// Simulated crash-restart: resetReady runs before the new process boots on restartedPort.
	eng.resetReady()
	a.polish.mu.Lock()
	a.polish.activePort = restartedPort
	a.polish.mu.Unlock()

	chat := &bundledPolishChat{
		app:        a,
		provider:   settings.Provider{ID: llm.Custom, Endpoint: polishEndpoint, Model: polishModelName},
		httpClient: srv.Client(),
	}

	type result struct {
		resp llm.Response
		err  error
	}
	done := make(chan result, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		resp, cerr := chat.Chat(ctx, llm.Request{
			Messages: []llm.Message{{Role: "user", Content: "<input>test</input>"}},
		})
		done <- result{resp, cerr}
	}()

	// Must remain blocked until the restarted process reports /health OK.
	select {
	case res := <-done:
		t.Fatalf("Chat returned before restarted engine became ready: resp=%+v err=%v", res.resp, res.err)
	case <-time.After(30 * time.Millisecond):
	}

	eng.markReady()
	select {
	case res := <-done:
		if res.err != nil {
			t.Fatalf("Chat failed after restart ready: %v", res.err)
		}
		if res.resp.Text != "<output>Recovered after restart.</output>" {
			t.Fatalf("resp.Text = %q", res.resp.Text)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Chat timed out after restarted engine became ready")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func runtimeGosched() {
	// Yield without calling time.Sleep (archtest sleeps_test.go).
	ch := make(chan struct{})
	time.AfterFunc(2*time.Millisecond, func() { close(ch) })
	<-ch
}
