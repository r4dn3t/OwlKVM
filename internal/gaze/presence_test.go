package gaze

import (
	"testing"
	"time"

	"lankvm/internal/config"
)

func TestPresenceLockAndWake(t *testing.T) {
	ps := NewPresenceState(config.PresenceConfig{
		Enabled:      true,
		LockAfterSec: 15,
	})
	t0 := time.Now()

	owner := Sample{FaceFound: true, FaceEnrolled: true, OwnerMatched: true}
	stranger := Sample{FaceFound: true, FaceEnrolled: true, OwnerMatched: false}
	nobody := Sample{FaceFound: false, FaceEnrolled: true}

	if ev := ps.Update(owner, t0); ev != PresenceNone {
		t.Fatalf("unexpected event: %v", ev)
	}
	// Absent for 10s -> still unlocked
	if ev := ps.Update(nobody, t0.Add(10*time.Second)); ev != PresenceNone {
		t.Fatalf("should not lock before 15s, got %v", ev)
	}
	// Stranger sits down at 16s -> locks!
	if ev := ps.Update(stranger, t0.Add(16*time.Second)); ev != PresenceLock {
		t.Fatalf("expected PresenceLock, got %v", ev)
	}
	// Still absent -> no duplicate lock
	if ev := ps.Update(nobody, t0.Add(30*time.Second)); ev != PresenceNone {
		t.Fatalf("unexpected duplicate lock: %v", ev)
	}
	// Owner returns -> wakes immediately!
	if ev := ps.Update(owner, t0.Add(35*time.Second)); ev != PresenceWake {
		t.Fatalf("expected PresenceWake on owner return, got %v", ev)
	}
}
