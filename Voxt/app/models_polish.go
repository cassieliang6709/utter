package main

// The Utter build's bundled clean-up models (-tags utter): a fine-tuned
// Qwen3-0.6B ("fast", default) and Qwen3-1.7B ("quality", 16 GB+ RAM) served
// by voxt_polish_cpp from Contents/Resources/polish. Settings with no
// language model at all get it as the custom service at polishEndpoint; a
// custom service at any other address is the user's own (nothing downloads or
// runs). Other builds never start it (utterLockedUI).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/sgl-project/sglang-omni/Voxt/internal/core"
	"github.com/sgl-project/sglang-omni/Voxt/internal/llm"
	"github.com/sgl-project/sglang-omni/Voxt/internal/settings"
)

const (
	polishPort       = 18090
	polishModelName  = "qwen3-0.6b-polish"
	polishTierFastID = "polish.fast"
	polishTierQualID = "polish.quality"

	polishModelFile = "qwen3-0.6b-polish-v8b-q8_0.gguf"
	polishModelPath = "liangyue36/qwen3-0.6b-dictation-polish-GGUF/resolve/bcb35ef4ffa8de3b66c30d3b08cbc79de2605a90/" + polishModelFile
	polishModelSHA  = "f02d9c62d249bad358d491ec0864509c7dfe5b370c216f18951282e80a3dfc43"
	polishFastSize  = 610 << 20

	polishQualFile = "qwen3-1.7b-lora-v2_1-dpo-q6_k.gguf"
	polishQualPath = "liangyue36/qwen3-1.7b-dictation-polish-GGUF/resolve/main/" + polishQualFile
	polishQualSHA  = "b9cfc99f576437a231fb7c7b35821b1a6d3b5d9d90188db542a323c15bc4cd7f"
	polishQualSize = 1417754496

	problemPolish = "problem/polish"
	polishSource  = "polish"
)

// polishSpec describes one downloadable Utter clean-up model tier.
type polishSpec struct {
	ID        string
	Tier      string // settings.PolishFast | settings.PolishQuality
	File      string
	RelPath   string
	SHA256    string
	SizeBytes int64
}

var polishCatalog = []polishSpec{
	{
		ID:        polishTierFastID,
		Tier:      settings.PolishFast,
		File:      polishModelFile,
		RelPath:   polishModelPath,
		SHA256:    polishModelSHA,
		SizeBytes: polishFastSize,
	},
	{
		ID:        polishTierQualID,
		Tier:      settings.PolishQuality,
		File:      polishQualFile,
		RelPath:   polishQualPath,
		SHA256:    polishQualSHA,
		SizeBytes: polishQualSize,
	},
}

func polishSpecForTier(tier string) polishSpec {
	if tier == settings.PolishQuality {
		return polishCatalog[1]
	}
	return polishCatalog[0]
}

func polishSpecByID(id string) (polishSpec, bool) {
	for _, s := range polishCatalog {
		if s.ID == id {
			return s, true
		}
	}
	return polishSpec{}, false
}

// polishHosts are where the model is downloaded from, in order: domestic
// Hugging Face mirror first for mainland China users, then huggingface.co.
var polishHosts = []string{"https://hf-mirror.com/", "https://huggingface.co/"}

var polishEndpoint = "http://127.0.0.1:" + strconv.Itoa(polishPort) + "/v1"

var (
	polishRetryDelay         = 3 * time.Second
	polishEngineRestartDelay = 2 * time.Second
	polishDiskReserve        = int64(256 << 20)
	polishDiskFree           = diskFreeBytes
)

func diskFreeBytes(dir string) (int64, error) {
	p := dir
	for {
		var st syscall.Statfs_t
		if err := syscall.Statfs(p, &st); err == nil {
			return int64(st.Bavail) * int64(st.Bsize), nil
		} else if !os.IsNotExist(err) {
			return 0, err
		}
		parent := filepath.Dir(p)
		if parent == p {
			return 0, os.ErrNotExist
		}
		p = parent
	}
}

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

// polishDir returns the folder holding bundled clean-up GGUF weights.
func (a *app) polishDir() string {
	if a.models != nil && a.models.Hub() != "" {
		return filepath.Join(a.models.Hub(), "polish")
	}
	return filepath.Join(a.dataHome, "polish")
}

// polishModelPathFor returns the GGUF path for spec.
func (a *app) polishModelPathFor(spec polishSpec) string {
	return filepath.Join(a.polishDir(), spec.File)
}

// selectedPolishSpec returns the spec persisted in settings (default fast 0.6B).
func (a *app) selectedPolishSpec() polishSpec {
	return polishSpecForTier(a.prefs.Models.PolishTierValue())
}

// polishModelPath returns the GGUF path for the currently selected polish tier.
func (a *app) polishModelPath() string {
	return a.polishModelPathFor(a.selectedPolishSpec())
}

// polishHTTPClientAndHosts builds the HTTP client (respecting system or
// custom proxy from Network settings) and ordered Hugging Face hosts.
func (a *app) polishHTTPClientAndHosts() (*http.Client, []string) {
	if a.polish.httpClientFn != nil {
		return a.polish.httpClientFn()
	}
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

// ensurePolishModelWith verifies an existing copy at path (removing it if
// corrupted) or downloads relPath from hosts with Range resume and SHA-256 check.
func (a *app) ensurePolishModelWith(ctx context.Context, client *http.Client, hosts []string, relPath, path, wantSHA string, progress func(done, total int64)) error {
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
	var err error
	for attempt, idle := 0, 0; idle < 6; attempt++ {
		host := hosts[attempt%len(hosts)]
		before := partSize(path)
		if err = downloadVerified(ctx, client, host+relPath, path, wantSHA, polishStall, progress); err == nil || ctx.Err() != nil || errors.Is(err, syscall.ENOSPC) {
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
// file only when its SHA-256 is sum.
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
	case resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && have > 0:
		_ = f.Truncate(0)
		_, _ = f.Seek(0, io.SeekStart)
		return fmt.Errorf("%s: %s (resetting partial download)", url, resp.Status)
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
		_ = os.Remove(part)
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
	last  *atomic.Int64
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
// and reports true when it gave up.
func runPolishEngine(ctx context.Context, bin, model, prompt string, log func(level, msg string)) bool {
	return runPolishEngineOnPort(ctx, bin, model, prompt, polishPort, nil, nil, log)
}

func runPolishEngineOnPort(ctx context.Context, bin, model, prompt string, preferredPort int, onPort, onReady func(int), log func(level, msg string)) bool {
	quick := 0
	for ctx.Err() == nil && quick < 3 {
		start := time.Now()
		port := pickPolishPort(preferredPort)
		if port != preferredPort && log != nil {
			log("info", fmt.Sprintf("clean-up engine port %d is busy; using fallback port %d", preferredPort, port))
		}
		if onPort != nil {
			onPort(port)
		}
		cmd := exec.CommandContext(ctx, bin, "--model", model, "--system-prompt", prompt,
			"--draft-max", "6", "--serve", "--port", strconv.Itoa(port))
		cmd.Stdout, cmd.Stderr = polishLogWriter{log}, polishLogWriter{log}
		err := cmd.Start()
		if err == nil {
			procDone := make(chan struct{})
			if onReady != nil {
				go func(p int) {
					if waitPolishHealth(ctx, p, procDone) {
						onReady(p)
					}
				}(port)
			}
			err = cmd.Wait()
			close(procDone)
		}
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
		if strings.Trim(line, ". ") != "" {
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
