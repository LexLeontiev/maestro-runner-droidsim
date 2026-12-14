package droidsim

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// fakeProc records what Start/Stop did instead of running anything.
type fakeProc struct {
	mu        sync.Mutex
	spawned   []string
	env       []string
	adbCalls  []string
	kills     []syscall.Signal
	readyAt   int // getprop answers 1 from this call on (0 = never)
	getprops  int
	exitNow   bool // the spawned process exits at once
	exited    chan struct{}
	exitOnce  sync.Once
	ignoreTER bool // SIGTERM does not stop it
}

func (f *fakeProc) install(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	f.exited = make(chan struct{})
	old := deps
	deps = procDeps{
		spawn: func(name string, args, env []string, log io.Writer) (int, func() error, error) {
			f.mu.Lock()
			f.spawned = append([]string{name}, args...)
			f.env = env
			f.mu.Unlock()
			if f.exitNow {
				_, _ = io.WriteString(log, "boom: no apksim pack\n")
				f.exitOnce.Do(func() { close(f.exited) })
			}
			return 4242, func() error {
				<-f.exited
				if f.exitNow {
					return errors.New("exit status 1")
				}
				return nil
			}, nil
		},
		adb: func(ctx context.Context, args ...string) (string, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.adbCalls = append(f.adbCalls, strings.Join(args, " "))
			if len(args) >= 4 && args[2] == "shell" && args[3] == "getprop" {
				f.getprops++
				if f.readyAt > 0 && f.getprops >= f.readyAt {
					return "1\n", nil
				}
				return "", errors.New("device offline")
			}
			return "", nil
		},
		killTree: func(pid int, sig syscall.Signal) {
			f.mu.Lock()
			f.kills = append(f.kills, sig)
			f.mu.Unlock()
			if sig == syscall.SIGKILL || !f.ignoreTER {
				f.exitOnce.Do(func() { close(f.exited) })
			}
		},
		home:      func() (string, error) { return home, nil },
		poll:      time.Millisecond,
		stopGrace: 20 * time.Millisecond,
	}
	t.Cleanup(func() { deps = old })
	return home
}

func TestStartWaitsForGetpropAndStopKillsTree(t *testing.T) {
	f := &fakeProc{readyAt: 3}
	home := f.install(t)

	p, err := Start(context.Background(), 5588, "")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if p.Instance != "droidsim-5588" || p.Serial != "127.0.0.1:5588" || p.Port != 5588 {
		t.Errorf("process = %+v", p)
	}
	if p.Instance != InstanceForSerial(p.Serial) {
		t.Errorf("instance %q does not match InstanceForSerial %q", p.Instance, InstanceForSerial(p.Serial))
	}
	want := "android --no-metrics apksim -- adbd --port 5588 --headless --instance droidsim-5588"
	if got := strings.Join(f.spawned, " "); got != want {
		t.Errorf("spawned %q, want %q", got, want)
	}
	for _, e := range []string{"ANDROID_CLI_APKSIM=1", "ADB_MDNS=0", "ADB_MDNS_OPENSCREEN=0"} {
		if !strings.Contains(strings.Join(f.env, " "), e) {
			t.Errorf("env %v lacks %s", f.env, e)
		}
	}
	if f.getprops != 3 {
		t.Errorf("getprop polled %d times, want 3", f.getprops)
	}
	if !strings.Contains(strings.Join(f.adbCalls, "|"), "connect 127.0.0.1:5588") {
		t.Errorf("no adb connect in %v", f.adbCalls)
	}
	wv := filepath.Join(home, ".apksim", "run", "droidsim-5588", "data", "local", "tmp", "webview-command-line")
	if b, err := os.ReadFile(wv); err != nil || !strings.Contains(string(b), "--enable-gpu-rasterization") {
		t.Errorf("webview-command-line = %q, %v", b, err)
	}
	pidFile := filepath.Join(home, ".cache", "droidsim", "5588.pid")
	if _, err := os.Stat(pidFile); err != nil {
		t.Errorf("pidfile not written: %v", err)
	}

	if err := p.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if len(f.kills) != 1 || f.kills[0] != syscall.SIGTERM {
		t.Errorf("kills = %v, want [SIGTERM]", f.kills)
	}
	if !strings.Contains(strings.Join(f.adbCalls, "|"), "disconnect 127.0.0.1:5588") {
		t.Errorf("no adb disconnect in %v", f.adbCalls)
	}
	if _, err := os.Stat(pidFile); !os.IsNotExist(err) {
		t.Errorf("pidfile left behind: %v", err)
	}
	// Idempotent.
	if err := p.Stop(); err != nil {
		t.Errorf("second Stop: %v", err)
	}
	if len(f.kills) != 1 {
		t.Errorf("second Stop signalled again: %v", f.kills)
	}
}

func TestStartKeepsExistingWebviewCommandLine(t *testing.T) {
	f := &fakeProc{readyAt: 1}
	home := f.install(t)
	wv := filepath.Join(home, ".apksim", "run", "mine", "data", "local", "tmp", "webview-command-line")
	if err := os.MkdirAll(filepath.Dir(wv), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wv, []byte("custom\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := Start(context.Background(), 5590, "mine")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Stop()
	if b, _ := os.ReadFile(wv); string(b) != "custom\n" {
		t.Errorf("webview-command-line overwritten: %q", b)
	}
	if p.Instance != "mine" {
		t.Errorf("instance = %q", p.Instance)
	}
}

func TestStartProcessExitsEarly(t *testing.T) {
	f := &fakeProc{exitNow: true}
	f.install(t)
	_, err := Start(context.Background(), 5592, "")
	if err == nil || !strings.Contains(err.Error(), "exited before it was ready") || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
}

func TestStartTimeoutStopsProcess(t *testing.T) {
	f := &fakeProc{} // never ready
	f.install(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err := Start(ctx, 5594, "")
	if err == nil || !strings.Contains(err.Error(), "not ready") {
		t.Fatalf("err = %v", err)
	}
	if len(f.kills) == 0 {
		t.Error("timed-out process was not killed")
	}
}

func TestStopEscalatesToSIGKILL(t *testing.T) {
	f := &fakeProc{readyAt: 1, ignoreTER: true}
	f.install(t)
	p, err := Start(context.Background(), 5596, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
	if len(f.kills) != 2 || f.kills[1] != syscall.SIGKILL {
		t.Errorf("kills = %v, want [SIGTERM SIGKILL]", f.kills)
	}
}

func TestStartRejectsBadPort(t *testing.T) {
	if _, err := Start(context.Background(), 0, ""); err == nil {
		t.Error("port 0 accepted")
	}
}

func TestPickFreePorts(t *testing.T) {
	busy := map[int]bool{5584: true, 5588: true}
	inUse := func(p int) bool { return busy[p] }
	got, err := PickFreePorts(3, inUse)
	if err != nil {
		t.Fatal(err)
	}
	want := []int{5586, 5590, 5592}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	for _, p := range got {
		if p%2 != 0 || p < PortRangeStart || p > PortRangeEnd {
			t.Errorf("port %d outside the even range", p)
		}
	}

	all, err := PickFreePorts(8, nil)
	if err != nil || len(all) != 8 || all[7] != 5598 {
		t.Errorf("PickFreePorts(8) = %v, %v", all, err)
	}
	if _, err := PickFreePorts(7, inUse); !errors.Is(err, ErrNoFreePort) {
		t.Errorf("want ErrNoFreePort, got %v", err)
	}
}

func TestPortRangeFromEnv(t *testing.T) {
	for v, want := range map[string][2]int{"": {5584, 5598}, "5588": {5588, 5598}, "5588-5592": {5588, 5592}} {
		t.Setenv("MAESTRO_DROIDSIM_PORTS", v)
		lo, hi, err := PortRangeFromEnv()
		if err != nil || lo != want[0] || hi != want[1] {
			t.Errorf("%q: %d-%d, %v; want %v", v, lo, hi, err, want)
		}
	}
	for _, v := range []string{"x", "5590-5588", "5588-y"} {
		t.Setenv("MAESTRO_DROIDSIM_PORTS", v)
		if _, _, err := PortRangeFromEnv(); err == nil {
			t.Errorf("%q accepted", v)
		}
	}
	got, err := PickFreePortsIn(5589, 5592, 2, nil)
	if err != nil || len(got) != 2 || got[0] != 5590 || got[1] != 5592 {
		t.Errorf("PickFreePortsIn odd start = %v, %v", got, err)
	}
}
