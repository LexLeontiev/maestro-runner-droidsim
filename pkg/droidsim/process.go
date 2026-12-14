package droidsim

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Process is a droidsim adbd instance started by maestro-runner.
type Process struct {
	Port     int
	Instance string
	Serial   string
	// PID is the pid of the `android … apksim -- adbd` process (the root of
	// the tree Stop kills).
	PID int
	// LogPath is where the adbd output goes.
	LogPath string

	done     chan struct{} // closed when the process exits
	stopOnce sync.Once
	stopErr  error
}

// StartTimeout bounds how long Start waits for the device to answer when ctx
// has no earlier deadline. The first run downloads ~280 MB; later starts take
// about a second.
var StartTimeout = 60 * time.Second

// webviewCommandLine is pre-written into a fresh instance's sandbox, as the
// droidsim wrapper does: droidsim writes the file only when it is missing,
// and without GPU rasterization WebView pages render blank.
const webviewCommandLine = "_ --force-prefers-reduced-motion --disable-webgl --disable-webgl2 --enable-gpu-rasterization\n"

// procDeps are the side effects Start/Stop need; tests replace them.
type procDeps struct {
	// spawn starts name args in its own process group with env added to the
	// environment and output to log, returning its pid and a wait function.
	spawn func(name string, args, env []string, log io.Writer) (pid int, wait func() error, err error)
	// adb runs adb with args and returns its combined output.
	adb func(ctx context.Context, args ...string) (string, error)
	// killTree signals pid, its process group and all its descendants.
	killTree func(pid int, sig syscall.Signal)
	// home is the user's home directory.
	home func() (string, error)
	// poll is the delay between readiness checks.
	poll time.Duration
	// stopGrace is how long Stop waits after SIGTERM before SIGKILL.
	stopGrace time.Duration
}

var deps = defaultDeps()

func defaultDeps() procDeps {
	return procDeps{
		spawn:     spawnProcess,
		adb:       runADB,
		killTree:  killProcessTree,
		home:      os.UserHomeDir,
		poll:      500 * time.Millisecond,
		stopGrace: 5 * time.Second,
	}
}

// androidBinary is the android CLI: $DROIDSIM_ANDROID (as the wrapper honours)
// or `android` on PATH.
func androidBinary() string {
	if v := strings.TrimSpace(os.Getenv("DROIDSIM_ANDROID")); v != "" {
		return v
	}
	return "android"
}

// DefaultInstance is the instance name the droidsim wrapper uses for a port.
func DefaultInstance(port int) string { return "droidsim-" + strconv.Itoa(port) }

// SerialForPort is the adb serial of a droidsim adbd on port.
func SerialForPort(port int) string { return "127.0.0.1:" + strconv.Itoa(port) }

// Start launches droidsim in adbd mode on port and waits until adb sees it
// (getprop ro.droidsim == 1). instance defaults to droidsim-<port>, the name
// InstanceForSerial derives from the serial. On failure nothing is left
// running.
func Start(ctx context.Context, port int, instance string) (*Process, error) {
	if port <= 0 || port > 65535 {
		return nil, fmt.Errorf("droidsim: invalid port %d", port)
	}
	if instance == "" {
		instance = DefaultInstance(port)
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, StartTimeout)
		defer cancel()
	}

	home, err := deps.home()
	if err != nil {
		return nil, fmt.Errorf("droidsim: home directory: %w", err)
	}
	if err := prewriteWebviewCommandLine(home, instance); err != nil {
		// Not fatal: only WebView pages are affected.
		fmt.Fprintf(os.Stderr, "droidsim: could not pre-write webview-command-line: %v\n", err)
	}

	stateDir := filepath.Join(home, ".cache", "droidsim")
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return nil, fmt.Errorf("droidsim: state dir: %w", err)
	}
	logPath := filepath.Join(stateDir, strconv.Itoa(port)+".log")
	logFile, err := os.Create(logPath)
	if err != nil {
		return nil, fmt.Errorf("droidsim: log file: %w", err)
	}

	args := []string{"--no-metrics", "apksim", "--", "adbd", "--port", strconv.Itoa(port), "--headless", "--instance", instance}
	env := []string{"ANDROID_CLI_APKSIM=1", "ADB_MDNS=0", "ADB_MDNS_OPENSCREEN=0"}
	pid, wait, err := deps.spawn(androidBinary(), args, env, logFile)
	if err != nil {
		_ = logFile.Close()
		return nil, fmt.Errorf("droidsim: start %s apksim adbd: %w", androidBinary(), err)
	}

	p := &Process{
		Port:     port,
		Instance: instance,
		Serial:   SerialForPort(port),
		PID:      pid,
		LogPath:  logPath,
		done:     make(chan struct{}),
	}
	var waitErr error
	go func() {
		waitErr = wait()
		_ = logFile.Close()
		close(p.done)
	}()
	// The wrapper's pidfile, so `droidsim status|stop --port N` see this one.
	pidFile := filepath.Join(stateDir, strconv.Itoa(port)+".pid")
	_ = os.WriteFile(pidFile, []byte(strconv.Itoa(pid)+"\n"), 0o644)

	ticker := time.NewTicker(deps.poll)
	defer ticker.Stop()
	for {
		if p.ready(ctx) {
			return p, nil
		}
		select {
		case <-p.done:
			_ = os.Remove(pidFile)
			return nil, fmt.Errorf("droidsim adbd on port %d exited before it was ready (%v); log %s:\n%s",
				port, waitErr, logPath, tailFile(logPath, 5))
		case <-ctx.Done():
			_ = p.Stop()
			return nil, fmt.Errorf("droidsim adbd on port %d not ready: %w (log %s)", port, ctx.Err(), logPath)
		case <-ticker.C:
		}
	}
}

// ready connects adb to the instance and checks ro.droidsim.
func (p *Process) ready(ctx context.Context) bool {
	select {
	case <-p.done:
		return false
	default:
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, _ = deps.adb(cctx, "connect", p.Serial)
	out, err := deps.adb(cctx, "-s", p.Serial, "shell", "getprop", PropKey)
	return err == nil && strings.TrimSpace(out) == "1"
}

// Stop kills the process tree and disconnects adb. Safe to call more than
// once.
func (p *Process) Stop() error {
	if p == nil {
		return nil
	}
	p.stopOnce.Do(func() {
		if p.PID > 0 {
			deps.killTree(p.PID, syscall.SIGTERM)
			select {
			case <-p.done:
			case <-time.After(deps.stopGrace):
				deps.killTree(p.PID, syscall.SIGKILL)
				select {
				case <-p.done:
				case <-time.After(2 * time.Second):
					p.stopErr = fmt.Errorf("droidsim adbd pid %d did not exit", p.PID)
				}
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = deps.adb(ctx, "disconnect", p.Serial)
		if home, err := deps.home(); err == nil {
			pidFile := filepath.Join(home, ".cache", "droidsim", strconv.Itoa(p.Port)+".pid")
			if b, err := os.ReadFile(pidFile); err == nil && strings.TrimSpace(string(b)) == strconv.Itoa(p.PID) {
				_ = os.Remove(pidFile)
			}
		}
	})
	return p.stopErr
}

// Available reports whether the android CLI with the apksim pack is installed.
func Available() bool {
	if _, err := exec.LookPath(androidBinary()); err != nil {
		return false
	}
	home, err := deps.home()
	if err != nil {
		return false
	}
	packs, _ := filepath.Glob(filepath.Join(home, ".android", "cli", "packs", "*", "apksim"))
	return len(packs) > 0
}

func prewriteWebviewCommandLine(home, instance string) error {
	path := filepath.Join(home, ".apksim", "run", instance, "data", "local", "tmp", "webview-command-line")
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(webviewCommandLine), 0o644)
}

func tailFile(path string, n int) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

func spawnProcess(name string, args, env []string, log io.Writer) (int, func() error, error) {
	cmd := exec.Command(name, args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout = log
	cmd.Stderr = log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return 0, nil, err
	}
	return cmd.Process.Pid, cmd.Wait, nil
}

func runADB(ctx context.Context, args ...string) (string, error) {
	adb := "adb"
	if _, err := exec.LookPath(adb); err != nil {
		if sdk := os.Getenv("ANDROID_HOME"); sdk != "" {
			adb = filepath.Join(sdk, "platform-tools", "adb")
		}
	}
	cmd := exec.CommandContext(ctx, adb, args...)
	cmd.Env = append(os.Environ(), "ADB_MDNS=0", "ADB_MDNS_OPENSCREEN=0")
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil && err != nil {
		return string(out), ctx.Err()
	}
	return string(out), err
}

// killProcessTree signals pid's descendants (collected first, so re-parenting
// cannot hide them), pid itself and its process group. The apksim engine of a
// running app sits in a process group of its own under adbd, so the group
// alone is not enough.
func killProcessTree(pid int, sig syscall.Signal) {
	for _, c := range descendants(pid) {
		_ = syscall.Kill(c, sig)
	}
	_ = syscall.Kill(-pid, sig)
	_ = syscall.Kill(pid, sig)
}

func descendants(pid int) []int {
	out, err := exec.Command("pgrep", "-P", strconv.Itoa(pid)).Output()
	if err != nil {
		return nil
	}
	var all []int
	for _, f := range strings.Fields(string(out)) {
		c, err := strconv.Atoi(f)
		if err != nil {
			continue
		}
		all = append(all, descendants(c)...)
		all = append(all, c)
	}
	return all
}

// ErrNoFreePort is returned by PickFreePorts when the range has too few free
// ports.
var ErrNoFreePort = errors.New("droidsim: no free even port")

// PortRangeStart and PortRangeEnd bound the even ports droidsim instances use
// (one per parallel agent, as the wrapper documents).
const (
	PortRangeStart = 5584
	PortRangeEnd   = 5598
)

// PickFreePorts returns n even ports from PortRangeStart..PortRangeEnd for
// which inUse is false, lowest first.
func PickFreePorts(n int, inUse func(port int) bool) ([]int, error) {
	return PickFreePortsIn(PortRangeStart, PortRangeEnd, n, inUse)
}

// PortRangeFromEnv reads MAESTRO_DROIDSIM_PORTS ("5588" or "5588-5598") so
// parallel agents can keep to their own ports; the default range otherwise.
func PortRangeFromEnv() (lo, hi int, err error) {
	v := strings.TrimSpace(os.Getenv("MAESTRO_DROIDSIM_PORTS"))
	if v == "" {
		return PortRangeStart, PortRangeEnd, nil
	}
	a, b, found := strings.Cut(v, "-")
	lo, err = strconv.Atoi(strings.TrimSpace(a))
	if err != nil {
		return 0, 0, fmt.Errorf("MAESTRO_DROIDSIM_PORTS=%q: %w", v, err)
	}
	hi = PortRangeEnd
	if found {
		if hi, err = strconv.Atoi(strings.TrimSpace(b)); err != nil {
			return 0, 0, fmt.Errorf("MAESTRO_DROIDSIM_PORTS=%q: %w", v, err)
		}
	}
	if lo <= 0 || hi > 65535 || lo > hi {
		return 0, 0, fmt.Errorf("MAESTRO_DROIDSIM_PORTS=%q: invalid range", v)
	}
	return lo, hi, nil
}

// PickFreePortsIn returns n even ports from lo..hi for which inUse is false,
// lowest first.
func PickFreePortsIn(lo, hi, n int, inUse func(port int) bool) ([]int, error) {
	if lo%2 != 0 {
		lo++
	}
	var ports []int
	for p := lo; p <= hi && len(ports) < n; p += 2 {
		if inUse != nil && inUse(p) {
			continue
		}
		ports = append(ports, p)
	}
	if len(ports) < n {
		return ports, fmt.Errorf("%w (range %d-%d): need %d, found %d", ErrNoFreePort, lo, hi, n, len(ports))
	}
	return ports, nil
}
