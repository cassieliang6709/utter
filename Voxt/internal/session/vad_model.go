package session

import (
	"context"
	"time"

	"github.com/sgl-project/sglang-omni/Voxt/internal/asr"
	"github.com/sgl-project/sglang-omni/Voxt/internal/dsp"
	"github.com/sgl-project/sglang-omni/Voxt/internal/vad"
)

// The voice activity model (Services.VAD: Silero on the Omni runtime)
// finds the speech where it is there; the energy detector stays the
// fallback when there is no model or it fails. Either way the settings'
// VAD.Off turns detection off.

// vadSpeechTimeout bounds the model's look for the speech in a whole
// recording.
const vadSpeechTimeout = 5 * time.Second

// gate is the gate a streaming speech model's audio goes through (the
// leading silence held back), nil when the detection is off; with the
// model's stream detector when there is one (close it at the end).
func (r *run) gate() (*vad.Gate, func()) {
	p, ok := r.vadParams()
	if !ok {
		return nil, func() {}
	}
	g := vad.NewGate(asr.SampleRate, p)
	if r.svc.VAD == nil {
		return g, func() {}
	}
	// The session's context bounds the stream (the model bounds its own
	// start); the recording waits meanwhile, in memory.
	ms, err := r.svc.VAD.Open(r.ctx)
	if err != nil {
		if r.ctx.Err() == nil {
			r.logf("warning", "voice activity model: %v; using the energy detector", err)
		}
		return g, func() {}
	}
	g.UseModel(ms)
	return g, ms.Close
}

// noteGate logs how the stream's detection went.
func (r *run) noteGate(g *vad.Gate) {
	if err := g.ModelErr(); err != nil {
		r.logf("warning", "voice activity model failed during the recording (%v): the energy detector went on", err)
	}
}

// modelAnalysis is the model's speech in the recording pcm (energy is
// the energy detector's analysis of it, kept for the log's levels);
// false without a model or when it fails.
func (r *run) modelAnalysis(pcm []byte, energy vad.Analysis) (vad.Analysis, bool) {
	if r.svc.VAD == nil {
		return vad.Analysis{}, false
	}
	ctx, cancel := context.WithTimeout(r.ctx, vadSpeechTimeout)
	defer cancel()
	segs, err := r.svc.VAD.Speech(ctx, pcm, asr.SampleRate)
	if err != nil {
		if r.ctx.Err() == nil {
			r.logf("warning", "voice activity model: %v; using the energy detector", err)
		}
		return vad.Analysis{}, false
	}
	an := vad.FromSegments(segs, len(pcm)/2, energy)
	r.logf("info", "voice activity model: %d segments", len(an.Segments))
	return an, true
}

// finalLeadAudio prepares the gated-out leading bytes for Final recognition.
// When the leveler already boosted audio during the held prefix, levLead keeps
// that adaptive gain; when the leveler only ramped up on the opening chunk,
// the settled gain is applied to hpLead so soft opening syllables stay audible.
func finalLeadAudio(hpLead, levLead []byte, dropped int, levHadGain bool, lev *dsp.Leveler, dp dsp.Params) []byte {
	if !levHadGain && lev != nil && lev.GainDB() > 0.5 && len(hpLead) > 0 {
		n := min(dropped, len(hpLead)) &^ 1
		return dsp.ApplyGain(hpLead[:n], asr.SampleRate, dp, lev.GainDB())
	}
	n := min(dropped, len(levLead)) &^ 1
	out := make([]byte, n)
	copy(out, levLead[:n])
	return out
}

// softSpeechRecoveryMinGainDB avoids re-running the VAD model on loud
// non-speech noise (fans, clicks) that the streaming model already heard at
// full volume and rejected.
const softSpeechRecoveryMinGainDB = 3.0

// recoverSoftStreamSpeech re-evaluates a closed recording whose streaming VAD
// gate never opened: if whole-file noise-floor estimation finds quiet signal
// needing >= 3 dB gain and the VAD model confirms speech on the boosted audio,
// it returns the boosted recording so soft-voice utterances are not discarded.
func (r *run) recoverSoftStreamSpeech() (dsp.File, bool) {
	if r.svc.VAD == nil {
		return dsp.File{}, false
	}
	dp, dspOn := r.dspParams()
	if !dspOn || dp.LevelOff {
		return dsp.File{}, false
	}
	vp, vadOn := r.vadParams()
	if !vadOn {
		return dsp.File{}, false
	}
	raw := r.pcm.bytes()
	if len(raw) == 0 {
		return dsp.File{}, false
	}
	f := dsp.ProcessFile(raw, asr.SampleRate, dp, vp)
	if !f.Analysis.Speech || f.Report.GainDB < softSpeechRecoveryMinGainDB {
		return dsp.File{}, false
	}
	ctx, cancel := context.WithTimeout(r.ctx, vadSpeechTimeout)
	defer cancel()
	segs, err := r.svc.VAD.Speech(ctx, f.PCM, asr.SampleRate)
	if err != nil || len(segs) == 0 {
		return dsp.File{}, false
	}
	r.logf("info", "voice activity: recovered soft speech after %+.1f dB boost (%d segments)", f.Report.GainDB, len(segs))
	return f, true
}
