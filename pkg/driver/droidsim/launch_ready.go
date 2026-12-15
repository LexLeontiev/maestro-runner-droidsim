package droidsim

import (
	"context"
	"time"
)

// Bounds for the wait after a launch. The app's window is drawn by then; the
// wait ends once nothing has changed for launchQuiet, and gives up after
// launchSettleMax (the pause launchApp takes on other Android targets), which
// an app that animates on its first screen always reaches.
const (
	launchQuiet     = 150 * time.Millisecond
	launchSettleMax = time.Second
	launchPoll      = 20 * time.Millisecond
)

// WaitsForLaunchReady tells the uiautomator2 driver that LaunchApp returns
// only once the app is ready, so it adds no pause of its own.
func (c *Client) WaitsForLaunchReady() {}

// awaitFirstFrame waits until the launched app's first screen is settled. It
// reports nothing: the launch itself has already succeeded.
func (c *Client) awaitFirstFrame() {
	cx, cancel := context.WithTimeout(context.Background(), launchSettleMax)
	defer cancel()
	awaitUnchanged(cx, launchQuiet, launchPoll, func() (string, error) { return c.frameState(cx) })
}

// frameState is everything that changes while the app is still drawing: the
// renderer's swap and latch counters, the delivered vsyncs and the view tree
// (which carries each window's finished draws).
func (c *Client) frameState(cx context.Context) (string, error) {
	var state []byte
	for _, cmd := range []string{"gpu", "vsync", "dump-views"} {
		out, err := c.sock.Cmd(cx, cmd)
		if err != nil {
			return "", err
		}
		state = append(append(state, out...), 0)
	}
	return string(state), nil
}

// awaitUnchanged polls read until it has returned the same value for quiet, or
// cx ends. A failed read starts the quiet period over. It reports whether the
// value settled.
func awaitUnchanged(cx context.Context, quiet, poll time.Duration, read func() (string, error)) bool {
	var last string
	var since time.Time // zero: no value to compare with
	for {
		state, err := read()
		switch {
		case err != nil:
			since = time.Time{}
		case since.IsZero() || state != last:
			last, since = state, time.Now()
		case time.Since(since) >= quiet:
			return true
		}
		select {
		case <-cx.Done():
			return false
		case <-time.After(poll):
		}
	}
}
