package sqlitestore

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sgl-project/sglang-omni/Voxt/internal/store"
)

func TestExpireAudioBatchesLargeBacklog(t *testing.T) {
	s := openTest(t, t.TempDir())
	h := s.History()
	now := time.Now()
	const total = expireAudioBatch + 45

	for i := 0; i < total; i++ {
		name := fmt.Sprintf("rec-%03d.wav", i)
		if err := os.WriteFile(filepath.Join(h.DefaultAudioDir(), name), []byte("wav"), 0o644); err != nil {
			t.Fatal(err)
		}
		err := h.Put(ctx, store.Entry{
			ID:         fmt.Sprintf("e-%03d", i),
			Kind:       store.KindTranscribe,
			Status:     store.StatusFailed,
			CreatedAt:  now.Add(-2 * time.Hour),
			Audio:      name,
			AudioUntil: now.Add(-time.Minute),
		})
		if err != nil {
			t.Fatalf("Put(%d): %v", i, err)
		}
	}

	got, err := h.ExpireAudio(ctx, now)
	if err != nil {
		t.Fatalf("ExpireAudio: %v", err)
	}
	if got != total {
		t.Fatalf("ExpireAudio deleted %d rows, want %d", got, total)
	}

	// Verify files were deleted and a second pass finds 0 expired rows.
	if _, err := os.Stat(filepath.Join(h.DefaultAudioDir(), "rec-000.wav")); !os.IsNotExist(err) {
		t.Fatalf("first recording was not removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(h.DefaultAudioDir(), fmt.Sprintf("rec-%03d.wav", total-1))); !os.IsNotExist(err) {
		t.Fatalf("last recording was not removed: %v", err)
	}
	again, err := h.ExpireAudio(ctx, now)
	if err != nil || again != 0 {
		t.Fatalf("second ExpireAudio = (%d, %v), want (0, nil)", again, err)
	}
}
