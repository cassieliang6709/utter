package omni

import (
	"context"
	"testing"
	"time"

	"github.com/sgl-project/sglang-omni/Voxt/internal/asr"
	"github.com/sgl-project/sglang-omni/Voxt/internal/omni/omnitest"
)

// TestSetFinalLeadPrependsForFinalAndDisablesSessionReuse verifies that when
// SetFinalLead prepends leading audio withheld by the streaming VAD gate, the
// Final request receives lead + streamed audio from sample 0 and omits
// realtime_session so the server decodes the complete WAV rather than its
// truncated WebSocket buffer.
func TestSetFinalLeadPrependsForFinalAndDisablesSessionReuse(t *testing.T) {
	f := newFake(t, omnitest.Opts{Text: "完整开头"}, nil)
	a := f.asr(t, ASRFast)
	st, err := a.Open(context.Background(), asr.StreamRequest{SampleRate: sampleRate, Lang: "zh"})
	if err != nil {
		t.Fatal(err)
	}
	lead := tone(1000*time.Millisecond, 0.2)
	body := tone(1500*time.Millisecond, 0.3)
	setter, ok := st.(asr.FinalLeadSetter)
	if !ok {
		t.Fatal("*omni.live does not implement asr.FinalLeadSetter")
	}
	setter.SetFinalLead(lead)
	sendAll(t, st, body)
	if err := st.Finish(); err != nil {
		t.Fatal(err)
	}
	evs := drain(t, st)
	last := evs[len(evs)-1]
	if last.Kind != asr.EventFinal || last.Text != "完整开头" {
		t.Fatalf("final event = %+v", last)
	}
	wantDuration := 2500 * time.Millisecond
	if last.Result.Duration != wantDuration {
		t.Fatalf("final duration = %v, want %v", last.Result.Duration, wantDuration)
	}
	finals := f.records("final")
	if len(finals) != 1 {
		t.Fatalf("expected 1 Final request, got %d", len(finals))
	}
	if finals[0].Fields["realtime_session"] != "" {
		t.Errorf("realtime_session must be omitted when SetFinalLead prepended audio; got %q", finals[0].Fields["realtime_session"])
	}
	if finals[0].Fields["guessed_text"] != "" {
		t.Errorf("guessed_text must be omitted when SetFinalLead prepended audio; got %q", finals[0].Fields["guessed_text"])
	}
	wantSamples := (len(lead) + len(body)) / 2
	if got := finals[0].Samples; got != wantSamples {
		t.Errorf("Final WAV samples = %d, want %d (lead %d + body %d)", got, wantSamples, len(lead)/2, len(body)/2)
	}
}

// TestSetFinalLeadWithPiecesKeepsOffsetsSafe ensures prepending gated leading
// audio before long-recording segmentation keeps piece slicing and tail offsets
// exact and disables realtime_session reuse on piece requests.
func TestSetFinalLeadWithPiecesKeepsOffsetsSafe(t *testing.T) {
	f := newFake(t, omnitest.Opts{Text: "段"}, nil)
	a := piecesASR(t, f)
	st, err := a.Open(context.Background(), asr.StreamRequest{SampleRate: sampleRate, Lang: "zh"})
	if err != nil {
		t.Fatal(err)
	}
	lead := tone(800*time.Millisecond, 0.25)
	st.(asr.FinalLeadSetter).SetFinalLead(lead)
	longAudio := speechAndPauses(3)
	sendAll(t, st, longAudio)
	if err := st.Finish(); err != nil {
		t.Fatal(err)
	}
	evs := drain(t, st)
	last := evs[len(evs)-1]
	if last.Kind != asr.EventFinal {
		t.Fatalf("expected EventFinal, got %+v", last)
	}
	wantDuration := asr.Duration(lead, sampleRate) + asr.Duration(longAudio, sampleRate)
	if last.Result.Duration != wantDuration {
		t.Fatalf("final duration = %v, want %v", last.Result.Duration, wantDuration)
	}
	for _, req := range f.records("final") {
		if req.Fields["realtime_session"] != "" {
			t.Errorf("piece/final request reused realtime_session %q after SetFinalLead", req.Fields["realtime_session"])
		}
	}
}
