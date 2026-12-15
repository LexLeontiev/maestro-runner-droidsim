package droidsim

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

func TestAwaitUnchanged(t *testing.T) {
	const quiet, poll = 30 * time.Millisecond, time.Millisecond
	for _, tc := range []struct {
		name string
		// state returns the n-th read.
		state    func(n int) (string, error)
		settled  bool
		minReads int
	}{
		{"still from the start", func(int) (string, error) { return "a", nil }, true, 2},
		{"changes, then stops", func(n int) (string, error) {
			if n < 5 {
				return string(rune('a' + n)), nil
			}
			return "z", nil
		}, true, 7},
		{"a failed read restarts the quiet period", func(n int) (string, error) {
			if n == 1 {
				return "", errors.New("busy")
			}
			return "a", nil
		}, true, 4},
		{"never stops changing", func(n int) (string, error) { return time.Now().String(), nil }, false, 2},
		{"never answers", func(int) (string, error) { return "", errors.New("gone") }, false, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			n := 0
			start := time.Now()
			got := awaitUnchanged(cx, quiet, poll, func() (string, error) {
				n++
				return tc.state(n - 1)
			})
			if got != tc.settled {
				t.Errorf("settled = %v, want %v", got, tc.settled)
			}
			if n < tc.minReads {
				t.Errorf("reads = %d, want at least %d", n, tc.minReads)
			}
			if tc.settled && time.Since(start) < quiet {
				t.Errorf("returned after %s, before the %s quiet period", time.Since(start), quiet)
			}
		})
	}
}

func TestLaunchAppWaitsForSettledFrame(t *testing.T) {
	c, f, raw := newTestClient(t)
	const app = "dev.maestrorunner.sample"
	c.launchers[app] = app + "/.MainActivity"
	start := time.Now()
	if err := c.LaunchApp(app, nil); err != nil {
		t.Fatal(err)
	}
	if got := time.Since(start); got < launchQuiet || got >= launchSettleMax {
		t.Errorf("launch took %s, want between %s and %s", got, launchQuiet, launchSettleMax)
	}
	sent := f.sent()
	for _, cmd := range []string{"gpu", "vsync", "dump-views"} {
		if !slices.Contains(sent, cmd) {
			t.Errorf("settle never read %q: %v", cmd, sent)
		}
	}
	if want := "am start -W -n " + app + "/.MainActivity"; !slices.Contains(raw.cmds, want) {
		t.Errorf("raw shell got %v, want %q", raw.cmds, want)
	}
}

func TestShellAnswersPermissionChanges(t *testing.T) {
	for _, tc := range []struct {
		cmd     string
		toRaw   bool
		refused bool
	}{
		{cmd: "pm grant com.app android.permission.CAMERA"},
		{cmd: "pm revoke com.app android.permission.CAMERA"},
		{cmd: "pm path com.app", toRaw: true},
		{cmd: "pm grant com.app", toRaw: true}, // incomplete: pm reports it
		{cmd: "pm grant com.app x; reboot", refused: true},
	} {
		c, _, raw := newTestClient(t)
		_, err := NewShell(raw, c).Shell(tc.cmd)
		if IsUnsupported(err) != tc.refused || (err != nil && !tc.refused) {
			t.Errorf("%s: err = %v", tc.cmd, err)
		}
		if got := slices.Contains(raw.cmds, tc.cmd); got != tc.toRaw {
			t.Errorf("%s: reached adb = %v, want %v", tc.cmd, got, tc.toRaw)
		}
	}
}
