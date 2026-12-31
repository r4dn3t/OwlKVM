package instance

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestSingleInstanceLock(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "test.lock")

	l1, err := AcquireAt(lockPath)
	if err != nil {
		t.Fatalf("first AcquireAt failed: %v", err)
	}
	defer l1.Release()

	// Second acquire in same process/host must fail and report already running
	l2, err := AcquireAt(lockPath)
	if err == nil {
		l2.Release()
		t.Fatal("expected second AcquireAt to fail while lock is held")
	}
	if !strings.Contains(err.Error(), "already running") {
		t.Fatalf("unexpected error: %v", err)
	}

	// After release, acquiring again must succeed
	l1.Release()
	l3, err := AcquireAt(lockPath)
	if err != nil {
		t.Fatalf("AcquireAt after Release failed: %v", err)
	}
	l3.Release()
}
