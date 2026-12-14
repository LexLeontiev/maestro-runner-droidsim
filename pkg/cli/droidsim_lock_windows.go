//go:build windows

package cli

import "os"

// lockInstanceFile is a no-op on Windows: droidsim does not run there.
func lockInstanceFile(string) (*os.File, error) { return nil, nil }
