package main

// Concurrency-safe lifecycle and download/switch/delete controller for
// Utter's bundled clean-up model tiers (0.6B fast / 1.7B quality).
//
// Lock ordering: switchMu -> mu. Neither lock is held across a.post() or
// network I/O; switchMu serializes stopping/starting voxt_polish_cpp so two
// engine processes never compete for polishPort.

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	"github.com/sgl-project/sglang-omni/Voxt/internal/core"
	"github.com/sgl-project/sglang-omni/Voxt/internal/i18n"
	"github.com/sgl-project/sglang-omni/Voxt/internal/settings"
	"github.com/sgl-project/sglang-omni/Voxt/internal/uitext"
)

// polishTierStatus is a value snapshot of one polish tier for the UI.
type polishTierStatus struct {
	Installed   bool
	SizeOnDisk  int64
	PartBytes   int64
	Downloading bool
	Done        int64
	Total       int64
	Err         string
}

type polishDownload struct {
	cancel   context.CancelFunc
	done     chan struct{}
	useAfter bool
}

type polishState struct {
	switchMu sync.Mutex // serializes engine stop/start and file deletion

	mu         sync.Mutex
	status     map[string]polishTierStatus
	downloads  map[string]*polishDownload
	engine     *polishEngineRun
	switching  chan struct{}
	activePort int
	engineSeq  uint64
	started    bool

	// Test seams (nil in production).
	httpClientFn func() (*http.Client, []string)
	engineBinFn  func() (bin, prompt string, ok bool)
	runEngineFn  func(ctx context.Context, bin, model, prompt string, log func(level, msg string)) bool
	verifySHAFn  func(path, want string) error
}

func (a *app) polishVerifySHA(path, want string) error {
	if a.polish.verifySHAFn != nil {
		return a.polish.verifySHAFn(path, want)
	}
	return verifyFileSHA(path, want)
}

func (a *app) polishEngineBin() (bin, prompt string, ok bool) {
	if a.polish.engineBinFn != nil {
		return a.polish.engineBinFn()
	}
	exe, _ := os.Executable()
	res := filepath.Join(filepath.Dir(exe), "..", "Resources", "polish")
	bin, prompt = filepath.Join(res, "voxt_polish_cpp"), filepath.Join(res, "system_prompt.txt")
	if _, err := os.Stat(bin); err != nil {
		a.polishLog("warning", "no bundled clean-up engine: "+err.Error())
		return "", "", false
	}
	return bin, prompt, true
}

func (a *app) polishRunEngine(ctx context.Context, bin, model, prompt string, onPort, onReady func(int)) bool {
	if a.polish.runEngineFn != nil {
		if onPort != nil {
			onPort(polishPort)
		}
		if onReady != nil {
			onReady(polishPort)
		}
		return a.polish.runEngineFn(ctx, bin, model, prompt, a.polishLog)
	}
	return runPolishEngineOnPort(ctx, bin, model, prompt, polishPort, onPort, onReady, a.polishLog)
}

// refreshPolishDisk checks every polish tier on disk and updates the cached
// status snapshot without disturbing active download progress.
func (a *app) refreshPolishDisk() {
	type diskInfo struct {
		installed bool
		size      int64
		part      int64
	}
	found := make(map[string]diskInfo, len(polishCatalog))
	for _, spec := range polishCatalog {
		p := a.polishModelPathFor(spec)
		var info diskInfo
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Size() > 0 {
			info.installed = true
			info.size = fi.Size()
		}
		info.part = partSize(p)
		found[spec.ID] = info
	}
	a.polish.mu.Lock()
	if a.polish.status == nil {
		a.polish.status = make(map[string]polishTierStatus, len(polishCatalog))
	}
	for id, info := range found {
		st := a.polish.status[id]
		st.Installed = info.installed
		st.SizeOnDisk = info.size
		st.PartBytes = info.part
		if info.installed {
			st.Err = ""
		}
		a.polish.status[id] = st
	}
	a.polish.mu.Unlock()
}

func (a *app) polishStatusSnapshot() map[string]polishTierStatus {
	a.polish.mu.Lock()
	defer a.polish.mu.Unlock()
	out := make(map[string]polishTierStatus, len(polishCatalog))
	for _, spec := range polishCatalog {
		out[spec.ID] = a.polish.status[spec.ID]
	}
	return out
}

// startPolish adopts and starts the selected bundled clean-up model tier
// (main thread, once at start).
func (a *app) startPolish() {
	if !utterLockedUI {
		return
	}
	a.polish.mu.Lock()
	if a.polish.started {
		a.polish.mu.Unlock()
		return
	}
	a.polish.started = true
	a.polish.mu.Unlock()

	if s := a.prefs; adoptPolish(&s) {
		a.updateSettings(func(s *settings.Settings) { adoptPolish(s) })
	}
	a.refreshPolishDisk()
	if !usesBundledPolish(a.prefs) {
		return
	}
	if _, _, ok := a.polishEngineBin(); !ok {
		return
	}
	spec := a.selectedPolishSpec()
	st := a.polishStatusSnapshot()[spec.ID]
	if st.Installed {
		a.switchPolishEngine(spec, true)
		return
	}
	a.startPolishDownload(spec, true)
}

// retryPolish stops any failed run, refreshes disk, and retries the selected tier.
func (a *app) retryPolish() {
	a.setProblem(problemPolish, "", nil)
	a.refreshPolishDisk()
	if !usesBundledPolish(a.prefs) {
		return
	}
	spec := a.selectedPolishSpec()
	st := a.polishStatusSnapshot()[spec.ID]
	if st.Installed {
		a.switchPolishEngine(spec, true)
		return
	}
	a.startPolishDownload(spec, true)
}

// stopPolish cancels all polish downloads and stops the engine (quit).
func (a *app) stopPolish() {
	a.polish.mu.Lock()
	a.polish.engineSeq++
	a.polish.started = false
	var dls []*polishDownload
	for _, dl := range a.polish.downloads {
		dls = append(dls, dl)
	}
	eng := a.polish.engine
	a.polish.mu.Unlock()

	for _, dl := range dls {
		dl.cancel()
	}
	if eng != nil {
		eng.cancel()
	}
	for _, dl := range dls {
		<-dl.done
	}
	if eng != nil {
		<-eng.done
	}
}

// downloadPolishModel starts downloading the given polish tier from the UI.
func (a *app) downloadPolishModel(id string) {
	spec, ok := polishSpecByID(id)
	if !ok {
		return
	}
	useAfter := a.selectedPolishSpec().ID == spec.ID && usesBundledPolish(a.prefs)
	a.startPolishDownload(spec, useAfter)
}

func (a *app) startPolishDownload(spec polishSpec, useAfter bool) {
	path := a.polishModelPathFor(spec)
	client, hosts := a.polishHTTPClientAndHosts()

	a.polish.mu.Lock()
	if a.polish.downloads == nil {
		a.polish.downloads = map[string]*polishDownload{}
	}
	if a.polish.status == nil {
		a.polish.status = map[string]polishTierStatus{}
	}
	if existing := a.polish.downloads[spec.ID]; existing != nil {
		if useAfter {
			existing.useAfter = true
		}
		a.polish.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	dl := &polishDownload{cancel: cancel, done: make(chan struct{}), useAfter: useAfter}
	a.polish.downloads[spec.ID] = dl
	st := a.polish.status[spec.ID]
	st.Downloading = true
	st.Err = ""
	st.Done = partSize(path)
	st.Total = spec.SizeBytes
	a.polish.status[spec.ID] = st
	a.polish.mu.Unlock()

	go func() {
		defer close(dl.done)
		lastPct := -1
		progress := func(done, total int64) {
			if total <= 0 {
				total = spec.SizeBytes
			}
			pct := int(done * 100 / max(total, 1))
			if pct == lastPct {
				return
			}
			lastPct = pct
			a.polish.mu.Lock()
			cur := a.polish.status[spec.ID]
			cur.Downloading = true
			cur.Done = done
			cur.Total = total
			a.polish.status[spec.ID] = cur
			notify := dl.useAfter && pct%5 == 0
			a.polish.mu.Unlock()
			a.post(func() {
				if notify {
					mb := total >> 20
					a.setProblem(problemPolish, "downloading", &core.Notification{
						Severity: core.SeverityInfo,
						Title:    i18n.T("Downloading the clean-up model"),
						Body:     i18n.T("%d%% of %d MB. Transcribe types the text as recognised until it is ready.", pct, mb),
					})
				}
			})
		}

		var err error
		if need := max(int64(0), spec.SizeBytes-partSize(path)); need > 0 {
			if free, ferr := polishDiskFree(filepath.Dir(path)); ferr == nil && free < need+polishDiskReserve {
				err = fmt.Errorf("not enough disk space: need %s free, only %s available", uitext.HumanBytes(need+polishDiskReserve), uitext.HumanBytes(free))
			}
		}
		if err == nil {
			err = a.ensurePolishModelWith(ctx, client, hosts, spec.RelPath, path, spec.SHA256, progress)
		}

		a.polish.mu.Lock()
		delete(a.polish.downloads, spec.ID)
		cur := a.polish.status[spec.ID]
		cur.Downloading = false
		cur.PartBytes = partSize(path)
		if err == nil {
			if fi, serr := os.Stat(path); serr == nil {
				cur.Installed = true
				cur.SizeOnDisk = fi.Size()
			}
			cur.Err = ""
		} else if ctx.Err() == nil {
			cur.Err = err.Error()
		}
		shouldUse := dl.useAfter
		a.polish.status[spec.ID] = cur
		a.polish.mu.Unlock()

		if err == nil {
			a.post(func() {
				a.storageInvalidated()
				a.setProblem(problemPolish, "", nil)
				if shouldUse && usesBundledPolish(a.prefs) && a.selectedPolishSpec().ID == spec.ID {
					a.switchPolishEngine(spec, false)
				}
			})
			return
		}
		if ctx.Err() == nil {
			a.polishLog("error", "clean-up model download ("+spec.ID+"): "+err.Error())
			a.post(func() {
				if shouldUse {
					a.setProblem(problemPolish, "download", &core.Notification{
						Severity: core.SeverityWarning,
						Title:    i18n.T("Could not download the clean-up model"),
						Body:     i18n.T("Transcribe types the text as recognised until it is ready. Click Retry or restart Voxt to try again."),
						Link:     linkRetryPolish,
					})
				}
			})
		} else if shouldUse {
			a.post(func() { a.setProblem(problemPolish, "", nil) })
		}
	}()
}

// cancelPolishModel cancels an in-flight download for id, keeping .part for resume.
func (a *app) cancelPolishModel(id string) {
	a.polish.mu.Lock()
	dl := a.polish.downloads[id]
	a.polish.mu.Unlock()
	if dl != nil {
		dl.cancel()
	}
}

// usePolishModel switches the active Utter polish tier to an installed tier.
func (a *app) usePolishModel(id string) {
	spec, ok := polishSpecByID(id)
	if !ok {
		return
	}
	a.refreshPolishDisk()
	if !a.polishStatusSnapshot()[spec.ID].Installed {
		return
	}
	if a.prefs.Models.PolishTierValue() != spec.Tier {
		a.updateSettings(func(s *settings.Settings) { s.Models.PolishTier = spec.Tier })
	}
	a.setProblem(problemPolish, "", nil)
	if usesBundledPolish(a.prefs) {
		a.switchPolishEngine(spec, false)
	}
}

// deletePolishModel cancels any download for id, stops the engine if running
// id, deletes the GGUF and .part files, and falls back cleanly if id was active.
func (a *app) deletePolishModel(id string) {
	spec, ok := polishSpecByID(id)
	if !ok {
		return
	}
	path := a.polishModelPathFor(spec)
	a.polish.mu.Lock()
	dl := a.polish.downloads[spec.ID]
	a.polish.mu.Unlock()
	if dl != nil {
		dl.cancel()
	}

	go func() {
		if dl != nil {
			<-dl.done
		}
		a.polish.switchMu.Lock()
		a.polish.mu.Lock()
		var stopEng *polishEngineRun
		if a.polish.engine != nil && a.polish.engine.tierID == spec.ID {
			a.polish.engineSeq++
			stopEng = a.polish.engine
		}
		a.polish.mu.Unlock()

		if stopEng != nil {
			stopEng.cancel()
			<-stopEng.done
		}
		_ = os.Remove(path)
		_ = os.Remove(path + ".part")
		a.polish.switchMu.Unlock()

		a.refreshPolishDisk()
		a.post(func() {
			a.storageInvalidated()
			if a.selectedPolishSpec().ID != spec.ID {
				return
			}
			// If the other tier is installed, fall back seamlessly; otherwise
			// stay stopped cleanly until the user downloads a tier again.
			snap := a.polishStatusSnapshot()
			for _, other := range polishCatalog {
				if other.ID != spec.ID && snap[other.ID].Installed {
					a.updateSettings(func(s *settings.Settings) { s.Models.PolishTier = other.Tier })
					if usesBundledPolish(a.prefs) {
						a.switchPolishEngine(other, false)
					}
					return
				}
			}
			a.setProblem(problemPolish, "", nil)
		})
	}()
}

// switchPolishEngine serializes stopping any old voxt_polish_cpp process,
// verifying the target GGUF checksum, and launching the new engine process.
func (a *app) switchPolishEngine(spec polishSpec, redownloadOnCorrupt bool) {
	bin, prompt, ok := a.polishEngineBin()
	if !ok {
		return
	}
	model := a.polishModelPathFor(spec)

	sw := make(chan struct{})
	a.polish.mu.Lock()
	a.polish.engineSeq++
	seq := a.polish.engineSeq
	a.polish.switching = sw
	a.polish.mu.Unlock()

	go func() {
		defer func() {
			a.polish.mu.Lock()
			if a.polish.switching == sw {
				a.polish.switching = nil
			}
			a.polish.mu.Unlock()
			close(sw)
		}()
		a.polish.switchMu.Lock()
		defer a.polish.switchMu.Unlock()

		a.polish.mu.Lock()
		if seq != a.polish.engineSeq {
			a.polish.mu.Unlock()
			return
		}
		old := a.polish.engine
		a.polish.mu.Unlock()

		if old != nil {
			old.cancel()
			<-old.done
		}

		a.polish.mu.Lock()
		if seq != a.polish.engineSeq {
			a.polish.mu.Unlock()
			return
		}
		a.polish.mu.Unlock()

		if err := a.polishVerifySHA(model, spec.SHA256); err != nil {
			a.polishLog("warning", "clean-up model ("+spec.ID+") failed check: "+err.Error())
			if !os.IsNotExist(err) {
				_ = os.Remove(model)
			}
			a.refreshPolishDisk()
			a.polish.mu.Lock()
			if a.polish.status == nil {
				a.polish.status = map[string]polishTierStatus{}
			}
			st := a.polish.status[spec.ID]
			st.Installed = false
			st.SizeOnDisk = 0
			if !redownloadOnCorrupt {
				st.Err = err.Error()
			}
			a.polish.status[spec.ID] = st
			a.polish.mu.Unlock()
			a.post(func() {
				if redownloadOnCorrupt {
					a.startPolishDownload(spec, true)
				}
			})
			return
		}

		ctx, cancel := context.WithCancel(context.Background())
		eng := &polishEngineRun{tierID: spec.ID, cancel: cancel, ready: make(chan struct{}), done: make(chan struct{})}
		a.polish.mu.Lock()
		if seq != a.polish.engineSeq {
			a.polish.mu.Unlock()
			cancel()
			return
		}
		a.polish.engine = eng
		a.polish.mu.Unlock()

		go func() {
			defer close(eng.done)
			defer eng.markReady()
			defer func() {
				a.polish.mu.Lock()
				if a.polish.engine == eng {
					a.polish.engine = nil
					a.polish.activePort = 0
				}
				a.polish.mu.Unlock()
			}()
			setPort := func(port int) {
				// A crash-restart picks a fresh port and reloads weights; reset
				// readiness before starting the new process so callers wait for
				// /health instead of hitting connection refused.
				eng.resetReady()
				a.polish.mu.Lock()
				if a.polish.engine == eng {
					a.polish.activePort = port
				}
				a.polish.mu.Unlock()
			}
			onReady := func(port int) {
				a.polish.mu.Lock()
				if a.polish.engine == eng {
					a.polish.activePort = port
				}
				a.polish.mu.Unlock()
				eng.markReady()
			}
			gaveUp := a.polishRunEngine(ctx, bin, model, prompt, setPort, onReady)
			if gaveUp && ctx.Err() == nil {
				a.post(func() {
					a.setProblem(problemPolish, "engine", &core.Notification{
						Severity: core.SeverityWarning,
						Title:    i18n.T("Clean-up engine stopped"),
						Body:     i18n.T("The local clean-up engine exited repeatedly. Transcribe types the text as recognised until it restarts."),
						Link:     linkRetryPolish,
					})
				})
			}
		}()
	}()
}

// polishModelsModel returns the Utter text polish section view state, or nil
// in non-Utter builds.
func (a *app) polishModelsModel() *polishModelsViewState {
	if !utterLockedUI {
		return nil
	}
	return buildPolishModelsViewState(
		i18n.CurrentTranslator(),
		a.prefs.Models.PolishTierValue(),
		a.polishStatusSnapshot(),
	)
}
