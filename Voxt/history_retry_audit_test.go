package main

import (
	"context"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sgl-project/sglang-omni/Voxt/internal/deliver"
	"github.com/sgl-project/sglang-omni/Voxt/internal/helper/proto"
	"github.com/sgl-project/sglang-omni/Voxt/internal/session"
	"github.com/sgl-project/sglang-omni/Voxt/internal/store"
)

type failingExpireHistoryStore struct {
	store.History
	called chan struct{}
}

func (f *failingExpireHistoryStore) ExpireAudio(_ context.Context, _ time.Time) (int, error) {
	select {
	case f.called <- struct{}{}:
	default:
	}
	return 0, context.DeadlineExceeded
}

type failingExpireStore struct {
	libraryStore
	h store.History
}

func (f *failingExpireStore) History() store.History { return f.h }

func TestExpireRecordingsErrorDoesNotCascadeHistoryChanged(t *testing.T) {
	a, _, _ := newTestApp(t)
	called := make(chan struct{}, 1)
	a.lib = &library{store: &failingExpireStore{
		libraryStore: a.lib.store,
		h:            &failingExpireHistoryStore{History: a.lib.store.History(), called: called},
	}}

	var cascaded atomic.Int32
	a.onHistory = append(a.onHistory, func() { cascaded.Add(1) })
	a.postQueue = func(fn func()) { fn() }

	a.expireRecordings()
	t.Cleanup(func() {
		if a.stopRecordingSweep != nil {
			a.stopRecordingSweep()
		}
	})

	select {
	case <-called:
	case <-time.After(3 * time.Second):
		t.Fatal("expireRecordings did not invoke ExpireAudio")
	}

	// Cancel sweep so goroutine exits cleanly before asserting.
	a.stopRecordingSweep()
	if got := cascaded.Load(); got != 0 {
		t.Fatalf("historyChanged cascaded %d times on ExpireAudio error with 0 deletions, want 0", got)
	}
}

type fakePasteTextIO struct {
	focusCalls  int
	selfFocus   proto.FocusResult
	targetFocus proto.FocusResult
	gotPaste    proto.PasteParams
	pasted      bool
}

func (f *fakePasteTextIO) Focus(_ context.Context) (proto.FocusResult, error) {
	f.focusCalls++
	if f.focusCalls == 1 {
		return f.selfFocus, nil
	}
	return f.targetFocus, nil
}

func (f *fakePasteTextIO) Paste(_ context.Context, p proto.PasteParams) (proto.PasteResult, error) {
	f.gotPaste = p
	f.pasted = true
	return proto.PasteResult{Posted: true, Check: proto.CheckInserted}, nil
}

func TestPasteLastResolvesLastOtherAndKeepsClipboard(t *testing.T) {
	a, _, _ := newTestApp(t)
	target := proto.App{PID: 4242, BundleID: "com.apple.TextEdit", Name: "TextEdit"}
	selfApp := proto.App{PID: os.Getpid(), BundleID: selfBundleID, Name: utterAppName}

	fakeIO := &fakePasteTextIO{
		selfFocus:   proto.FocusResult{PID: selfApp.PID, App: &selfApp},
		targetFocus: proto.FocusResult{PID: target.PID, Editable: true, App: &target},
	}
	a.mgr = session.New(session.Config{Text: fakeIO})
	a.mgr.SetLast("hello from utter")
	a.lastOther = target
	a.front = selfApp
	a.prefs.General.CopyResult = true

	var activatedPID int
	var gotReq deliver.Request
	origDeliver := pasteLastDeliver
	pasteLastDeliver = func(ctx context.Context, _ deliver.TextIO, r deliver.Request) deliver.Result {
		gotReq = r
		if r.Activate == nil {
			t.Error("pasteLast Request.Activate is nil")
		}
		r.Activate = func(pid int) bool {
			activatedPID = pid
			return pid == target.PID
		}
		return deliver.Insert(ctx, fakeIO, r)
	}
	t.Cleanup(func() { pasteLastDeliver = origDeliver })

	a.pasteLast(a.front)

	if gotReq.Target.PID != target.PID {
		t.Fatalf("pasteLast target PID = %d, want %d (lastOther)", gotReq.Target.PID, target.PID)
	}
	if gotReq.Self != os.Getpid() {
		t.Fatalf("pasteLast Self = %d, want %d", gotReq.Self, os.Getpid())
	}
	if !gotReq.KeepClipboard {
		t.Fatal("pasteLast KeepClipboard = false, want true when CopyResult is enabled")
	}
	if activatedPID != target.PID {
		t.Fatalf("activateTarget called with %d, want %d", activatedPID, target.PID)
	}
	if !fakeIO.pasted || fakeIO.gotPaste.TargetPID != target.PID || !fakeIO.gotPaste.KeepClipboard {
		t.Fatalf("unexpected paste call: pasted=%v params=%+v", fakeIO.pasted, fakeIO.gotPaste)
	}
}
