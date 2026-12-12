package session

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/sgl-project/sglang-omni/Voxt/internal/asr"
	"github.com/sgl-project/sglang-omni/Voxt/internal/settings"
	"github.com/sgl-project/sglang-omni/Voxt/internal/vad"
)

// levelThresholdVAD models Silero VAD's real-world sensitivity cliff on raw
// un-boosted quiet speech: frames quieter than minSpeechDB get p = 0.1,
// frames at or above minSpeechDB get p = 0.9.
type levelThresholdVAD struct {
	minSpeechDB float64
}

func (m *levelThresholdVAD) Speech(_ context.Context, pcm []byte, _ int) ([]vad.Segment, error) {
	const chunk = 512
	var segs []vad.Segment
	for off := 0; off+chunk*2 <= len(pcm); off += chunk * 2 {
		if vad.LevelDB(pcm[off:off+chunk*2]) >= m.minSpeechDB {
			start, end := off/2, off/2+chunk
			if n := len(segs); n > 0 && segs[n-1].End == start {
				segs[n-1].End = end
			} else {
				segs = append(segs, vad.Segment{Start: start, End: end})
			}
		}
	}
	return segs, nil
}

func (m *levelThresholdVAD) Open(ctx context.Context) (vad.ModelStream, error) {
	return &levelThresholdVADStream{minSpeechDB: m.minSpeechDB, ctx: ctx}, nil
}

type levelThresholdVADStream struct {
	minSpeechDB float64
	ctx         context.Context
	buf         []byte
}

func (s *levelThresholdVADStream) Chunk() int         { return 512 }
func (s *levelThresholdVADStream) Threshold() float64 { return 0.5 }
func (s *levelThresholdVADStream) Close()             {}

func (s *levelThresholdVADStream) Feed(pcm []byte) ([]float64, error) {
	if err := s.ctx.Err(); err != nil {
		return nil, err
	}
	s.buf = append(s.buf, pcm...)
	var probs []float64
	const chunkBytes = 512 * 2
	for len(s.buf) >= chunkBytes {
		p := 0.1
		if vad.LevelDB(s.buf[:chunkBytes]) >= s.minSpeechDB {
			p = 0.9
		}
		probs = append(probs, p)
		s.buf = s.buf[chunkBytes:]
	}
	return probs, nil
}

// leadRecordingStreamer wraps fakeStreamer so tests can inspect SetFinalLead
// alongside streamed Send bytes.
type leadRecordingStreamer struct {
	final string
	mu    sync.Mutex
	last  *leadRecordingStream
}

func (s *leadRecordingStreamer) Caps() asr.Caps { return asr.Caps{Stream: true, Prompt: true} }

func (s *leadRecordingStreamer) Open(_ context.Context, _ asr.StreamRequest) (asr.Stream, error) {
	st := &leadRecordingStream{final: s.final, events: make(chan asr.Event, 4)}
	s.mu.Lock()
	s.last = st
	s.mu.Unlock()
	return st, nil
}

type leadRecordingStream struct {
	final  string
	events chan asr.Event
	mu     sync.Mutex
	lead   []byte
	sent   []byte
	closed bool
}

func (s *leadRecordingStream) SetFinalLead(pcm []byte) {
	s.mu.Lock()
	s.lead = append([]byte(nil), pcm...)
	s.mu.Unlock()
}

func (s *leadRecordingStream) Send(pcm []byte) error {
	s.mu.Lock()
	s.sent = append(s.sent, pcm...)
	s.mu.Unlock()
	return nil
}

func (s *leadRecordingStream) Finish() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.events <- asr.Event{Kind: asr.EventFinal, Text: s.final, Result: asr.Result{Text: s.final}}
		close(s.events)
		s.closed = true
	}
	return nil
}

func (s *leadRecordingStream) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		close(s.events)
		s.closed = true
	}
}

func (s *leadRecordingStream) Events() <-chan asr.Event { return s.events }

// TestStreamFinalLeadRecoversGatedSoftOpening verifies that when a streaming
// VAD gate holds back a soft -45 dBFS opening before opening on louder speech,
// SetFinalLead receives the complete HighPass + Leveler boosted leading audio
// so Final decodes from sample 0 without losing the opening words.
func TestStreamFinalLeadRecoversGatedSoftOpening(t *testing.T) {
	softOpening := tone(asr.BytesPerSecond/10, 220, 0.008) // ~-45 dBFS
	st := &leadRecordingStreamer{final: "complete sentence"}
	h := newHarness(t, st, nil, nil)
	// Model opens only at frame 20 (2.0 s), holding back ~1.7 s of soft opening.
	h.vadModel = &fakeVAD{speaks: func(n int) bool { return n >= 20 && n < 30 }}
	var pcm []byte
	for i := range 30 {
		if i < 5 {
			pcm = append(pcm, quietFrame...)
		} else if i < 20 {
			pcm = append(pcm, softOpening...)
		} else {
			pcm = append(pcm, frame...)
		}
	}
	h.audio.file, h.audio.drained = pcm, make(chan struct{})
	id := h.start()
	select {
	case <-h.audio.drained:
	case <-time.After(5 * time.Second):
		t.Fatal("recording did not drain")
	}
	h.m.Stop(id)
	end := h.rec.wait(t)
	if end.State != Done || end.Result != "complete sentence" {
		t.Fatalf("end = %+v", end)
	}
	st.mu.Lock()
	rec := st.last
	st.mu.Unlock()
	rec.mu.Lock()
	lead, sent := append([]byte(nil), rec.lead...), append([]byte(nil), rec.sent...)
	rec.mu.Unlock()

	if len(lead) == 0 {
		t.Fatal("expected SetFinalLead to recover gated leading audio, got 0 bytes")
	}
	if total := len(lead) + len(sent); total != len(pcm) {
		t.Fatalf("lead (%d) + sent (%d) = %d bytes, want full recording %d bytes", len(lead), len(sent), total, len(pcm))
	}
	// The soft -45 dBFS opening inside lead (0.6 s..1.5 s) should be boosted by Leveler.
	rawOpeningDB := vad.LevelDB(softOpening)
	leadOpeningDB := vad.LevelDB(lead[6*len(softOpening) : 15*len(softOpening)])
	if leadOpeningDB < rawOpeningDB+6 {
		t.Errorf("recovered lead opening was not boosted: got %.1f dBFS (raw %.1f dBFS)", leadOpeningDB, rawOpeningDB)
	}
}

// TestSoftSpeechFromStartRecoveredInsteadOfNoSpeech verifies that a -45 dBFS
// utterance starting immediately at t=0 (below InitFloorDB + OnsetDB so raw
// Silero misses it) is recovered via whole-file gain + Silero verification
// instead of failing with ProblemNoSpeech.
func TestSoftSpeechFromStartRecoveredInsteadOfNoSpeech(t *testing.T) {
	soft45 := tone(asr.BytesPerSecond/10, 220, 0.008) // ~-45 dBFS
	st := &leadRecordingStreamer{final: "soft start"}
	h := newHarness(t, st, nil, func(_ *Config, s *settings.Settings) {
		s.Audio.Clean.Off = false
	})
	// Silero model misses raw -45 dBFS but detects once boosted above -38 dBFS.
	h.vadModel = &levelThresholdVAD{minSpeechDB: -38}
	var pcm []byte
	for i := range 20 {
		if i < 16 {
			pcm = append(pcm, soft45...)
		} else {
			pcm = append(pcm, quietFrame...)
		}
	}
	h.audio.file, h.audio.drained = pcm, make(chan struct{})
	id := h.start()
	select {
	case <-h.audio.drained:
	case <-time.After(5 * time.Second):
		t.Fatal("recording did not drain")
	}
	h.m.Stop(id)
	end := h.rec.wait(t)
	if end.State != Done || end.Problem != nil || end.Result != "soft start" {
		t.Fatalf("soft speech was not recovered: end = %+v", end)
	}
	st.mu.Lock()
	rec := st.last
	st.mu.Unlock()
	rec.mu.Lock()
	total := len(rec.lead) + len(rec.sent)
	rec.mu.Unlock()
	if total != len(pcm) {
		t.Fatalf("recovered audio bytes = %d, want full %d", total, len(pcm))
	}
}

// TestPureSilenceWithSileroRemainsNoSpeech ensures pure silence is still
// accurately rejected as ProblemNoSpeech with 0 bytes sent to ASR.
func TestPureSilenceWithSileroRemainsNoSpeech(t *testing.T) {
	st := &leadRecordingStreamer{final: "hallucination"}
	h := newHarness(t, st, nil, nil)
	h.vadModel = &levelThresholdVAD{minSpeechDB: -38}
	h.audio.quiet = true
	id := h.start()
	h.speak(id, 20)
	end := h.rec.wait(t)
	if end.State != Done || end.Problem == nil || end.Problem.Code != ProblemNoSpeech || end.Result != "" {
		t.Fatalf("pure silence was not blocked: end = %+v", end)
	}
	st.mu.Lock()
	rec := st.last
	st.mu.Unlock()
	rec.mu.Lock()
	leadN, sentN := len(rec.lead), len(rec.sent)
	rec.mu.Unlock()
	if leadN != 0 || sentN != 0 || end.Timings.Sent != 0 {
		t.Fatalf("pure silence sent audio to ASR: lead=%d sent=%d timings.Sent=%v", leadN, sentN, end.Timings.Sent)
	}
}

// TestStreamFinalLeadCapsLongPreSpeechSilence verifies that waiting in silence
// for many seconds before speaking caps the lead audio prepended to Final to
// maxFinalLeadBytes (3 s) while still preserving the trailing soft opening right
// before the VAD gate opens.
func TestStreamFinalLeadCapsLongPreSpeechSilence(t *testing.T) {
	softOpening := tone(asr.BytesPerSecond/10, 220, 0.008) // ~-45 dBFS
	st := &leadRecordingStreamer{final: "after long pause"}
	h := newHarness(t, st, nil, func(_ *Config, s *settings.Settings) {
		s.Audio.VAD.MaxHoldMS = 15000
	})
	// Gate stays closed for 8.0 s (80 frames), then opens on speech at frame 80..90.
	h.vadModel = &fakeVAD{speaks: func(n int) bool { return n >= 80 && n < 90 }}
	var pcm []byte
	for i := range 90 {
		switch {
		case i < 65:
			pcm = append(pcm, quietFrame...)
		case i < 80:
			pcm = append(pcm, softOpening...)
		default:
			pcm = append(pcm, frame...)
		}
	}
	h.audio.file, h.audio.drained = pcm, make(chan struct{})
	id := h.start()
	select {
	case <-h.audio.drained:
	case <-time.After(5 * time.Second):
		t.Fatal("recording did not drain")
	}
	h.m.Stop(id)
	end := h.rec.wait(t)
	if end.State != Done || end.Result != "after long pause" {
		t.Fatalf("end = %+v", end)
	}
	st.mu.Lock()
	rec := st.last
	st.mu.Unlock()
	rec.mu.Lock()
	lead := append([]byte(nil), rec.lead...)
	rec.mu.Unlock()

	if len(lead) == 0 || len(lead) > maxFinalLeadBytes {
		t.Fatalf("lead = %d bytes, want in (0, %d]", len(lead), maxFinalLeadBytes)
	}
	// The trailing 1.0 s of lead immediately precedes the gate pre-roll and
	// must contain the boosted soft opening rather than the early 6.5 s silence.
	tail := lead[len(lead)-asr.BytesPerSecond:]
	if tailDB := vad.LevelDB(tail); tailDB <= vad.LevelDB(softOpening)+3 {
		t.Fatalf("trailing lead was not the boosted soft opening: got %.1f dBFS (raw %.1f dBFS)", tailDB, vad.LevelDB(softOpening))
	}
}
