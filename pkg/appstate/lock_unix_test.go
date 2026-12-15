//go:build !windows

package appstate

import (
	"strings"
	"testing"
	"time"
)

func TestLockDirGivesUp(t *testing.T) {
	oldTimeout, oldPoll := lockTimeout, lockPoll
	t.Cleanup(func() { lockTimeout, lockPoll = oldTimeout, oldPoll })
	lockTimeout, lockPoll = 30*time.Millisecond, time.Millisecond

	dir := t.TempDir()
	unlock, err := lockDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lockDir(dir); err == nil || !strings.Contains(err.Error(), "still locked after") {
		t.Fatalf("second lock: err = %v", err)
	}
	unlock()
	unlock, err = lockDir(dir)
	if err != nil {
		t.Fatalf("lock after unlock: %v", err)
	}
	unlock()
}
