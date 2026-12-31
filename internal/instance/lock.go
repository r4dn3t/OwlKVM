package instance

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Lock holds an exclusive advisory file lock ensuring only one instance runs.
type Lock struct {
	path string
	file *os.File
}

// Acquire obtains a non-blocking exclusive lock for the given mode ("server" or "client").
// If another instance already holds the lock, it returns an error containing the holder's PID.
func Acquire(mode string) (*Lock, error) {
	lockPath := filepath.Join(os.TempDir(), fmt.Sprintf("lankvm-%s.lock", mode))
	return AcquireAt(lockPath)
}

// AcquireAt obtains a non-blocking exclusive lock at a specific file path.
func AcquireAt(lockPath string) (*Lock, error) {
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0644)
	if err != nil {
		return nil, fmt.Errorf("open lockfile %s: %w", lockPath, err)
	}

	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			pidBytes, _ := os.ReadFile(lockPath)
			pid := strings.TrimSpace(string(pidBytes))
			_ = f.Close()
			if pid != "" {
				return nil, fmt.Errorf("another instance is already running (pid %s, lock: %s)", pid, lockPath)
			}
			return nil, fmt.Errorf("another instance is already running (lock: %s)", lockPath)
		}
		_ = f.Close()
		return nil, fmt.Errorf("flock %s: %w", lockPath, err)
	}

	_ = f.Truncate(0)
	_, _ = f.Seek(0, 0)
	_, _ = fmt.Fprintf(f, "%d\n", os.Getpid())
	_ = f.Sync()

	return &Lock{path: lockPath, file: f}, nil
}

// Release unlocks and closes the lockfile.
func (l *Lock) Release() {
	if l == nil || l.file == nil {
		return
	}
	_ = syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	_ = l.file.Close()
	l.file = nil
}
