package main

import (
	"time"

	"github.com/egoist/mygo"
)

// newOverlayWin creates the overlay window at frame: an ordinary one, or
// a panel (overlayOnSpace).
func (a *app) newOverlayWin(frame mygo.Rectangle, panel bool) *mygo.Window {
	content := sessionOverlayContent(
		func() *sessionOverlayViewState {
			a.refreshSessionOverlay(time.Now())
			return a.ov.projection.drawn()
		},
		func() sessionOverlayLayout { return a.currentSessionOverlayLayout() },
		a,
		sessionOverlayLocal{Overlay: &a.ov.ui, Card: &a.answer.ui},
		func() sessionOverlayAnimation {
			return sessionOverlayAnimation{Motion: a.overlayMotion(), Phase: a.overlayPhase(), Wave: a.overlayWave()}
		},
		a.postSessionOverlayMeasurements,
		func() { a.ov.reveal = false; a.post(a.revealOverlay) },
	)
	opts := sessionOverlayWindowOptions(frame, hudContent(content))
	opts.Panel = panel
	win := mygo.NewWindow(opts)
	if !panel {
		win.SetVisibleOnAllWorkspaces(true)
	}
	win.OnMove(func() { a.post(a.overlayDragged) })
	return win
}

// overlayOnSpace makes the overlay window, about to show, one that shows
// on the user's Space (spaceSwap): over another app's full screen, where
// macOS shows no ordinary window of an app with a Dock icon, a panel, as
// the Rewrite card's (boxPanel). It reports whether it changed windows.
// Main thread.
func (a *app) overlayOnSpace(frame mygo.Rectangle) bool {
	show, keep, panel := spaceSwap(a.ov.win, a.ov.other, a.ov.panel, func() *mygo.Window {
		win := a.newOverlayWin(frame, true)
		win.SetIgnoreMouseEvents(a.ov.passThrough)
		return win
	})
	if show == a.ov.win {
		return false
	}
	if keep != nil {
		keep.Hide()
	}
	a.closeOverlayPreviews() // they are the hidden window's
	a.overlayTranscript, a.bubbleTranscripts = transcriptPreview{}, nil
	a.ov.win, a.ov.other, a.ov.panel = show, keep, panel
	a.ov.front, a.ov.otherFront = a.ov.otherFront, a.ov.front
	if panel {
		a.ov.front.front.floats = true // VoxtNew never comes in front with it
	}
	show.SetIgnoreMouseEvents(a.ov.passThrough)
	if a.ov.style != (mygo.VibrancyStyle{}) {
		show.SetVibrancyStyle(a.ov.style)
	}
	return true
}

// spaceSwap picks the window to show on the user's Space: the ordinary
// one, or, off it (another app's full screen), the panel, which newPanel
// creates the first time. cur is shown last, other kept hidden, and
// panel says cur is the panel. It returns them for this show.
func spaceSwap[W interface {
	comparable
	IsOnActiveSpace() bool
}](cur, other W, panel bool, newPanel func() W) (show, keep W, isPanel bool) {
	ordinary := cur
	if panel {
		ordinary = other // a panel is on every Space: ask the ordinary one
	}
	want := !ordinary.IsOnActiveSpace()
	if want == panel {
		return cur, other, panel
	}
	var none W
	if other == none {
		other = newPanel()
	}
	return other, cur, want
}
