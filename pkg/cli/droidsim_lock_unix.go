//go:build !windows

package cli

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// lockInstanceFile takes an exclusive, non-blocking flock on path and holds it
// on the returned file. The kernel drops the lock when the file is closed or
// the process dies, so a crashed runner never leaves the instance claimed.
// errInstanceLocked means another process holds it.
func lockInstanceFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, fmt.Errorf("droidsim: instance lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errInstanceLocked
		}
		return nil, fmt.Errorf("droidsim: instance lock: %w", err)
	}
	return f, nil
}
