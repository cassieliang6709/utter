package main

import (
	"testing"

	"github.com/sgl-project/sglang-omni/Voxt/internal/helper/proto"
	"github.com/sgl-project/sglang-omni/Voxt/internal/session"
)

// TestIdleStartAcceptedWhileDeactivateConfigureInFlight: right after a
// session ends, syncHotkeys sends active=false with a higher hotkeyGen. A
// Right Option tap decided by the helper just before that configure lands
// must still start a new recording while idle, instead of being dropped.
func TestIdleStartAcceptedWhileDeactivateConfigureInFlight(t *testing.T) {
	set, keys, _ := fileSetup(t, "hello", &fakeChat{text: "Hello."})
	ev := script(t, hotkeyLine(0, "transcribe/0", proto.PhaseTrigger))
	a := newSessionApp(t, ev, set, keys)
	a.pump("first recording", func() bool { return a.sess.State == session.Recording })
	s1 := a.sess.ID
	genDuringS1 := a.hotkeyGen
	a.stopSession()
	a.pump("first session ended", func() bool { return a.sess.State.Ended() })
	if a.hotkeyGen <= genDuringS1 {
		t.Fatalf("expected hotkeyGen to advance on session end: got %d, was %d", a.hotkeyGen, genDuringS1)
	}
	// Helper fires transcribe/0 tagged with genDuringS1 before active=false arrives.
	a.hotkeyFired(proto.HotkeyEventParams{Binding: "transcribe/0", Phase: proto.PhaseTrigger, Behavior: proto.BehaviorTap, Generation: genDuringS1})
	a.pump("second recording", func() bool { return a.sess.State == session.Recording && a.sess.ID != s1 })
}
