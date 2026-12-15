package droidsim

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/droidsim"
	"github.com/devicelab-dev/maestro-runner/pkg/logger"
)

const sampleApp = "dev.maestrorunner.sample"

// launchSim is a control socket with one drawn window of sampleApp, whose
// `gpu` reply is the caller's. ok=false closes the connection without a reply.
func launchSim(t *testing.T, gpu func(n int32) (string, bool)) *Client {
	t.Helper()
	dump, err := os.ReadFile(filepath.Join("..", "..", "droidsim", "testdata", "dump_home.json"))
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "dsl") // short: unix socket paths are limited
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "control.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var reads atomic.Int32
	serve := func(conn net.Conn) {
		defer func() { _ = conn.Close() }()
		line, err := bufio.NewReader(conn).ReadString('\n')
		if err != nil {
			return
		}
		payload, ok := "", true
		switch strings.TrimSpace(line) {
		case "dump-views":
			payload = string(dump)
		case "gpu":
			payload, ok = gpu(reads.Add(1))
		}
		if ok {
			_, _ = io.WriteString(conn, fmt.Sprintf("OK %d\n%s", len(payload), payload))
		}
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serve(conn)
		}
	}()
	c := NewClient(droidsim.NewClientAt(path), &rawShell{out: map[string]string{}})
	c.launchers[sampleApp] = sampleApp + "/.MainActivity"
	return c
}

// captureLog sends the logger to a file and returns a reader for it.
func captureLog(t *testing.T) func() string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "log")
	if err := logger.Init(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(logger.Close)
	return func() string {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
}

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
			got, _ := awaitUnchanged(cx, quiet, poll, func() (string, error) {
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
	t.Setenv(LaunchQuietEnv, "")
	c, f, raw := newTestClient(t)
	c.launchers[sampleApp] = sampleApp + "/.MainActivity"
	start := time.Now()
	if err := c.LaunchApp(sampleApp, nil); err != nil {
		t.Fatal(err)
	}
	if got := time.Since(start); got < defaultLaunchQuiet || got >= launchSettleMax {
		t.Errorf("launch took %s, want between %s and %s", got, defaultLaunchQuiet, launchSettleMax)
	}
	sent := f.sent()
	for _, cmd := range []string{"gpu", "vsync", "dump-views"} {
		if !slices.Contains(sent, cmd) {
			t.Errorf("settle never read %q: %v", cmd, sent)
		}
	}
	if want := "am start -W -n " + sampleApp + "/.MainActivity"; !slices.Contains(raw.cmds, want) {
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

// A launch whose frames keep coming for a while returns once they stop.
func TestLaunchAppOutlastsChangingFrames(t *testing.T) {
	t.Setenv(LaunchQuietEnv, "")
	const changing = 5
	var last atomic.Int32
	c := launchSim(t, func(n int32) (string, bool) {
		last.Store(n)
		return fmt.Sprintf("swaps=%d", min(n, changing)), true
	})
	logged := captureLog(t)
	start := time.Now()
	if err := c.LaunchApp(sampleApp, nil); err != nil {
		t.Fatal(err)
	}
	// The quiet window starts at the last change, `changing-1` polls in.
	if got, want := time.Since(start), (changing-1)*launchPoll+defaultLaunchQuiet; got < want {
		t.Errorf("launch took %s, want at least %s", got, want)
	}
	if n := last.Load(); n <= changing {
		t.Errorf("read gpu %d times, want more than %d", n, changing)
	}
	if out := logged(); strings.Contains(out, "did not settle") {
		t.Errorf("settled launch logged: %s", out)
	}
}

// A socket that stops answering costs the launch the whole limit, not an error.
func TestLaunchAppSocketErrorRunsIntoLimit(t *testing.T) {
	t.Setenv(LaunchQuietEnv, "")
	c := launchSim(t, func(int32) (string, bool) { return "", false })
	logged := captureLog(t)
	start := time.Now()
	if err := c.LaunchApp(sampleApp, nil); err != nil {
		t.Fatal(err)
	}
	if got := time.Since(start); got < launchSettleMax {
		t.Errorf("launch took %s, want at least %s", got, launchSettleMax)
	}
	out := logged()
	if !strings.Contains(out, "[DEBUG] droidsim: first screen did not settle") || !strings.Contains(out, "gpu") {
		t.Errorf("log = %q, want the unsettled launch with its last error", out)
	}
}

func TestLaunchQuietWindow(t *testing.T) {
	for _, tc := range []struct {
		env          string
		quiet, limit time.Duration
	}{
		{"", 250 * time.Millisecond, time.Second},
		{"100", 100 * time.Millisecond, time.Second},
		{" 2000 ", 2 * time.Second, 4 * time.Second},
		{"0", 0, time.Second},
		{"-5", 250 * time.Millisecond, time.Second},
		{"1s", 250 * time.Millisecond, time.Second},
	} {
		t.Setenv(LaunchQuietEnv, tc.env)
		if quiet, limit := launchQuietWindow(); quiet != tc.quiet || limit != tc.limit {
			t.Errorf("%q: quiet %s limit %s, want %s and %s", tc.env, quiet, limit, tc.quiet, tc.limit)
		}
	}
}

func TestShellWarnsOnceAboutRevoke(t *testing.T) {
	c, _, raw := newTestClient(t)
	sh := NewShell(raw, c)
	logged := captureLog(t)
	run := func(cmd string) {
		t.Helper()
		if _, err := sh.Shell(cmd); err != nil {
			t.Fatalf("%s: %v", cmd, err)
		}
	}
	run("pm grant com.app android.permission.CAMERA")
	run("pm grant io.appium.settings android.permission.ACCESS_FINE_LOCATION")
	if out := logged(); out != "" {
		t.Errorf("grants logged: %s", out)
	}
	run("pm revoke com.app android.permission.CAMERA")
	run("pm revoke com.app android.permission.RECORD_AUDIO")
	if got := strings.Count(logged(), "[WARN] droidsim grants all permissions; deny/unset ignored"); got != 1 {
		t.Errorf("warned %d times, want 1: %s", got, logged())
	}
	if len(raw.cmds) != 0 {
		t.Errorf("reached adb: %v", raw.cmds)
	}
}
