//go:build !darwin

package appstate

// cloneTree has no copy-on-write clone here (Linux reflinks depend on the
// filesystem): the caller copies.
func cloneTree(src, dst string) (ok bool, err error) { return false, nil }
