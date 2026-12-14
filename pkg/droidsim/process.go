package droidsim

import "context"

// Process is a droidsim adbd instance started by maestro-runner. Owned by S2.
type Process struct {
	Port     int
	Instance string
	Serial   string
}

// Start launches droidsim in adbd mode on port and waits until adb sees it.
func Start(ctx context.Context, port int, instance string) (*Process, error) {
	return nil, ErrNotImplemented
}

// Stop kills the process tree and disconnects adb.
func (p *Process) Stop() error { return ErrNotImplemented }

// Available reports whether the android CLI with the apksim pack is installed.
func Available() bool { return false }
