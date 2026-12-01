package filelock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	// DefaultTimeout is the standard maximum wait time for acquiring a store lock.
	DefaultTimeout = 10 * time.Second

	pollInterval = 10 * time.Millisecond
)

// ErrTimeout is returned when a lock cannot be acquired within the requested timeout.
var ErrTimeout = errors.New("filelock: timed out waiting for lock")

var (
	pathLocksMu sync.Mutex
	pathLocks   = map[string]chan struct{}{}
)

func semForPath(targetPath string) chan struct{} {
	key := canonicalPath(targetPath)
	pathLocksMu.Lock()
	defer pathLocksMu.Unlock()
	sem, ok := pathLocks[key]
	if !ok {
		sem = make(chan struct{}, 1)
		pathLocks[key] = sem
	}
	return sem
}

// canonicalPath normalizes targetPath for the in-process lock table, resolving
// symlinks in existing ancestor directories (e.g. /var -> /private/var on macOS)
// without following a symlink at the final path component.
func canonicalPath(targetPath string) string {
	abs, err := filepath.Abs(targetPath)
	if err != nil {
		abs = filepath.Clean(targetPath)
	}
	dir := filepath.Dir(abs)
	base := filepath.Base(abs)
	if resolvedDir, err := resolveExistingDir(dir); err == nil {
		return filepath.Join(resolvedDir, base)
	}
	return abs
}

func resolveExistingDir(dir string) (string, error) {
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		return resolved, nil
	}
	var tail []string
	cur := dir
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return dir, os.ErrNotExist
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return resolved, nil
		}
	}
}

// WithLock serializes fn across both goroutines in the current process (via a
// per-canonical-path semaphore) and concurrent processes (via an OS advisory file
// lock on `<targetPath>.lock`), bounded by timeout.
func WithLock(targetPath string, timeout time.Duration, fn func() error) error {
	if targetPath == "" {
		return errors.New("filelock: target path is empty")
	}
	if fn == nil {
		return nil
	}
	lockPath := targetPath + ".lock"
	deadline := time.Now().Add(timeout)

	sem := semForPath(targetPath)
	if err := acquireSem(sem, lockPath, timeout, deadline); err != nil {
		return err
	}
	defer func() { <-sem }()

	remaining := time.Until(deadline)
	if remaining < 0 {
		remaining = 0
	}
	unlock, err := Acquire(lockPath, remaining)
	if err != nil {
		return err
	}
	defer unlock()

	return fn()
}

func acquireSem(sem chan struct{}, lockPath string, timeout time.Duration, deadline time.Time) error {
	select {
	case sem <- struct{}{}:
		return nil
	default:
	}
	if timeout <= 0 {
		return fmt.Errorf("%w: %s", ErrTimeout, lockPath)
	}
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return fmt.Errorf("%w: %s", ErrTimeout, lockPath)
	}
	timer := time.NewTimer(remaining)
	defer timer.Stop()
	select {
	case sem <- struct{}{}:
		return nil
	case <-timer.C:
		return fmt.Errorf("%w: %s", ErrTimeout, lockPath)
	}
}

// AtomicWriteFile writes data to destPath atomically via a unique sibling temp
// file created with os.CreateTemp(dir, ".tmp-*"), chmods it to perm, fsyncs and
// closes it, then renames it into place. On any error the temp file is removed.
func AtomicWriteFile(destPath string, data []byte, perm os.FileMode) error {
	if destPath == "" {
		return errors.New("filelock: destination path is empty")
	}
	dir := filepath.Dir(destPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create directory %s: %w", dir, err)
	}

	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file %s: %w", tmpName, err)
	}
	if perm != 0 {
		if err := tmp.Chmod(perm); err != nil {
			_ = tmp.Close()
			return fmt.Errorf("chmod temp file %s: %w", tmpName, err)
		}
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp file %s: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file %s: %w", tmpName, err)
	}
	if err := os.Rename(tmpName, destPath); err != nil {
		return fmt.Errorf("rename temp file to %s: %w", destPath, err)
	}
	committed = true
	return nil
}
