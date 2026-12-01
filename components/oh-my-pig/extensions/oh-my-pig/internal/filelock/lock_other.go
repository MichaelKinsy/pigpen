//go:build !unix && !windows

package filelock

import "time"

// Acquire is a no-op fallback on platforms without flock or LockFileEx.
func Acquire(_ string, _ time.Duration) (func(), error) {
	return func() {}, nil
}
