//go:build windows

package droidsim

import (
	"context"
	"errors"
)

// ErrUnsupported is returned by Start on Windows: droidsim (apksim) runs only
// on macOS and Linux hosts.
var ErrUnsupported = errors.New("droidsim is not supported on Windows")

// Process is a droidsim adbd instance started by maestro-runner.
type Process struct {
	Port     int
	Instance string
	Serial   string
	PID      int
	LogPath  string
}

// Start always fails on Windows.
func Start(ctx context.Context, port int, instance string) (*Process, error) {
	return StartNotify(ctx, port, instance, nil)
}

// StartNotify always fails on Windows.
func StartNotify(_ context.Context, _ int, _ string, _ func(*Process)) (*Process, error) {
	return nil, ErrUnsupported
}

// Stop is a no-op on Windows.
func (p *Process) Stop() error { return nil }

// Available is always false on Windows.
func Available() bool { return false }
