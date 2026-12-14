package droidsim

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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

	done    chan struct{} // closed when the root process exits
	waitErr error         // the root's exit status, set before done closes
	lock    *os.File      // flock on <port>.lock, held until Stop

	mu    sync.Mutex
	known map[int]bool // descendants seen while running (re-parenting hides them later)

	// stopping is set when Stop begins, so a readiness check racing with a
	// Stop from a signal handler cannot report the instance ready; readyMu
	// lets Stop wait out an in-flight check before it disconnects adb.
	stopping atomic.Bool
	readyMu  sync.Mutex

	stopOnce sync.Once
	stopErr  error
}

// ErrPortBusy is returned by Start when another process holds the port or its
// reservation; callers try the next port.
var ErrPortBusy = errors.New("droidsim: port busy")

// StartTimeout bounds how long Start waits for the device to answer when ctx
// has no earlier deadline and the apksim pack is installed (later starts take
// about a second). FirstStartTimeout applies when the pack is missing, as the
// first run downloads ~280 MB. MAESTRO_DROIDSIM_START_TIMEOUT ("90s" or "90")
// overrides both.
var (
	StartTimeout      = 60 * time.Second
	FirstStartTimeout = 300 * time.Second
)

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
	// descendants lists pid's children, grandchildren and so on.
	descendants func(pid int) []int
	// signal sends sig to pid (a negative pid is a process group).
	signal func(pid int, sig syscall.Signal) error
	// alive reports whether pid still exists.
	alive func(pid int) bool
	// portBusy reports whether something already listens on port.
	portBusy func(port int) bool
	// portOwners lists the pids listening on port; an error means it cannot
	// tell (no lsof).
	portOwners func(port int) ([]int, error)
	// home is the user's home directory.
	home func() (string, error)
	// poll is the delay between readiness checks.
	poll time.Duration
	// track is how often a running instance records its process tree.
	track time.Duration
	// stopGrace is how long Stop waits after SIGTERM before SIGKILL.
	stopGrace time.Duration
}

var deps = defaultDeps()

func defaultDeps() procDeps {
	return procDeps{
		spawn:       spawnProcess,
		adb:         runADB,
		descendants: descendants,
		signal:      syscall.Kill,
		alive:       pidAlive,
		portBusy:    portBusy,
		portOwners:  portOwners,
		home:        os.UserHomeDir,
		poll:        500 * time.Millisecond,
		track:       2 * time.Second,
		stopGrace:   5 * time.Second,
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
// (getprop ro.droidsim == 1, served by our own process tree). instance
// defaults to droidsim-<port>, the name InstanceForSerial derives from the
// serial. On failure nothing is left running.
func Start(ctx context.Context, port int, instance string) (*Process, error) {
	return StartNotify(ctx, port, instance, nil)
}

// StartNotify is Start that hands the process to onSpawn as soon as it is
// spawned, before the wait for readiness, so a signal handler can Stop it
// mid-start. Stopping it makes StartNotify return an error.
//
// The port is reserved with an flock on ~/.cache/droidsim/<port>.lock for
// the life of the process, so concurrent runs never share a port; a port that
// is reserved or already listening gives ErrPortBusy.
func StartNotify(ctx context.Context, port int, instance string, onSpawn func(*Process)) (*Process, error) {
	if port <= 0 || port > 65535 {
		return nil, fmt.Errorf("droidsim: invalid port %d", port)
	}
	if instance == "" {
		instance = DefaultInstance(port)
	}
	home, err := deps.home()
	if err != nil {
		return nil, fmt.Errorf("droidsim: home directory: %w", err)
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, startTimeout(home))
		defer cancel()
	}

	stateDir := filepath.Join(home, ".cache", "droidsim")
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return nil, fmt.Errorf("droidsim: state dir: %w", err)
	}
	lock, err := lockPort(stateDir, port)
	if err != nil {
		return nil, err
	}
	if deps.portBusy(port) {
		_ = lock.Close()
		return nil, fmt.Errorf("%w: something already listens on %d", ErrPortBusy, port)
	}

	if err := prewriteWebviewCommandLine(home, instance); err != nil {
		// Not fatal: only WebView pages are affected.
		fmt.Fprintf(os.Stderr, "droidsim: could not pre-write webview-command-line: %v\n", err)
	}
	logPath := filepath.Join(stateDir, strconv.Itoa(port)+".log")
	logFile, err := os.Create(logPath)
	if err != nil {
		_ = lock.Close()
		return nil, fmt.Errorf("droidsim: log file: %w", err)
	}

	args := []string{"--no-metrics", "apksim", "--", "adbd", "--port", strconv.Itoa(port), "--headless", "--instance", instance}
	env := []string{"ANDROID_CLI_APKSIM=1", "ADB_MDNS=0", "ADB_MDNS_OPENSCREEN=0"}
	pid, wait, err := deps.spawn(androidBinary(), args, env, logFile)
	if err != nil {
		_ = logFile.Close()
		_ = lock.Close()
		return nil, fmt.Errorf("droidsim: start %s apksim adbd: %w", androidBinary(), err)
	}

	p := &Process{
		Port:     port,
		Instance: instance,
		Serial:   SerialForPort(port),
		PID:      pid,
		LogPath:  logPath,
		done:     make(chan struct{}),
		lock:     lock,
		known:    map[int]bool{},
	}
	go func() {
		p.waitErr = wait()
		_ = logFile.Close()
		close(p.done)
	}()
	// The wrapper's pidfile, so `droidsim status|stop --port N` see this one.
	_ = os.WriteFile(p.pidFile(home), []byte(strconv.Itoa(pid)+"\n"), 0o644)
	p.tree() // record the tree now, in case the root dies before the tracker runs
	go p.trackTree()
	if onSpawn != nil {
		onSpawn(p)
	}

	ticker := time.NewTicker(deps.poll)
	defer ticker.Stop()
	for {
		if p.ready(ctx) {
			return p, nil
		}
		if p.stopping.Load() {
			_ = p.Stop() // waits for the Stop in progress
			return nil, fmt.Errorf("droidsim adbd on port %d stopped while starting", port)
		}
		select {
		case <-p.done:
			_ = p.Stop() // the root is gone; its descendants may not be
			return nil, fmt.Errorf("droidsim adbd on port %d exited before it was ready (%v); log %s:\n%s",
				port, p.waitErr, logPath, tailFile(logPath, 5))
		case <-ctx.Done():
			_ = p.Stop()
			return nil, fmt.Errorf("droidsim adbd on port %d not ready: %w (log %s)", port, ctx.Err(), logPath)
		case <-ticker.C:
		}
	}
}

// startTimeout is the readiness budget: MAESTRO_DROIDSIM_START_TIMEOUT, or
// FirstStartTimeout while the apksim pack is not downloaded yet.
func startTimeout(home string) time.Duration {
	if v := strings.TrimSpace(os.Getenv("MAESTRO_DROIDSIM_START_TIMEOUT")); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			return d
		}
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return time.Duration(n) * time.Second
		}
		fmt.Fprintf(os.Stderr, "droidsim: ignoring MAESTRO_DROIDSIM_START_TIMEOUT=%q\n", v)
	}
	if !packInstalled(home) {
		return FirstStartTimeout
	}
	return StartTimeout
}

func packInstalled(home string) bool {
	packs, _ := filepath.Glob(filepath.Join(home, ".android", "cli", "packs", "*", "apksim"))
	return len(packs) > 0
}

// lockPort takes the per-port reservation. The descriptor is close-on-exec,
// so only this process holds it, and the kernel drops it if we die.
func lockPort(stateDir string, port int) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(stateDir, strconv.Itoa(port)+".lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, fmt.Errorf("droidsim: port lock: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("%w: port %d is reserved by another maestro-runner", ErrPortBusy, port)
		}
		return nil, fmt.Errorf("droidsim: port lock: %w", err)
	}
	return f, nil
}

func (p *Process) pidFile(home string) string {
	return filepath.Join(home, ".cache", "droidsim", strconv.Itoa(p.Port)+".pid")
}

func (p *Process) exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

// ready connects adb to the instance, checks ro.droidsim and that the
// listener on the port belongs to our process tree (not another runner's).
func (p *Process) ready(ctx context.Context) bool {
	p.readyMu.Lock()
	defer p.readyMu.Unlock()
	if p.exited() || p.stopping.Load() {
		return false
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, _ = deps.adb(cctx, "connect", p.Serial)
	out, err := deps.adb(cctx, "-s", p.Serial, "shell", "getprop", PropKey)
	if err != nil || strings.TrimSpace(out) != "1" {
		return false
	}
	return p.ownsPort() && !p.stopping.Load()
}

func (p *Process) ownsPort() bool {
	owners, err := deps.portOwners(p.Port)
	if err != nil {
		return true // cannot tell; the port lock and the pre-spawn check stand in
	}
	tree := p.tree()
	for _, o := range owners {
		if tree[o] {
			return true
		}
	}
	return false
}

// tree returns the live pids of the instance: the root while it runs, its
// descendants, and descendants recorded earlier (an orphaned engine is
// re-parented away from the root). It records what it finds.
func (p *Process) tree() map[int]bool {
	set := map[int]bool{}
	if p.PID > 0 && !p.exited() {
		set[p.PID] = true
		for _, c := range deps.descendants(p.PID) {
			set[c] = true
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for pid := range p.known {
		if !deps.alive(pid) {
			delete(p.known, pid) // never signal a pid that may be reused
			continue
		}
		set[pid] = true
		for _, c := range deps.descendants(pid) {
			set[c] = true
		}
	}
	for pid := range set {
		if pid != p.PID {
			p.known[pid] = true
		}
	}
	return set
}

func (p *Process) trackTree() {
	if deps.track <= 0 {
		return
	}
	t := time.NewTicker(deps.track)
	defer t.Stop()
	for {
		p.tree()
		select {
		case <-p.done:
			return
		case <-t.C:
		}
	}
}

// Stop kills the process tree and disconnects adb, then releases the port.
// Safe to call more than once and from another goroutine while Start waits.
func (p *Process) Stop() error {
	if p == nil {
		return nil
	}
	p.stopOnce.Do(func() {
		p.stopping.Store(true)
		if p.PID > 0 {
			p.stopErr = p.killTree()
		}
		// An in-flight readiness check may still `adb connect`; let it end
		// first so the disconnect is the last word.
		p.readyMu.Lock()
		p.readyMu.Unlock() //nolint:staticcheck // barrier, nothing to guard
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = deps.adb(ctx, "disconnect", p.Serial)
		if home, err := deps.home(); err == nil {
			pidFile := p.pidFile(home)
			if b, err := os.ReadFile(pidFile); err == nil && strings.TrimSpace(string(b)) == strconv.Itoa(p.PID) {
				_ = os.Remove(pidFile)
			}
		}
		if p.lock != nil && p.stopErr == nil {
			_ = p.lock.Close()
		}
	})
	return p.stopErr
}

// killTree collects the whole tree first, sends SIGTERM to all of it (and the
// root's process group), waits up to stopGrace, then SIGKILLs every survivor,
// the root included or not: the engine sits in a process group of its own.
func (p *Process) killTree() error {
	p.signalAll(p.tree(), syscall.SIGTERM)
	if p.waitGone(deps.stopGrace) {
		return nil
	}
	p.signalAll(p.tree(), syscall.SIGKILL)
	if p.waitGone(2 * time.Second) {
		return nil
	}
	left := sortedPIDs(p.tree())
	return fmt.Errorf("droidsim adbd pid %d: processes %v did not exit", p.PID, left)
}

func (p *Process) signalAll(set map[int]bool, sig syscall.Signal) {
	_ = deps.signal(-p.PID, sig)
	for _, pid := range sortedPIDs(set) {
		_ = deps.signal(pid, sig)
	}
}

func (p *Process) waitGone(d time.Duration) bool {
	step := deps.poll
	if step > 50*time.Millisecond {
		step = 50 * time.Millisecond
	}
	deadline := time.Now().Add(d)
	for {
		if len(p.tree()) == 0 {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(step)
	}
}

func sortedPIDs(set map[int]bool) []int {
	out := make([]int, 0, len(set))
	for pid := range set {
		out = append(out, pid)
	}
	sort.Ints(out)
	return out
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
	return packInstalled(home)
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

// pidAlive reports whether pid exists and is not a zombie.
func pidAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	if err := syscall.Kill(pid, 0); err != nil && !errors.Is(err, syscall.EPERM) {
		return false
	}
	out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return false
	}
	return !strings.HasPrefix(strings.TrimSpace(string(out)), "Z")
}

// PortBusy reports whether anything accepts or holds port on loopback, over
// IPv4 or IPv6, or on the wildcard address (a plain listen check misses a
// wildcard listener when SO_REUSEADDR is set).
func PortBusy(port int) bool { return portBusy(port) }

func portBusy(port int) bool {
	for _, host := range []string{"127.0.0.1", "::1"} {
		if c, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 200*time.Millisecond); err == nil {
			_ = c.Close()
			return true
		}
	}
	for _, addr := range []string{"127.0.0.1:" + strconv.Itoa(port), ":" + strconv.Itoa(port)} {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return true
		}
		_ = ln.Close()
	}
	return false
}

// portOwners lists the pids listening on port, from lsof.
func portOwners(port int) ([]int, error) {
	lsof, err := exec.LookPath("lsof")
	if err != nil {
		return nil, err
	}
	out, err := exec.Command(lsof, "-nP", "-t", "-iTCP:"+strconv.Itoa(port), "-sTCP:LISTEN").Output()
	var exitErr *exec.ExitError
	if err != nil && !(errors.As(err, &exitErr) && len(out) == 0) {
		return nil, err // lsof exits 1 when nothing listens: that is "no owners"
	}
	var pids []int
	for _, f := range strings.Fields(string(out)) {
		if pid, err := strconv.Atoi(f); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids, nil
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
