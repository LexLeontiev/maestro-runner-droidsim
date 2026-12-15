//go:build darwin

package appstate

import (
	"errors"

	"golang.org/x/sys/unix"
)

// cloneTree clones src to dst with clonefile(2), which copies a directory
// hierarchy copy-on-write on APFS. ok is false when the filesystem cannot
// clone (not APFS, or across volumes), so the caller copies instead.
func cloneTree(src, dst string) (ok bool, err error) {
	err = unix.Clonefile(src, dst, unix.CLONE_NOFOLLOW)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, unix.ENOTSUP), errors.Is(err, unix.EXDEV):
		return false, nil
	default:
		return false, err
	}
}
