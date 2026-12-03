//go:build unix

package filelock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// Acquire opens lockPath without following a symlink at the final component
// (O_NOFOLLOW, mode 0600) and acquires an exclusive flock(LOCK_EX) bounded by
// timeout. Releasing unlocks and closes the descriptor without removing the
// permanent lock file.
func Acquire(lockPath string, timeout time.Duration) (func(), error) {
	if lockPath == "" {
		return nil, errors.New("filelock: lock path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return nil, fmt.Errorf("create lock directory for %s: %w", lockPath, err)
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock file %s: %w", lockPath, err)
	}
	// Ensure mode is 0600 on freshly created files (best-effort if pre-existing).
	_ = f.Chmod(0o600)

	fd := int(f.Fd())
	deadline := time.Now().Add(timeout)
	for {
		err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			var once sync.Once
			return func() {
				once.Do(func() {
					_ = syscall.Flock(fd, syscall.LOCK_UN)
					_ = f.Close()
				})
			}, nil
		}
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			_ = f.Close()
			return nil, fmt.Errorf("lock file %s: %w", lockPath, err)
		}
		remaining := time.Until(deadline)
		if timeout <= 0 || remaining <= 0 {
			_ = f.Close()
			return nil, fmt.Errorf("%w: %s", ErrTimeout, lockPath)
		}
		sleep := pollInterval
		if remaining < sleep {
			sleep = remaining
		}
		time.Sleep(sleep)
	}
}
