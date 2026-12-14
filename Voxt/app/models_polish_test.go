package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sgl-project/sglang-omni/Voxt/internal/actnow"
	"github.com/sgl-project/sglang-omni/Voxt/internal/core"
	"github.com/sgl-project/sglang-omni/Voxt/internal/i18n"
	"github.com/sgl-project/sglang-omni/Voxt/internal/llm"
	"github.com/sgl-project/sglang-omni/Voxt/internal/settings"
)

// TestAdoptPolish: only settings with no language model at all get the
// bundled model; a service the user set up, or a feature's own choice,
// stays as it is.
func TestAdoptPolish(t *testing.T) {
	s := settings.Defaults()
	if !adoptPolish(&s) || !usesBundledPolish(s) {
		t.Fatalf("empty settings: providers %+v, want the bundled model as custom", s.Providers.LLM)
	}
	if adoptPolish(&s) || len(s.Providers.LLM) != 1 {
		t.Errorf("adopted twice: %+v", s.Providers.LLM)
	}

	mine := settings.Defaults()
	mine.Providers.LLM = []settings.Provider{{ID: llm.Custom, Endpoint: "http://127.0.0.1:8090/v1"}}
	if adoptPolish(&mine) || usesBundledPolish(mine) {
		t.Errorf("a custom service of the user's own was taken over: %+v", mine.Providers.LLM)
	}

	chosen := settings.Defaults()
	chosen.Features.Transcribe.LLM = "openai"
	if adoptPolish(&chosen) {
		t.Errorf("Transcribe's own choice was overridden")
	}

	slash := settings.Defaults()
	slash.Providers.LLM = []settings.Provider{{ID: llm.Custom, Endpoint: polishEndpoint + "/"}}
	if !usesBundledPolish(slash) {
		t.Errorf("a trailing slash hides the bundled model")
	}
}

// TestDownloadVerified: the model is kept only with the right checksum;
// a wrong file or a failed request leaves nothing behind.
func TestDownloadVerified(t *testing.T) {
	body := []byte("not really a model, but bytes to check")
	sum := sha256.Sum256(body)
	good := hex.EncodeToString(sum[:])
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/model.gguf" {
			http.NotFound(w, r)
			return
		}
		http.ServeContent(w, r, "model.gguf", time.Time{}, bytes.NewReader(body))
	}))
	defer srv.Close()
	dir := t.TempDir()
	ctx := context.Background()

	path := filepath.Join(dir, "ok.gguf")
	var last int64
	if err := downloadVerified(ctx, srv.Client(), srv.URL+"/model.gguf", path, good, time.Second, func(done, _ int64) { last = done }); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != string(body) || last != int64(len(body)) {
		t.Errorf("file %q, progress %d", got, last)
	}

	bad := filepath.Join(dir, "bad.gguf")
	if err := downloadVerified(ctx, srv.Client(), srv.URL+"/model.gguf", bad, "00", time.Second, nil); err == nil {
		t.Errorf("a wrong checksum was accepted")
	}
	missing := filepath.Join(dir, "missing.gguf")
	if err := downloadVerified(ctx, srv.Client(), srv.URL+"/nothing", missing, good, time.Second, nil); err == nil {
		t.Errorf("a 404 was accepted")
	}
	for _, p := range []string{bad, bad + ".part", missing} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s was left behind", filepath.Base(p))
		}
	}
}

// TestDownloadStallsThenGoesOn: a connection that stops bringing data, or a
// server that never answers, is dropped after the stall time instead of
// hanging; the bytes that came are kept and the next attempt asks only for
// the rest.
func TestDownloadStallsThenGoesOn(t *testing.T) {
	body := bytes.Repeat([]byte("0123456789"), 1000)
	sum := sha256.Sum256(body)
	good := hex.EncodeToString(sum[:])
	half := len(body) / 2
	var ranges []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ranges = append(ranges, r.Header.Get("Range"))
		if r.URL.Path == "/stall" {
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			_, _ = w.Write(body[:half]) // then nothing, as a proxy that stops passing data
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		http.ServeContent(w, r, "model.gguf", time.Time{}, bytes.NewReader(body))
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "model.gguf")

	start := time.Now()
	err := downloadVerified(context.Background(), srv.Client(), srv.URL+"/stall", path, good, 200*time.Millisecond, nil)
	if err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("stalled download: err %v after %v, want an error soon", err, time.Since(start))
	}
	if fi, err := os.Stat(path + ".part"); err != nil || fi.Size() != int64(half) {
		t.Fatalf("the bytes that came were not kept: %v %v", fi, err)
	}
	// A server that never answers is dropped too.
	hang := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer hang.Close()
	start = time.Now()
	if err := downloadVerified(context.Background(), hang.Client(), hang.URL+"/model.gguf", path, good, 200*time.Millisecond, nil); err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("a server with no answer: err %v after %v", err, time.Since(start))
	}
	if err := downloadVerified(context.Background(), srv.Client(), srv.URL+"/model.gguf", path, good, time.Second, nil); err != nil {
		t.Fatal(err)
	}
	if want := "bytes=" + strconv.Itoa(half) + "-"; ranges[len(ranges)-1] != want {
		t.Errorf("second request asked %q, want %q", ranges[len(ranges)-1], want)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, body) {
		t.Errorf("the file was not put together right (%d bytes)", len(got))
	}
}

func TestEnsurePolishModelVerifiesExistingAndRedownloadsCorrupted(t *testing.T) {
	prevDelay := polishRetryDelay
	polishRetryDelay = time.Millisecond
	t.Cleanup(func() { polishRetryDelay = prevDelay })

	body := []byte("valid polish gguf payload for checksum check")
	sum := sha256.Sum256(body)
	goodSHA := hex.EncodeToString(sum[:])

	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.ServeContent(w, r, "model.gguf", time.Time{}, bytes.NewReader(body))
	}))
	defer srv.Close()

	a := &app{}
	path := filepath.Join(t.TempDir(), "polish", "model.gguf")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	// Corrupted existing file must be detected, removed, and re-downloaded.
	if err := os.WriteFile(path, []byte("truncated-bad-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := a.ensurePolishModelWith(context.Background(), srv.Client(), []string{srv.URL + "/"}, "model.gguf", path, goodSHA, nil); err != nil {
		t.Fatalf("ensurePolishModelWith failed: %v", err)
	}
	if hits != 1 {
		t.Fatalf("expected 1 download hit after corrupt file, got %d", hits)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, body) {
		t.Fatalf("downloaded file mismatch: got %q", got)
	}

	// Second call with valid file must not hit network.
	if err := a.ensurePolishModelWith(context.Background(), srv.Client(), []string{srv.URL + "/"}, "model.gguf", path, goodSHA, nil); err != nil {
		t.Fatalf("second ensurePolishModelWith failed: %v", err)
	}
	if hits != 1 {
		t.Fatalf("expected valid file to skip network, got %d hits", hits)
	}
}

func TestPolishHTTPClientAndHostsUsesNetworkConfig(t *testing.T) {
	t.Setenv("HF_ENDPOINT", "")
	home := t.TempDir()
	prefs := settings.Defaults()
	prefs.Network.HFEndpoints = "official"
	prefs.Network.Proxy = "http://127.0.0.1:7890"
	a := &app{
		storageState: storageState{dataHome: home},
		prefs:        prefs,
	}
	a.fam = actnow.Open(actnow.Config{
		Standalone: true,
		Dir:        defaultFamilyConfig(a).Dir,
		BundleID:   selfBundleID,
	}, prefs)

	client, hosts := a.polishHTTPClientAndHosts()
	if client == nil || client == http.DefaultClient {
		t.Fatalf("expected custom proxy-configured *http.Client, got %v", client)
	}
	if len(hosts) == 0 || hosts[0] != "https://huggingface.co/" {
		t.Fatalf("expected official endpoint first when configured, got %v", hosts)
	}
}

func TestRunPolishEngineGivesUpAfterThreeQuickExits(t *testing.T) {
	prevDelay := polishEngineRestartDelay
	polishEngineRestartDelay = time.Millisecond
	t.Cleanup(func() { polishEngineRestartDelay = prevDelay })

	var logs []string
	gaveUp := runPolishEngine(context.Background(), "/usr/bin/false", "m", "p", func(level, msg string) {
		logs = append(logs, level+":"+msg)
	})
	if !gaveUp {
		t.Fatal("expected runPolishEngine to report gaveUp=true after 3 quick exits")
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "error:clean-up engine keeps exiting") {
		t.Fatalf("expected final error log, got: %s", joined)
	}
}

func TestPolishNoticeRetryAction(t *testing.T) {
	tr := i18n.NewTranslator("en")
	state := buildNoticeViewState(tr, core.Notification{
		ID:       problemPolish,
		Severity: core.SeverityWarning,
		Title:    "Could not download the clean-up model",
		Link:     linkRetryPolish,
	})
	if state.ActionLabel != "Retry" {
		t.Fatalf("ActionLabel = %q, want Retry", state.ActionLabel)
	}
}

func TestPolishTierDefaultsMetadataAndPersistence(t *testing.T) {
	if got := (settings.Models{}).PolishTierValue(); got != settings.PolishFast {
		t.Fatalf("empty PolishTier = %q, want %q", got, settings.PolishFast)
	}
	if got := (settings.Models{PolishTier: "unknown"}).PolishTierValue(); got != settings.PolishFast {
		t.Fatalf("unknown PolishTier = %q, want %q", got, settings.PolishFast)
	}
	if got := (settings.Models{PolishTier: settings.PolishQuality}).PolishTierValue(); got != settings.PolishQuality {
		t.Fatalf("quality PolishTier = %q, want %q", got, settings.PolishQuality)
	}

	fast := polishSpecForTier(settings.PolishFast)
	if fast.ID != polishTierFastID || fast.File != "qwen3-0.6b-polish-v8b-q8_0.gguf" || fast.SHA256 != polishModelSHA {
		t.Fatalf("unexpected fast spec: %+v", fast)
	}
	qual := polishSpecForTier(settings.PolishQuality)
	if qual.ID != polishTierQualID ||
		qual.File != "qwen3-1.7b-lora-v2_1-dpo-q6_k.gguf" ||
		qual.SizeBytes != 1417754496 ||
		qual.SHA256 != "b9cfc99f576437a231fb7c7b35821b1a6d3b5d9d90188db542a323c15bc4cd7f" ||
		qual.RelPath != "liangyue36/qwen3-1.7b-dictation-polish-GGUF/resolve/main/qwen3-1.7b-lora-v2_1-dpo-q6_k.gguf" {
		t.Fatalf("unexpected quality spec: %+v", qual)
	}

	s := settings.Defaults()
	s.Models.PolishTier = settings.PolishQuality
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var decoded settings.Settings
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Models.PolishTierValue() != settings.PolishQuality {
		t.Fatalf("persisted PolishTier = %q, want quality", decoded.Models.PolishTier)
	}
}

func TestBuildPolishModelsViewState(t *testing.T) {
	en := i18n.NewTranslator("en")
	state := buildPolishModelsViewState(en, settings.PolishFast, map[string]polishTierStatus{
		polishTierFastID: {Installed: true, SizeOnDisk: polishFastSize},
		polishTierQualID: {Downloading: true, Done: polishQualSize / 2, Total: polishQualSize},
	})
	if len(state.Rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(state.Rows))
	}
	if !state.Rows[0].Active || len(state.Rows[0].Actions) != 1 || state.Rows[0].Actions[0].Kind != polishActionDelete {
		t.Fatalf("active fast row = %+v", state.Rows[0])
	}
	if !state.Rows[1].Downloading || state.Rows[1].Progress == nil || state.Rows[1].Actions[0].Kind != polishActionCancel {
		t.Fatalf("downloading quality row = %+v", state.Rows[1])
	}

	// Error and installed-inactive states in zh-Hans.
	zh := i18n.NewTranslator("zh-Hans")
	stateZH := buildPolishModelsViewState(zh, settings.PolishFast, map[string]polishTierStatus{
		polishTierFastID: {Err: "connection reset"},
		polishTierQualID: {Installed: true, SizeOnDisk: polishQualSize},
	})
	if stateZH.Rows[0].Title != "轻快（0.6B）" || stateZH.Rows[0].Error == nil || stateZH.Rows[0].Error.RetryLabel != "重试" {
		t.Fatalf("zh error row = %+v", stateZH.Rows[0])
	}
	if stateZH.Rows[1].Title != "高质量（1.7B）" || stateZH.Rows[1].Active || len(stateZH.Rows[1].Actions) != 2 || stateZH.Rows[1].Actions[0].Kind != polishActionUse {
		t.Fatalf("zh installed-inactive row = %+v", stateZH.Rows[1])
	}
}

func TestPolishSwitchSerializesEngineNoOverlap(t *testing.T) {
	a, _, _ := newTestApp(t)
	a.updateSettings(func(s *settings.Settings) { adoptPolish(s) })
	t.Cleanup(a.stopPolish)

	fastPath := a.polishModelPathFor(polishSpecForTier(settings.PolishFast))
	qualPath := a.polishModelPathFor(polishSpecForTier(settings.PolishQuality))
	if err := os.MkdirAll(filepath.Dir(fastPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fastPath, []byte("fast-gguf"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(qualPath, []byte("qual-gguf"), 0o644); err != nil {
		t.Fatal(err)
	}

	var active atomic.Int32
	var overlap atomic.Bool
	var mu sync.Mutex
	var runningModel string
	startedCh := make(chan string, 10)

	a.polish.engineBinFn = func() (string, string, bool) { return "/fake/bin", "/fake/prompt", true }
	a.polish.verifySHAFn = func(path, _ string) error {
		_, err := os.Stat(path)
		return err
	}
	a.polish.runEngineFn = func(ctx context.Context, _, model, _ string, _ func(level, msg string)) bool {
		if n := active.Add(1); n > 1 {
			overlap.Store(true)
		}
		mu.Lock()
		runningModel = filepath.Base(model)
		mu.Unlock()
		startedCh <- filepath.Base(model)
		<-ctx.Done()
		active.Add(-1)
		return false
	}

	a.usePolishModel(polishTierFastID)
	select {
	case got := <-startedCh:
		if got != polishModelFile {
			t.Fatalf("first engine = %q, want %q", got, polishModelFile)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for fast engine")
	}

	a.usePolishModel(polishTierQualID)
	eventually(t, "engine switches to quality tier", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return runningModel == polishQualFile
	})
	if a.prefs.Models.PolishTierValue() != settings.PolishQuality {
		t.Fatalf("PolishTier = %q, want quality", a.prefs.Models.PolishTier)
	}
	if overlap.Load() {
		t.Fatal("detected two concurrent polish engine instances")
	}
}

func TestPolishDownloadDeduplicatesAndDeletesCleanly(t *testing.T) {
	a, _, _ := newTestApp(t)
	a.updateSettings(func(s *settings.Settings) { adoptPolish(s) })
	t.Cleanup(a.stopPolish)

	payload := []byte("fake quality gguf payload bytes")
	sum := sha256.Sum256(payload)
	wantSHA := hex.EncodeToString(sum[:])

	prevCatalog := append([]polishSpec(nil), polishCatalog...)
	polishCatalog[1].SHA256 = wantSHA
	polishCatalog[1].SizeBytes = int64(len(payload))
	t.Cleanup(func() { polishCatalog = prevCatalog })

	release := make(chan struct{})
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		<-release
		http.ServeContent(w, r, polishQualFile, time.Time{}, bytes.NewReader(payload))
	}))
	defer srv.Close()

	a.polish.httpClientFn = func() (*http.Client, []string) { return srv.Client(), []string{srv.URL + "/"} }
	a.polish.engineBinFn = func() (string, string, bool) { return "/fake/bin", "/fake/prompt", true }
	a.polish.verifySHAFn = func(path, want string) error {
		if filepath.Base(path) == polishModelFile {
			_, err := os.Stat(path)
			return err
		}
		return verifyFileSHA(path, want)
	}
	var mu sync.Mutex
	var runningModel string
	a.polish.runEngineFn = func(ctx context.Context, _, model, _ string, _ func(level, msg string)) bool {
		mu.Lock()
		runningModel = filepath.Base(model)
		mu.Unlock()
		<-ctx.Done()
		mu.Lock()
		if runningModel == filepath.Base(model) {
			runningModel = ""
		}
		mu.Unlock()
		return false
	}

	// Seed fast model on disk as active.
	fastPath := a.polishModelPathFor(polishCatalog[0])
	if err := os.MkdirAll(filepath.Dir(fastPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fastPath, []byte("fast-gguf"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.refreshPolishDisk()

	// Concurrent downloads of the same tier must deduplicate to 1 HTTP request.
	a.downloadPolishModel(polishTierQualID)
	a.downloadPolishModel(polishTierQualID)
	close(release)

	eventually(t, "quality tier installed after download", func() bool {
		return a.polishStatusSnapshot()[polishTierQualID].Installed
	})
	if got := hits.Load(); got != 1 {
		t.Fatalf("expected 1 deduplicated HTTP request, got %d", got)
	}

	// Switch to quality, then delete quality -> must fall back cleanly to fast.
	a.usePolishModel(polishTierQualID)
	eventually(t, "quality engine running", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return runningModel == polishQualFile
	})

	a.deletePolishModel(polishTierQualID)
	eventually(t, "deleting active quality falls back to fast", func() bool {
		mu.Lock()
		running := runningModel
		mu.Unlock()
		return !a.polishStatusSnapshot()[polishTierQualID].Installed &&
			a.prefs.Models.PolishTierValue() == settings.PolishFast &&
			running == polishModelFile
	})

	// Delete the remaining fast tier -> engine stops cleanly with no crash.
	a.deletePolishModel(polishTierFastID)
	eventually(t, "deleting last installed tier stops engine cleanly", func() bool {
		mu.Lock()
		running := runningModel
		mu.Unlock()
		return !a.polishStatusSnapshot()[polishTierFastID].Installed && running == ""
	})

	// External disk deletion detection via refreshPolishDisk.
	if err := os.WriteFile(fastPath, []byte("fast-gguf"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.refreshPolishDisk()
	if !a.polishStatusSnapshot()[polishTierFastID].Installed {
		t.Fatal("expected fast installed after seeding file")
	}
	if err := os.Remove(fastPath); err != nil {
		t.Fatal(err)
	}
	a.refreshPolishDisk()
	if a.polishStatusSnapshot()[polishTierFastID].Installed {
		t.Fatal("expected refreshPolishDisk to detect deleted file")
	}
}
