package filelock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestWithLockSerializesConcurrentGoroutines(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "counter.txt")

	const workers = 12
	const iters = 15

	var inCritical atomic.Int32
	var maxOverlap atomic.Int32
	var wg sync.WaitGroup
	errCh := make(chan error, workers*iters)

	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range iters {
				err := WithLock(target, DefaultTimeout, func() error {
					cur := inCritical.Add(1)
					for {
						prev := maxOverlap.Load()
						if cur <= prev || maxOverlap.CompareAndSwap(prev, cur) {
							break
						}
					}
					defer inCritical.Add(-1)

					var count int
					if data, err := os.ReadFile(target); err == nil {
						v, err := strconv.Atoi(strings.TrimSpace(string(data)))
						if err != nil {
							return err
						}
						count = v
					} else if !os.IsNotExist(err) {
						return err
					}
					count++
					return AtomicWriteFile(target, []byte(strconv.Itoa(count)+"\n"), 0o600)
				})
				if err != nil {
					errCh <- err
					return
				}
			}
		}()
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("WithLock returned error: %v", err)
	}
	if got := maxOverlap.Load(); got != 1 {
		t.Fatalf("expected mutual exclusion (max overlap 1), got %d", got)
	}
	data, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read counter: %v", err)
	}
	want := workers * iters
	got, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatalf("parse counter %q: %v", string(data), err)
	}
	if got != want {
		t.Fatalf("counter = %d, want %d (lost updates)", got, want)
	}

	// Ensure no leftover .tmp-* files exist.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			t.Fatalf("leftover temp file found: %s", e.Name())
		}
	}
}

func TestWithLockTimeoutInProcess(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "store.json")

	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)

	go func() {
		done <- WithLock(target, DefaultTimeout, func() error {
			close(entered)
			<-release
			return nil
		})
	}()

	<-entered
	start := time.Now()
	err := WithLock(target, 60*time.Millisecond, func() error {
		return nil
	})
	elapsed := time.Since(start)
	close(release)

	if holderErr := <-done; holderErr != nil {
		t.Fatalf("holder failed: %v", holderErr)
	}
	if err == nil {
		t.Fatalf("expected timeout error while lock is held")
	}
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("expected ErrTimeout, got %v", err)
	}
	if elapsed < 40*time.Millisecond {
		t.Fatalf("timed out too quickly: %v", elapsed)
	}
}

func TestAcquireTimeoutOnSeparateFD(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "shared.json.lock")

	unlock, err := Acquire(lockPath, DefaultTimeout)
	if err != nil {
		t.Fatalf("initial Acquire failed: %v", err)
	}
	defer unlock()

	// Acquiring a second descriptor directly exercises OS advisory locking (flock / LockFileEx).
	start := time.Now()
	unlock2, err := Acquire(lockPath, 60*time.Millisecond)
	elapsed := time.Since(start)
	if err == nil {
		unlock2()
		t.Fatalf("expected second Acquire on same lock file to time out")
	}
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("expected ErrTimeout, got %v", err)
	}
	if elapsed < 40*time.Millisecond {
		t.Fatalf("timed out too quickly: %v", elapsed)
	}

	// Releasing first lock allows subsequent acquisition; repeated unlock is safe.
	unlock()
	unlock()

	unlock3, err := Acquire(lockPath, time.Second)
	if err != nil {
		t.Fatalf("re-acquire after release failed: %v", err)
	}
	unlock3()
}

func TestAcquireRefusesSymlinkLock(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(dir, "victim.txt")
	if err := os.WriteFile(victim, []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "store.json")
	lockPath := target + ".lock"
	if err := os.Symlink(victim, lockPath); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink creation requires privileges on Windows: %v", err)
		}
		t.Fatalf("create symlink: %v", err)
	}

	if unlock, err := Acquire(lockPath, 50*time.Millisecond); err == nil {
		unlock()
		t.Fatalf("expected Acquire to refuse symlink at %s", lockPath)
	}
	if err := WithLock(target, 50*time.Millisecond, func() error { return nil }); err == nil {
		t.Fatalf("expected WithLock to refuse symlink lock file")
	}

	got, err := os.ReadFile(victim)
	if err != nil || string(got) != "precious" {
		t.Fatalf("victim file was modified: %q err=%v", string(got), err)
	}
}

func TestAtomicWriteFileReplacesSymlinkWithoutClobberingTargetAndIgnoresPredictableTmp(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(dir, "victim.txt")
	if err := os.WriteFile(victim, []byte("do-not-touch"), 0o600); err != nil {
		t.Fatal(err)
	}

	dest := filepath.Join(dir, "config.json")
	predictableTmp := dest + ".tmp"
	if err := os.Symlink(victim, predictableTmp); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink creation requires privileges on Windows: %v", err)
		}
		t.Fatalf("create predictable .tmp symlink: %v", err)
	}
	if err := os.Symlink(victim, dest); err != nil {
		t.Fatalf("create dest symlink: %v", err)
	}

	payload := []byte(`{"ok":true}` + "\n")
	if err := AtomicWriteFile(dest, payload, 0o600); err != nil {
		t.Fatalf("AtomicWriteFile failed: %v", err)
	}

	// Victim must remain untouched.
	gotVictim, err := os.ReadFile(victim)
	if err != nil || string(gotVictim) != "do-not-touch" {
		t.Fatalf("victim file was clobbered: %q err=%v", string(gotVictim), err)
	}

	// Dest must now be a regular file with the new content and 0600 permissions (on Unix).
	info, err := os.Lstat(dest)
	if err != nil {
		t.Fatalf("lstat dest: %v", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("expected dest to be replaced with regular file, still symlink")
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("dest perm = %o, want 0600", info.Mode().Perm())
	}
	gotDest, err := os.ReadFile(dest)
	if err != nil || string(gotDest) != string(payload) {
		t.Fatalf("dest content = %q, want %q (err=%v)", string(gotDest), string(payload), err)
	}
}

func TestAtomicWriteFileCleansUpTempOnRenameFailure(t *testing.T) {
	dir := t.TempDir()
	// Make dest an existing non-empty directory so os.Rename fails.
	destDir := filepath.Join(dir, "dest-is-dir")
	if err := os.MkdirAll(filepath.Join(destDir, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}

	err := AtomicWriteFile(destDir, []byte("hello"), 0o600)
	if err == nil {
		t.Fatalf("expected AtomicWriteFile to fail when dest is a non-empty directory")
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			t.Fatalf("temp file %s was not cleaned up on error", e.Name())
		}
	}
}

func TestAtomicWriteFileConcurrentReadersSeeCompletePayloads(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "data.json")
	if err := AtomicWriteFile(dest, []byte(`{"n":0}`), 0o600); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 64)
	stop := make(chan struct{})

	// Concurrent writers.
	for w := range 4 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 25 {
				body := fmt.Sprintf(`{"writer":%d,"iter":%d,"pad":"%s"}`, id, i, strings.Repeat("x", 1024))
				if err := WithLock(dest, DefaultTimeout, func() error {
					return AtomicWriteFile(dest, []byte(body), 0o600)
				}); err != nil {
					errCh <- err
					return
				}
			}
		}(w)
	}

	// Concurrent reader verifying no torn/partial writes.
	var readerWg sync.WaitGroup
	readerWg.Add(1)
	go func() {
		defer readerWg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				data, err := os.ReadFile(dest)
				if err != nil {
					if os.IsNotExist(err) {
						continue
					}
					errCh <- err
					return
				}
				s := string(data)
				if !strings.HasPrefix(s, "{") || !strings.HasSuffix(s, "}") {
					errCh <- fmt.Errorf("observed torn read: %q", s)
					return
				}
			}
		}
	}()

	wg.Wait()
	close(stop)
	readerWg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("concurrent atomic write/read error: %v", err)
	}
}
