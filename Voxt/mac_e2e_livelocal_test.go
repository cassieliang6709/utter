package main

// UTTER.md's measurement: Transcribe sessions over the real helper playing
// recordings, the real Omni speech model and a language model served on
// this Mac, with Transcribe.LiveCleanLocal off and on.
//
//	VOXTNEW_MAC_E2E=1 VOXTNEW_LIVELOCAL=1 VOXTNEW_OMNI_RUNTIME=/Applications/Voxt.app/Contents/Resources/omni \
//	VOXTNEW_OMNI_MODELS="asr.fast=…;vad.silero=…" VOXTNEW_LIVELOCAL_SETTINGS=/tmp/voxt-settings.json \
//	VOXTNEW_LIVELOCAL_WAVS=/tmp/voxt-wavs VOXTNEW_LIVELOCAL_ROUNDS=3 \
//	go test -count=1 -run TestMacE2ELiveLocal -v -timeout 60m .
//
// VOXTNEW_LIVELOCAL_SETTINGS is the app's settings (voxtnew.db, documents
// key settings:app). VOXTNEW_LIVELOCAL_PIECES=after/min/target/max seconds
// overrides the speech model's piece policy (-1/0/0/0: no pieces);
// VOXTNEW_LIVELOCAL_ENHANCE=0 runs without the language model (the speech
// model alone on the GPU). The last MEASURE lines give each setting's
// median, p90 and slowest Stop-to-end over all recordings.

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sgl-project/sglang-omni/Voxt/internal/asr"
	"github.com/sgl-project/sglang-omni/Voxt/internal/core"
	"github.com/sgl-project/sglang-omni/Voxt/internal/helper/proto"
	"github.com/sgl-project/sglang-omni/Voxt/internal/local"
	"github.com/sgl-project/sglang-omni/Voxt/internal/models"
	"github.com/sgl-project/sglang-omni/Voxt/internal/omni"
	"github.com/sgl-project/sglang-omni/Voxt/internal/providers"
	"github.com/sgl-project/sglang-omni/Voxt/internal/session"
	"github.com/sgl-project/sglang-omni/Voxt/internal/settings"
	"github.com/sgl-project/sglang-omni/Voxt/internal/store"
)

func TestMacE2ELiveLocal(t *testing.T) {
	if os.Getenv("VOXTNEW_LIVELOCAL") != "1" {
		t.Skip("local measurement")
	}
	bin := macE2E(t)
	folders := map[string]string{}
	for _, item := range strings.Split(os.Getenv("VOXTNEW_OMNI_MODELS"), ";") {
		if id, dir, ok := strings.Cut(strings.TrimSpace(item), "="); ok {
			folders[id] = dir
		}
	}
	raw, err := os.ReadFile(os.Getenv("VOXTNEW_LIVELOCAL_SETTINGS"))
	if err != nil {
		t.Fatal(err)
	}
	user := settings.Defaults()
	if err := json.Unmarshal(raw, &user); err != nil {
		t.Fatal(err)
	}
	user.Dictionary.Glossary = false // decision 2A: the >30-term gate stays out of the comparison
	user.Features.Transcribe.ASR = models.ASRFast
	user.Features.Transcribe.CleanAfterStop = false
	user.General.MainLanguage = "zh" // the app fills it in from the Mac's language
	if os.Getenv("VOXTNEW_LIVELOCAL_ENHANCE") == "0" {
		user.Features.Transcribe.Enhance = false
	}
	llmID := user.Features.Transcribe.LLM
	if llmID == "" {
		llmID = user.Providers.LLM[0].ID
	}
	user.Features.Transcribe.LLM = llmID
	rounds, _ := strconv.Atoi(os.Getenv("VOXTNEW_LIVELOCAL_ROUNDS"))
	rounds = max(rounds, 1)
	wavs, _ := filepath.Glob(filepath.Join(os.Getenv("VOXTNEW_LIVELOCAL_WAVS"), "*.wav"))
	sort.Strings(wavs)

	exe, _ := os.Executable()
	server, err := omni.Locate(exe)
	if err != nil {
		t.Fatal(err)
	}
	rt := omni.NewRuntime(omni.Config{Binary: server, Log: func(level, msg string) {}})
	defer rt.Close()
	v, err := omni.NewVAD(rt, folders[models.VADSilero])
	if err != nil {
		t.Fatal(err)
	}
	base, err := omni.NewASR(rt, models.ASRFast, folders[models.ASRFast])
	if err != nil {
		t.Fatal(err)
	}
	a := base.WithVAD(v)
	if spec := os.Getenv("VOXTNEW_LIVELOCAL_PIECES"); spec != "" {
		a = a.WithPieces(liveLocalPieces(t, spec))
	}
	svc := providers.NewServices(macOmniLocal{p: a, m: local.Model{Kind: local.ASR, ID: models.ASRFast, Name: "fast", Stream: true}},
		func(local.Kind, settings.Provider) string { return "custom" },
		func(_ context.Context, p settings.Provider) (local.Chat, error) {
			return providers.Open(p, "", http.DefaultClient)
		},
		nil)
	svc.SetReady(local.LLM, user.Providers.LLM)

	lib, err := openLibrary(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer lib.close()
	var mu sync.Mutex
	cur := user
	var logs []string
	ended := make(chan session.Snapshot, 4)
	seen := make(chan session.Snapshot, 4096)

	type row struct {
		wav            string
		on             bool
		audio, stopEnd time.Duration
		asr, llm       time.Duration
		live           string
	}
	var rows []row
	for _, wav := range wavs {
		pcmRaw, _ := os.ReadFile(wav)
		pcm, _, _, err := asr.ReadWAV(pcmRaw)
		if err != nil {
			t.Fatal(err)
		}
		dur := time.Duration(len(pcm)/2) * time.Second / 16000
		h := startMacHelper(t, bin, envCaptureFile+"="+wav)
		front := macCall[proto.App](t, h, proto.MethodAppFrontmost, nil)
		text := &macText{t: t, h: h, pid: front.PID}
		mgr := session.New(session.Config{
			Audio: session.HelperAudio{H: h}, Text: text, Resolve: resolver(svc), History: lib.store.History(),
			Glossary: func(ctx context.Context) ([]store.Term, error) { return nil, nil },
			Settings: func() settings.Settings { mu.Lock(); defer mu.Unlock(); return cur },
			OnChange: func(sn session.Snapshot) {
				select {
				case seen <- sn:
				default:
				}
				if sn.State.Ended() {
					ended <- sn
				}
			},
			Log: func(level, msg string) {
				mu.Lock()
				logs = append(logs, msg)
				mu.Unlock()
			},
			LLMTimeout: 20 * time.Second,
			NewID:      func() string { return core.NewID(time.Now()) },
		})
		// A warm-up session per recording (the speech server, the prompt cache), not counted.
		for i := -1; i < 2*rounds; i++ {
			on := i%2 == 1
			mu.Lock()
			cur.Features.Transcribe.LiveCleanLocal = on
			logs = nil
			mu.Unlock()
			for len(seen) > 0 {
				<-seen
			}
			sid, err := mgr.Start(session.StartRequest{Kind: store.KindTranscribe, Target: front})
			if err != nil {
				t.Fatal(err)
			}
			var stopAt time.Time
			lastPartial := ""
			var heardAt time.Time
			var changes []time.Time // partial changes while recording
			stop := (<-chan time.Time)(nil)
			var end session.Snapshot
			deadline := time.After(dur + 90*time.Second)
			for end.ID == "" {
				select {
				case sn := <-seen:
					if sn.Partial != "" && sn.Partial != lastPartial && stopAt.IsZero() {
						changes = append(changes, time.Now())
					}
					if sn.Partial != "" {
						lastPartial = sn.Partial
					}
					if stop == nil && stopAt.IsZero() && !sn.HeardAt.IsZero() {
						heardAt = time.Now()
						stop = time.After(dur + 500*time.Millisecond)
					}
				case <-stop:
					stop = nil
					stopAt = time.Now()
					mgr.Stop(sid)
				case end = <-ended:
				case <-deadline:
					t.Fatal("no end")
				}
			}
			stopEnd := time.Since(stopAt)
			mu.Lock()
			live := ""
			for _, l := range logs {
				if strings.Contains(l, "live clean-up") || strings.Contains(l, "while recording") || strings.Contains(l, "reused") {
					live += " | " + l
				}
			}
			mu.Unlock()
			t.Logf("RUN %s on=%v state=%s audio=%v stop→end=%v asr=%v llm=%v total-audio=%v result=%q%s",
				filepath.Base(wav), on, end.State, end.Timings.Audio.Round(time.Millisecond), stopEnd.Round(time.Millisecond),
				end.Timings.ASR.Round(time.Millisecond), end.Timings.LLM.Round(time.Millisecond),
				(end.Timings.Total - end.Timings.Audio).Round(time.Millisecond), end.Result, live)
			first, gap, tail := time.Duration(-1), time.Duration(0), time.Duration(-1)
			if len(changes) > 0 {
				first = changes[0].Sub(heardAt)
				tail = changes[len(changes)-1].Sub(heardAt.Add(dur))
			}
			if len(changes) > 1 {
				gap = changes[len(changes)-1].Sub(changes[0]) / time.Duration(len(changes)-1)
			}
			t.Logf("PREVIEW %s on=%v first=%v updates=%d meangap=%v tail=%v", filepath.Base(wav), on,
				first.Round(time.Millisecond), len(changes), gap.Round(time.Millisecond), tail.Round(time.Millisecond))
			t.Logf("TEXT %s on=%v\n  live:  %q\n  final: %q", filepath.Base(wav), on, lastPartial, end.Raw)
			if i >= 0 {
				rows = append(rows, row{wav: filepath.Base(wav), on: on, audio: end.Timings.Audio, stopEnd: stopEnd,
					asr: end.Timings.ASR, llm: end.Timings.LLM})
			}
		}
		h.Stop()
	}
	for _, on := range []bool{false, true} {
		for _, wav := range wavs {
			var xs []time.Duration
			for _, r := range rows {
				if r.on == on && r.wav == filepath.Base(wav) {
					xs = append(xs, r.stopEnd)
				}
			}
			t.Logf("MEASURE on=%v %s stop→end %v", on, filepath.Base(wav), xs)
		}
		var all []time.Duration
		for _, r := range rows {
			if r.on == on {
				all = append(all, r.stopEnd)
			}
		}
		if len(all) > 0 {
			sort.Slice(all, func(i, j int) bool { return all[i] < all[j] })
			p90 := all[min(len(all)-1, (9*len(all)+9)/10-1)]
			t.Logf("MEASURE on=%v all n=%d stop→end median %v p90 %v max %v", on, len(all),
				all[len(all)/2].Round(time.Millisecond), p90.Round(time.Millisecond), all[len(all)-1].Round(time.Millisecond))
		}
	}
}

// liveLocalPieces reads VOXTNEW_LIVELOCAL_PIECES: after/min/target/max in seconds.
func liveLocalPieces(t *testing.T, spec string) omni.Pieces {
	t.Helper()
	parts := strings.Split(spec, "/")
	if len(parts) != 4 {
		t.Fatalf("VOXTNEW_LIVELOCAL_PIECES %q: want after/min/target/max", spec)
	}
	var d [4]time.Duration
	for i, p := range parts {
		s, err := strconv.ParseFloat(p, 64)
		if err != nil {
			t.Fatalf("VOXTNEW_LIVELOCAL_PIECES %q: %v", spec, err)
		}
		d[i] = time.Duration(s * float64(time.Second))
	}
	return omni.Pieces{After: d[0], Min: d[1], Target: d[2], Max: d[3]}
}
