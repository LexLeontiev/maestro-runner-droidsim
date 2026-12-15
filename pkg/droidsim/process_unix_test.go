//go:build !windows

package droidsim

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// Fake process tree: the android CLI (root, own process group) runs apksim
// adbd (same group), which runs the engine in a process group of its own.
const (
	pidRoot   = 4242
	pidAdbd   = 4243
	pidEngine = 4244
)

// fakeProc records what Start/Stop did instead of running anything.
type fakeProc struct {
	mu         sync.Mutex
	spawns     int
	spawned    []string
	env        []string
	adbCalls   []string
	signals    []string // "pid:SIGNAL"
	readyAt    int      // getprop answers 1 from this call on (0 = never)
	getprops   int
	exitAt     int // the root exits at this getprop call (0 = never), leaving its children
	live       map[int]bool
	ignoreTERM map[int]bool
	owners     []int          // pids listening on the port (nil = adbd)
	busy       bool           // something else listens on the port
	starts     map[int]string // start time per pid ("" = first incarnation)
	exited     chan struct{}
	exitOnce   sync.Once
}

var fakeChildren = map[int][]int{pidRoot: {pidAdbd}, pidAdbd: {pidEngine}}

func (f *fakeProc) dieLocked(pid int) {
	delete(f.live, pid)
	if pid == pidRoot {
		f.exitOnce.Do(func() { close(f.exited) })
	}
}

func (f *fakeProc) alive(pid int) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.live[pid]
}

func (f *fakeProc) install(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	f.exited = make(chan struct{})
	f.live = map[int]bool{}
	if f.starts == nil {
		f.starts = map[int]string{}
	}
	if f.ignoreTERM == nil {
		f.ignoreTERM = map[int]bool{}
	}
	old := deps
	deps = procDeps{
		spawn: func(name string, args, env []string, log io.Writer) (int, func() error, error) {
			f.mu.Lock()
			f.spawns++
			f.spawned = append([]string{name}, args...)
			f.env = env
			for _, pid := range []int{pidRoot, pidAdbd, pidEngine} {
				f.live[pid] = true
			}
			f.mu.Unlock()
			_, _ = io.WriteString(log, "boom: no apksim pack\n")
			return pidRoot, func() error {
				<-f.exited
				if f.exitAt > 0 {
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
				if f.exitAt > 0 && f.getprops >= f.exitAt {
					f.dieLocked(pidRoot)
				}
				if f.readyAt > 0 && f.getprops >= f.readyAt {
					return "1\n", nil
				}
				return "", errors.New("device offline")
			}
			return "", nil
		},
		descendants: func(pid int) []int {
			f.mu.Lock()
			defer f.mu.Unlock()
			var out []int
			var walk func(int)
			walk = func(p int) {
				if !f.live[p] {
					return // a dead parent's children are re-parented away
				}
				for _, c := range fakeChildren[p] {
					if f.live[c] {
						out = append(out, c)
						walk(c)
					}
				}
			}
			walk(pid)
			return out
		},
		signal: func(pid int, sig syscall.Signal) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			targets := []int{pid}
			if pid < 0 {
				targets = []int{pidRoot, pidAdbd} // the root's group; the engine has its own
			}
			name := map[syscall.Signal]string{syscall.SIGTERM: "TERM", syscall.SIGKILL: "KILL"}[sig]
			f.signals = append(f.signals, fmt.Sprintf("%d:%s", pid, name))
			for _, p := range targets {
				if !f.live[p] {
					continue
				}
				if sig == syscall.SIGKILL || !f.ignoreTERM[p] {
					f.dieLocked(p)
				}
			}
			return nil
		},
		alive: f.alive,
		startTime: func(pid int) string {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.starts[pid]
		},
		pgid: func(pid int) (int, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if !f.live[pid] {
				return 0, syscall.ESRCH
			}
			if pid == pidEngine {
				return pidEngine, nil
			}
			return pidRoot, nil
		},
		portBusy: func(int) bool {
			return f.busy
		},
		portOwners: func(int) ([]int, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.owners != nil {
				return f.owners, nil
			}
			return []int{pidAdbd}, nil
		},
		home:      func() (string, error) { return home, nil },
		poll:      time.Millisecond,
		track:     time.Millisecond,
		stopGrace: 20 * time.Millisecond,
	}
	t.Cleanup(func() { deps = old })
	return home
}

func (f *fakeProc) noneLive(t *testing.T) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.live) != 0 {
		t.Errorf("processes left running: %v (signals %v)", f.live, f.signals)
	}
}

func (f *fakeProc) sent(s string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, x := range f.signals {
		if x == s {
			return true
		}
	}
	return false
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
	if got := InstanceFor(nil, p.Serial); p.Instance != got {
		t.Errorf("instance %q does not match InstanceFor %q", p.Instance, got)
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
	f.noneLive(t)
	for _, s := range []string{"-4242:TERM", "4243:TERM", "4244:TERM"} {
		if !f.sent(s) {
			t.Errorf("%s not sent: %v", s, f.signals)
		}
	}
	if f.sent("4244:KILL") {
		t.Errorf("SIGKILL sent though SIGTERM worked: %v", f.signals)
	}
	if !strings.Contains(strings.Join(f.adbCalls, "|"), "disconnect 127.0.0.1:5588") {
		t.Errorf("no adb disconnect in %v", f.adbCalls)
	}
	if _, err := os.Stat(pidFile); !os.IsNotExist(err) {
		t.Errorf("pidfile left behind: %v", err)
	}
	// Idempotent.
	n := len(f.signals)
	if err := p.Stop(); err != nil {
		t.Errorf("second Stop: %v", err)
	}
	if len(f.signals) != n {
		t.Errorf("second Stop signalled again: %v", f.signals)
	}
}

// The root dies on SIGTERM but the engine (own process group, re-parented
// once the root is gone) ignores it: it must still get SIGKILL.
func TestStopKillsEngineThatOutlivesRoot(t *testing.T) {
	f := &fakeProc{readyAt: 1, ignoreTERM: map[int]bool{pidEngine: true}}
	f.install(t)
	p, err := Start(context.Background(), 5588, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	f.noneLive(t)
	if !f.sent("4244:KILL") {
		t.Errorf("engine not SIGKILLed: %v", f.signals)
	}
}

func TestStopEscalatesToSIGKILL(t *testing.T) {
	f := &fakeProc{readyAt: 1, ignoreTERM: map[int]bool{pidRoot: true}}
	f.install(t)
	p, err := Start(context.Background(), 5596, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
	f.noneLive(t)
	if !f.sent("4242:KILL") {
		t.Errorf("root not SIGKILLed: %v", f.signals)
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
	defer func() { _ = p.Stop() }()
	if b, _ := os.ReadFile(wv); string(b) != "custom\n" {
		t.Errorf("webview-command-line overwritten: %q", b)
	}
	if p.Instance != "mine" {
		t.Errorf("instance = %q", p.Instance)
	}
}

// The root exits before the device answers; adbd and the engine it left
// behind must not leak.
func TestStartProcessExitsEarlyKillsLeftovers(t *testing.T) {
	f := &fakeProc{exitAt: 1}
	f.install(t)
	_, err := Start(context.Background(), 5592, "")
	if err == nil || !strings.Contains(err.Error(), "exited before it was ready") || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
	f.noneLive(t)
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
	f.noneLive(t)
}

// Stopping the process from onSpawn's side (a signal handler) while Start
// waits ends Start with an error and leaves nothing running.
func TestStopDuringStart(t *testing.T) {
	f := &fakeProc{} // never ready
	f.install(t)
	_, err := StartNotify(context.Background(), 5594, "", func(p *Process) {
		go func() { _ = p.Stop() }()
	})
	if err == nil {
		t.Fatal("Start succeeded after Stop")
	}
	f.noneLive(t)
}

// Many runs racing for one port: exactly one gets it, the others get
// ErrPortBusy without touching its log or pidfile.
func TestPortReservationRace(t *testing.T) {
	f := &fakeProc{readyAt: 1}
	home := f.install(t)
	const n = 8
	var wg sync.WaitGroup
	procs := make(chan *Process, n)
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, err := Start(context.Background(), 5588, "")
			if err != nil {
				errs <- err
				return
			}
			procs <- p
		}()
	}
	wg.Wait()
	close(procs)
	close(errs)
	var won []*Process
	for p := range procs {
		won = append(won, p)
	}
	if len(won) != 1 || f.spawns != 1 {
		t.Fatalf("%d starts succeeded, %d spawned; want 1 and 1", len(won), f.spawns)
	}
	for err := range errs {
		if !errors.Is(err, ErrPortBusy) {
			t.Errorf("loser err = %v, want ErrPortBusy", err)
		}
	}

	// A later run while it is up: busy, and the winner's files are untouched.
	logPath := won[0].LogPath
	if err := os.WriteFile(logPath, []byte("winner log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Start(context.Background(), 5588, ""); !errors.Is(err, ErrPortBusy) {
		t.Errorf("second start err = %v", err)
	}
	if b, _ := os.ReadFile(logPath); string(b) != "winner log\n" {
		t.Errorf("winner's log truncated: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".cache", "droidsim", "5588.pid")); strings.TrimSpace(string(b)) != "4242" {
		t.Errorf("winner's pidfile = %q", b)
	}

	// Stop releases the reservation.
	if err := won[0].Stop(); err != nil {
		t.Fatal(err)
	}
	f.exited = make(chan struct{})
	f.exitOnce = sync.Once{}
	p, err := Start(context.Background(), 5588, "")
	if err != nil {
		t.Fatalf("start after Stop: %v", err)
	}
	_ = p.Stop()
}

func TestStartPortAlreadyListening(t *testing.T) {
	f := &fakeProc{readyAt: 1, busy: true}
	f.install(t)
	if _, err := Start(context.Background(), 5588, ""); !errors.Is(err, ErrPortBusy) {
		t.Fatalf("err = %v, want ErrPortBusy", err)
	}
	if f.spawns != 0 {
		t.Errorf("spawned %d", f.spawns)
	}
}

// getprop answers 1 but the listener is another process: not ours, so not
// ready.
func TestReadyRequiresOwnListener(t *testing.T) {
	f := &fakeProc{readyAt: 1, owners: []int{9999}}
	f.install(t)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	if _, err := Start(ctx, 5588, ""); err == nil || !strings.Contains(err.Error(), "not ready") {
		t.Fatalf("err = %v", err)
	}
	f.noneLive(t)
}

func TestStartTimeoutFromEnvAndPack(t *testing.T) {
	home := t.TempDir()
	t.Setenv("MAESTRO_DROIDSIM_START_TIMEOUT", "")
	if got := startTimeout(home); got != FirstStartTimeout {
		t.Errorf("no pack: %v", got)
	}
	if err := os.MkdirAll(filepath.Join(home, ".android", "cli", "packs", "1.0", "apksim"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := startTimeout(home); got != StartTimeout {
		t.Errorf("pack: %v", got)
	}
	t.Setenv("MAESTRO_DROIDSIM_START_TIMEOUT", "90")
	if got := startTimeout(home); got != 90*time.Second {
		t.Errorf("90: %v", got)
	}
	t.Setenv("MAESTRO_DROIDSIM_START_TIMEOUT", "2m")
	if got := startTimeout(home); got != 2*time.Minute {
		t.Errorf("2m: %v", got)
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

// After the whole tree died and the kernel reused the engine's pid for an
// unrelated process, Stop must not signal that pid nor the dead root's group.
func TestStopSkipsReusedPIDsAfterRootExit(t *testing.T) {
	f := &fakeProc{readyAt: 1}
	f.install(t)
	p, err := Start(context.Background(), 5594, "")
	if err != nil {
		t.Fatal(err)
	}
	p.tree() // the engine is known
	f.mu.Lock()
	for _, pid := range []int{pidRoot, pidAdbd, pidEngine} {
		f.dieLocked(pid)
	}
	f.live[pidEngine] = true // reused by someone else
	f.starts[pidEngine] = "later"
	f.mu.Unlock()
	<-p.done
	if err := p.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.signals) != 0 {
		t.Errorf("signalled reused pids: %v", f.signals)
	}
	if !f.live[pidEngine] {
		t.Error("the reused pid was killed")
	}
}

// The root exited but adbd still runs in its group: the group is signalled.
func TestStopSignalsGroupWhileMemberAlive(t *testing.T) {
	f := &fakeProc{readyAt: 1}
	f.install(t)
	p, err := Start(context.Background(), 5594, "")
	if err != nil {
		t.Fatal(err)
	}
	p.tree()
	f.mu.Lock()
	f.dieLocked(pidRoot)
	f.mu.Unlock()
	<-p.done
	if err := p.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	f.noneLive(t)
	if !f.sent("-4242:TERM") {
		t.Errorf("group not signalled: %v", f.signals)
	}
}

func TestStartWebviewCommandLineHonoursRunDir(t *testing.T) {
	f := &fakeProc{readyAt: 1}
	f.install(t)
	run := t.TempDir()
	t.Setenv("APKSIM_RUN_DIR", run)
	p, err := Start(context.Background(), 5594, "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()
	wv := filepath.Join(run, "droidsim-5594", "data", "local", "tmp", "webview-command-line")
	if _, err := os.Stat(wv); err != nil {
		t.Errorf("webview-command-line not under APKSIM_RUN_DIR: %v", err)
	}
}
