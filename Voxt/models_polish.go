package main

// The Utter build's own clean-up model (-tags utter): a fine-tuned
// Qwen3-0.6B (Hugging Face liangyue36/qwen3-0.6b-dictation-polish-GGUF)
// served by voxt_polish_cpp, which the bundle carries in
// Contents/Resources/polish. Settings with no language model at all get
// it as the custom service at polishEndpoint; the model downloads on the
// first start and the engine runs while the app does. A custom service at
// any other address is the user's own: nothing downloads or runs. Other
// builds never start it (utterLockedUI).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sgl-project/sglang-omni/Voxt/internal/core"
	"github.com/sgl-project/sglang-omni/Voxt/internal/i18n"
	"github.com/sgl-project/sglang-omni/Voxt/internal/llm"
	"github.com/sgl-project/sglang-omni/Voxt/internal/settings"
)

const (
	polishPort      = 18090
	polishModelName = "qwen3-0.6b-polish"
	polishModelFile = "qwen3-0.6b-polish-v8b-q8_0.gguf"
	polishModelPath = "liangyue36/qwen3-0.6b-dictation-polish-GGUF/resolve/bcb35ef4ffa8de3b66c30d3b08cbc79de2605a90/" + polishModelFile
	polishModelSHA  = "f02d9c62d249bad358d491ec0864509c7dfe5b370c216f18951282e80a3dfc43"
	problemPolish   = "problem/polish"
	polishSource    = "polish"
)

// polishHosts are where the model is downloaded from, in order: domestic
// Hugging Face mirror first for mainland China users, then huggingface.co.
var polishHosts = []string{"https://hf-mirror.com/", "https://huggingface.co/"}

var polishEndpoint = "http://127.0.0.1:" + strconv.Itoa(polishPort) + "/v1"

var (
	polishRetryDelay         = 3 * time.Second
	polishEngineRestartDelay = 2 * time.Second
)

// adoptPolish gives settings with no language model set up the bundled
// clean-up model as the custom service; false when there was one.
func adoptPolish(s *settings.Settings) bool {
	if len(s.Providers.LLM) > 0 || s.Features.Transcribe.LLM != "" {
		return false
	}
	s.Providers.LLM = append(s.Providers.LLM, settings.Provider{ID: llm.Custom, Endpoint: polishEndpoint, Model: polishModelName})
	return true
}

// usesBundledPolish says whether the custom service is the bundled model.
func usesBundledPolish(s settings.Settings) bool {
	for _, p := range s.Providers.LLM {
		if p.ID == llm.Custom {
			return strings.TrimRight(strings.TrimSpace(p.Endpoint), "/") == polishEndpoint
		}
	}
	return false
}

// polishRun is the running bundled model: its download and engine.
type polishRun struct {
	cancel context.CancelFunc
	done   sync.WaitGroup
}

// polishModelPath keeps the bundled polish GGUF alongside the main speech models.
func (a *app) polishModelPath() string {
	if a.models != nil && a.models.Hub() != "" {
		return filepath.Join(a.models.Hub(), "polish", polishModelFile)
	}
	return filepath.Join(a.dataHome, "polish", polishModelFile)
}

// startPolish adopts and starts the bundled clean-up model (main thread,
// once at start).
func (a *app) startPolish() {
	if !utterLockedUI || a.polish != nil {
		return
	}
	if s := a.prefs; adoptPolish(&s) {
		a.updateSettings(func(s *settings.Settings) { adoptPolish(s) })
	}
	if !usesBundledPolish(a.prefs) {
		return
	}
	exe, _ := os.Executable()
	res := filepath.Join(filepath.Dir(exe), "..", "Resources", "polish")
	bin, prompt := filepath.Join(res, "voxt_polish_cpp"), filepath.Join(res, "system_prompt.txt")
	if _, err := os.Stat(bin); err != nil {
		a.polishLog("warning", "no bundled clean-up engine: "+err.Error())
		return
	}
	model := a.polishModelPath()
	ctx, cancel := context.WithCancel(context.Background())
	run := &polishRun{cancel: cancel}
	a.polish = run
	run.done.Add(1)
	go func() {
		defer run.done.Done()
		defer a.post(func() {
			if a.polish == run {
				a.polish = nil
			}
		})
		if err := a.ensurePolishModel(ctx, model); err != nil {
			if ctx.Err() == nil {
				a.polishLog("error", "clean-up model download: "+err.Error())
				a.post(func() {
					a.setProblem(problemPolish, "download", &core.Notification{Severity: core.SeverityWarning,
						Title: i18n.T("Could not download the clean-up model"),
						Body:  i18n.T("Transcribe types the text as recognised until it is ready. Click Retry or restart Voxt to try again."),
						Link:  linkRetryPolish})
				})
			}
			return
		}
		a.post(func() { a.setProblem(problemPolish, "", nil) })
		if runPolishEngine(ctx, bin, model, prompt, a.polishLog) && ctx.Err() == nil {
			a.post(func() {
				a.setProblem(problemPolish, "engine", &core.Notification{Severity: core.SeverityWarning,
					Title: i18n.T("Clean-up engine stopped"),
					Body:  i18n.T("The local clean-up engine exited repeatedly. Transcribe types the text as recognised until it restarts."),
					Link:  linkRetryPolish})
			})
		}
	}()
}

// retryPolish stops any finished/failed polish run and starts again.
func (a *app) retryPolish() {
	a.stopPolish()
	a.setProblem(problemPolish, "", nil)
	a.startPolish()
}

// stopPolish stops the download and the engine (quit).
func (a *app) stopPolish() {
	if run := a.polish; run != nil {
		run.cancel()
		run.done.Wait()
		a.polish = nil
	}
}

// polishHTTPClientAndHosts builds the HTTP client (respecting system or
// custom proxy from Network settings) and ordered Hugging Face hosts.
func (a *app) polishHTTPClientAndHosts() (*http.Client, []string) {
	client := http.DefaultClient
	var hosts []string
	addHost := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		if !strings.HasSuffix(raw, "/") {
			raw += "/"
		}
		for _, existing := range hosts {
			if existing == raw {
				return
			}
		}
		hosts = append(hosts, raw)
	}
	if env := os.Getenv("HF_ENDPOINT"); env != "" {
		addHost(env)
	}
	if a.fam != nil {
		n := a.networkFor(a.prefs)
		if n.Client != nil {
			client = n.Client
		}
		for _, ep := range n.Endpoints {
			addHost(ep)
		}
	}
	for _, h := range polishHosts {
		addHost(h)
	}
	return client, hosts
}

// verifyFileSHA checks that path exists, is non-empty, and matches want SHA-256.
func verifyFileSHA(path, want string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if fi.Size() == 0 {
		return fmt.Errorf("empty file")
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	return checkSum(h, want)
}

// ensurePolishModel downloads the model to path unless a valid copy is
// already there, checked against polishModelSHA, showing its progress.
func (a *app) ensurePolishModel(ctx context.Context, path string) error {
	client, hosts := a.polishHTTPClientAndHosts()
	return a.ensurePolishModelWith(ctx, client, hosts, polishModelPath, path, polishModelSHA)
}

func (a *app) ensurePolishModelWith(ctx context.Context, client *http.Client, hosts []string, relPath, path, wantSHA string) error {
	if _, err := os.Stat(path); err == nil {
		if err := verifyFileSHA(path, wantSHA); err == nil {
			return nil
		} else {
			a.polishLog("warning", "existing clean-up model failed integrity check ("+err.Error()+"); removing to re-download")
			_ = os.Remove(path)
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	last := -1
	progress := func(done, total int64) {
		pct := int(done * 100 / max(total, 1))
		if pct/5 == last/5 {
			return
		}
		last = pct
		mb := total >> 20
		a.post(func() {
			a.setProblem(problemPolish, "downloading", &core.Notification{Severity: core.SeverityInfo,
				Title: i18n.T("Downloading the clean-up model"),
				Body:  i18n.T("%d%% of %d MB. Transcribe types the text as recognised until it is ready.", pct, mb)})
		})
	}
	// Attempts go on, configured endpoints and mirrors in turn, while they
	// bring bytes; six in a row that bring nothing give up until retried.
	var err error
	for attempt, idle := 0, 0; idle < 6; attempt++ {
		host := hosts[attempt%len(hosts)]
		before := partSize(path)
		if err = downloadVerified(ctx, client, host+relPath, path, wantSHA, polishStall, progress); err == nil || ctx.Err() != nil {
			return err
		}
		if partSize(path) > before {
			idle = 0
		} else {
			idle++
		}
		a.polishLog("warning", "clean-up model from "+host+": "+err.Error())
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(polishRetryDelay):
		}
	}
	return err
}

// partSize is the size of what earlier attempts left of path's download.
func partSize(path string) int64 {
	fi, err := os.Stat(path + ".part")
	if err != nil {
		return 0
	}
	return fi.Size()
}

// polishStall is how long a download may receive nothing before it is
// dropped and tried again: a proxy that stops passing data keeps the
// connection open forever.
var polishStall = 30 * time.Second

// downloadVerified downloads url to path through path+".part", going on
// from what an earlier attempt left there (a Range request), and keeps the
// file only when its SHA-256 is sum. A connection that brings nothing for
// stall is dropped, its bytes kept for the next attempt; a file with the
// wrong checksum is deleted.
func downloadVerified(ctx context.Context, client *http.Client, url, path, sum string, stall time.Duration, progress func(done, total int64)) error {
	part := path + ".part"
	f, err := os.OpenFile(part, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	have, err := io.Copy(h, f)
	if err != nil {
		return err
	}
	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	// The watchdog runs from the request on: a connection, a TLS
	// handshake or a redirect can hang as well as the body.
	var last atomic.Int64
	last.Store(time.Now().UnixNano())
	var stalled atomic.Bool
	go func() {
		t := time.NewTicker(stall / 4)
		defer t.Stop()
		for {
			select {
			case <-reqCtx.Done():
				return
			case <-t.C:
				if time.Since(time.Unix(0, last.Load())) > stall {
					stalled.Store(true)
					cancel()
					return
				}
			}
		}
	}()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	if have > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(have, 10)+"-")
	}
	resp, err := client.Do(req)
	if stalled.Load() {
		return fmt.Errorf("no answer for %s", stall)
	}
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusPartialContent && have > 0:
	case resp.StatusCode == http.StatusOK:
		if err := f.Truncate(0); err != nil {
			return err
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		h.Reset()
		have = 0
	default:
		return fmt.Errorf("%s: %s", url, resp.Status)
	}
	total := have + resp.ContentLength
	_, err = io.Copy(io.MultiWriter(f, h), &progressReader{r: resp.Body, total: total, done: have, last: &last, fn: progress})
	if stalled.Load() {
		return fmt.Errorf("no data for %s; kept %s to go on from", stall, filepath.Base(part))
	}
	if err != nil {
		return err
	}
	if err := checkSum(h, sum); err != nil {
		_ = f.Close()
		_ = os.Remove(part) // a wrong file is never kept, nor gone on from
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(part, path)
}

func checkSum(h hash.Hash, want string) error {
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return fmt.Errorf("checksum %s, want %s", got, want)
	}
	return nil
}

type progressReader struct {
	r     io.Reader
	total int64
	done  int64
	last  *atomic.Int64 // the time of the last bytes, for the stall check
	fn    func(done, total int64)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.done += int64(n)
	if n > 0 && p.last != nil {
		p.last.Store(time.Now().UnixNano())
	}
	if p.fn != nil && p.total > 0 {
		p.fn(p.done, p.total)
	}
	return n, err
}

// runPolishEngine runs the engine until ctx ends, starting it again after
// it exits; it gives up after three exits within a minute of starting
// (the port taken, a broken model) and reports true when it gave up.
func runPolishEngine(ctx context.Context, bin, model, prompt string, log func(level, msg string)) bool {
	quick := 0
	for ctx.Err() == nil && quick < 3 {
		start := time.Now()
		cmd := exec.CommandContext(ctx, bin, "--model", model, "--system-prompt", prompt,
			"--draft-max", "6", "--serve", "--port", strconv.Itoa(polishPort))
		cmd.Stdout, cmd.Stderr = polishLogWriter{log}, polishLogWriter{log}
		err := cmd.Run()
		if ctx.Err() != nil {
			return false
		}
		log("warning", fmt.Sprintf("clean-up engine exited: %v", err))
		if time.Since(start) < time.Minute {
			quick++
		} else {
			quick = 0
		}
		if quick >= 3 {
			break
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(polishEngineRestartDelay):
		}
	}
	if quick >= 3 {
		log("error", "clean-up engine keeps exiting; not starting it again")
		return true
	}
	return false
}

type polishLogWriter struct{ log func(level, msg string) }

func (w polishLogWriter) Write(b []byte) (int, error) {
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if strings.Trim(line, ". ") != "" { // not llama.cpp's loading dots
			w.log("debug", line)
		}
	}
	return len(b), nil
}

// polishLog writes a line about the bundled model to the app's log.
func (a *app) polishLog(level, msg string) {
	if lg := a.logs; lg != nil {
		lg.Append(core.LogEntry{Time: time.Now(), Level: core.Severity(level), Source: polishSource, Message: msg})
	}
}
