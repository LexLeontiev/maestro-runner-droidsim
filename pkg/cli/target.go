package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/device"
	"github.com/devicelab-dev/maestro-runner/pkg/droidsim"
	"github.com/devicelab-dev/maestro-runner/pkg/executor"
	"github.com/devicelab-dev/maestro-runner/pkg/logger"
)

// Run targeting: --android-target picks droidsim or emulator devices,
// --start-droidsim runs on droidsim only (implies --android-target droidsim),
// starting instances when too few free ones are connected, and the
// flow tags emulator-only / droidsim-only (plus --emulator-tags) keep a flow
// off devices that cannot run it (see executor.FlowEligible).

// Values of --android-target.
const (
	AndroidTargetAuto     = "auto"
	AndroidTargetDroidsim = "droidsim"
	// AndroidTargetEmulator is any Android device that is not droidsim: an
	// emulator or a real phone.
	AndroidTargetEmulator = "emulator"
)

// parseAndroidTarget normalises --android-target.
func parseAndroidTarget(s string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "auto", "any":
		return AndroidTargetAuto, nil
	case "droidsim", "apksim":
		return AndroidTargetDroidsim, nil
	case "emulator", "device", "emulators":
		return AndroidTargetEmulator, nil
	}
	return "", fmt.Errorf("invalid --android-target %q (use auto, droidsim or emulator)", s)
}

// parseTagList flattens repeated and comma-separated tag values.
func parseTagList(values []string) []string {
	var tags []string
	for _, v := range values {
		for _, t := range strings.Split(v, ",") {
			if t = strings.TrimSpace(t); t != "" {
				tags = append(tags, t)
			}
		}
	}
	return tags
}

// adbSerialShell runs single adb shell commands on one serial.
type adbSerialShell string

func (s adbSerialShell) Shell(cmd string) (string, error) {
	args := append([]string{"-s", string(s), "shell"}, strings.Fields(cmd)...)
	out, err := adbQuery(args...)
	return string(out), err
}

// isDroidsimSerialFn reports whether the adb device serial is droidsim.
// Tests replace it.
var isDroidsimSerialFn = func(serial string) bool {
	return droidsim.IsDroidsim(adbSerialShell(serial))
}

// androidDeviceKind classifies an Android serial for flow eligibility.
func androidDeviceKind(serial string) string {
	if serial == "" {
		return ""
	}
	if isDroidsimSerialFn(serial) {
		return executor.DeviceKindDroidsim
	}
	return executor.DeviceKindEmulator
}

// serialMatchesTarget reports whether serial is a device of target.
func serialMatchesTarget(serial, target string) bool {
	switch target {
	case AndroidTargetDroidsim:
		return isDroidsimSerialFn(serial)
	case AndroidTargetEmulator:
		return !isDroidsimSerialFn(serial)
	}
	return true
}

// countAutoStartDevices counts the connected devices that spare
// --auto-start-emulator a start. With --android-target emulator a droidsim
// does not count: the run could not use it.
func countAutoStartDevices(devices []device.ConnectedDevice, androidTarget string) int {
	target, err := parseAndroidTarget(androidTarget)
	if err != nil || target != AndroidTargetEmulator {
		return len(devices)
	}
	n := 0
	for _, d := range devices {
		if !isDroidsimSerialFn(d.Serial) {
			n++
		}
	}
	return n
}

// androidTargetFilter, when set, limits Android auto-detection
// (autoDetectAndroidDevices) to serials it accepts.
var androidTargetFilter func(serial string) bool

// usesAndroidDevices reports whether the run drives local Android devices,
// the only runs targeting applies to.
func usesAndroidDevices(cfg *RunConfig) bool {
	p := strings.ToLower(cfg.Platform)
	return (p == "" || p == "android") && !strings.EqualFold(cfg.Driver, "appium")
}

// runDeviceKind is the device kind of a single-device run's driver, or ""
// when the run is not on a local Android device.
func runDeviceKind(cfg *RunConfig, driver core.Driver) string {
	if !usesAndroidDevices(cfg) || driver == nil {
		return ""
	}
	info := driver.GetPlatformInfo()
	if info == nil || !strings.EqualFold(info.Platform, "android") {
		return ""
	}
	return androidDeviceKind(info.DeviceID)
}

// listReadyAndroidSerialsFn lists Android serials in state "device" that no
// other maestro-runner is driving. Tests replace it.
var listReadyAndroidSerialsFn = listReadyAndroidSerials

func listReadyAndroidSerials() ([]string, error) {
	out, err := adbQuery("devices")
	if err != nil {
		return nil, fmt.Errorf("failed to list Android devices: %w", err)
	}
	return readyAndroidSerials(string(out)), nil
}

// readyAndroidSerials parses `adb devices` output into the serials in state
// "device" that are free. A droidsim is busy while another process holds its
// instance lock (droidsim never makes the uiautomator2 socket); any other
// device while its uiautomator2 socket has a live owner.
func readyAndroidSerials(adbDevices string) []string {
	var serials []string
	for _, line := range strings.Split(adbDevices, "\n") {
		parts := strings.Fields(line)
		if len(parts) < 2 || parts[1] != "device" || strings.HasPrefix(line, "List of") {
			continue
		}
		serial := parts[0]
		if isDroidsimSerialFn(serial) {
			if droidsimSerialHeldFn(serial) {
				logger.Info("droidsim %s is in use by another maestro-runner: skipped", serial)
				continue
			}
		} else if androidSocketInUseFn(fmt.Sprintf("/tmp/uia2-%s.sock", serial)) {
			continue
		}
		serials = append(serials, serial)
	}
	return serials
}

// Busy probes for readyAndroidSerials; tests replace them.
var (
	androidSocketInUseFn = isSocketInUse
	droidsimSerialHeldFn = func(serial string) bool {
		return droidsimInstanceHeld(droidsim.InstanceFor(adbSerialShell(serial), serial))
	}
)

// Hooks for starting droidsim; tests replace them.
var (
	startDroidsimFn     = droidsim.StartNotify
	droidsimAvailableFn = droidsim.Available
	droidsimPortInUseFn = droidsimPortInUse
	stopDroidsimFn      = func(p *droidsim.Process) error { return p.Stop() }
)

// droidsimPortInUse is a quick pre-filter; the per-port lock in
// droidsim.StartNotify is what makes the choice race-free.
func droidsimPortInUse(port int) bool {
	if isPortInUse(uint16(port)) || droidsim.PortBusy(port) {
		return true
	}
	out, err := adbQuery("devices")
	return err == nil && strings.Contains(string(out), droidsim.SerialForPort(port)+"\t")
}

// startedDroidsims are the instances this run spawned, registered as soon as
// they are spawned (before they are ready) so a signal handler can stop
// them. readyDroidsims marks the ones that finished starting.
var (
	startedDroidsims   []*droidsim.Process
	readyDroidsims     = map[*droidsim.Process]bool{}
	startedDroidsimsMu sync.Mutex
)

func registerDroidsim(p *droidsim.Process) {
	startedDroidsimsMu.Lock()
	startedDroidsims = append(startedDroidsims, p)
	startedDroidsimsMu.Unlock()
}

// stopStartedDroidsims stops every droidsim this run started.
func stopStartedDroidsims() { stopDroidsims(false) }

// stopPendingDroidsims stops only the droidsims still starting: on Ctrl+C
// with --shutdown-after=false, ready ones are kept as asked but a half-started
// one is useless.
func stopPendingDroidsims() { stopDroidsims(true) }

func stopDroidsims(pendingOnly bool) {
	startedDroidsimsMu.Lock()
	var procs, keep []*droidsim.Process
	for _, p := range startedDroidsims {
		if pendingOnly && readyDroidsims[p] {
			keep = append(keep, p)
		} else {
			procs = append(procs, p)
			delete(readyDroidsims, p)
		}
	}
	startedDroidsims = keep
	startedDroidsimsMu.Unlock()
	for _, p := range procs {
		logger.Info("Stopping droidsim %s (instance %s)", p.Serial, p.Instance)
		if err := stopDroidsimFn(p); err != nil {
			logger.Error("Failed to stop droidsim %s: %v", p.Serial, err)
		}
	}
}

// startDroidsims starts n droidsim instances on free even ports 5584-5598
// (MAESTRO_DROIDSIM_PORTS narrows the range). A port another run grabs
// between the check and the start (droidsim.ErrPortBusy) is skipped.
func startDroidsims(n int) ([]string, error) {
	if n <= 0 {
		return nil, nil
	}
	if !droidsimAvailableFn() {
		return nil, fmt.Errorf("--start-droidsim: the android CLI with the apksim pack was not found (install the Android CLI and run `android apksim` once)")
	}
	lo, hi, err := droidsim.PortRangeFromEnv()
	if err != nil {
		return nil, fmt.Errorf("--start-droidsim: %w", err)
	}
	candidates, _ := droidsim.PickFreePortsIn(lo, hi, hi-lo+1, droidsimPortInUseFn)
	var serials []string
	for _, port := range candidates {
		if len(serials) == n {
			break
		}
		printSetupStep(fmt.Sprintf("Starting droidsim %d/%d on port %d...", len(serials)+1, n, port))
		p, err := startDroidsimFn(context.Background(), port, "", registerDroidsim)
		if errors.Is(err, droidsim.ErrPortBusy) {
			logger.Info("droidsim port %d taken meanwhile: %v", port, err)
			continue
		}
		if err != nil {
			stopStartedDroidsims()
			return nil, fmt.Errorf("--start-droidsim: %w", err)
		}
		startedDroidsimsMu.Lock()
		readyDroidsims[p] = true
		startedDroidsimsMu.Unlock()
		logger.Info("droidsim started: %s (instance %s, log %s)", p.Serial, p.Instance, p.LogPath)
		printSetupSuccess(fmt.Sprintf("droidsim started: %s (instance %s)", p.Serial, p.Instance))
		serials = append(serials, p.Serial)
	}
	if len(serials) < n {
		stopStartedDroidsims()
		return nil, fmt.Errorf("--start-droidsim: %w (range %d-%d): need %d, started %d", droidsim.ErrNoFreePort, lo, hi, n, len(serials))
	}
	return serials, nil
}

// resolveAndroidTarget applies --android-target and --start-droidsim to the
// run's device selection. It runs before determineExecutionMode, so the
// rest of device handling sees either an explicit cfg.Devices or, through
// androidTargetFilter, an auto-detection limited to the target. With the
// default (auto, no --start-droidsim) it changes nothing.
func resolveAndroidTarget(cfg *RunConfig) error {
	androidTargetFilter = nil
	target := cfg.AndroidTarget
	if target == "" {
		target = AndroidTargetAuto
	}
	if !usesAndroidDevices(cfg) {
		if target != AndroidTargetAuto || cfg.StartDroidsim {
			logger.Info("--android-target/--start-droidsim ignored: not a local Android run")
		}
		return nil
	}
	if cfg.StartDroidsim && target == AndroidTargetEmulator {
		return fmt.Errorf("--start-droidsim conflicts with --android-target emulator: drop one of them")
	}

	// Explicit --device list: keep the devices of the target.
	if len(cfg.Devices) > 0 {
		if target == AndroidTargetAuto {
			return nil
		}
		var kept, dropped []string
		for _, s := range cfg.Devices {
			if serialMatchesTarget(s, target) {
				kept = append(kept, s)
			} else {
				dropped = append(dropped, s)
			}
		}
		if len(kept) == 0 {
			return fmt.Errorf("--android-target %s: none of --device %s is a %s device", target, strings.Join(cfg.Devices, ","), target)
		}
		if len(dropped) > 0 {
			printSetupWarning(fmt.Sprintf("--android-target %s: not using %s", target, strings.Join(dropped, ", ")))
		}
		cfg.Devices = kept
		return nil
	}

	if target == AndroidTargetAuto {
		if !cfg.StartDroidsim {
			return nil
		}
		// --start-droidsim implies the droidsim target: the pool is droidsim
		// instances only. Phones and emulators join only through --device.
		target = AndroidTargetDroidsim
	}

	ready, err := listReadyAndroidSerialsFn()
	if err != nil && !cfg.StartDroidsim {
		return err
	}
	var ds, other []string
	for _, s := range ready {
		if isDroidsimSerialFn(s) {
			ds = append(ds, s)
		} else {
			other = append(other, s)
		}
	}

	want := cfg.Parallel
	if want < 1 {
		want = 1
	}
	var started []string
	if cfg.StartDroidsim && target == AndroidTargetDroidsim {
		if started, err = startDroidsims(want - len(ds)); err != nil {
			return err
		}
	}

	var candidates []string
	switch target {
	case AndroidTargetDroidsim:
		candidates = append(append(candidates, started...), ds...)
		androidTargetFilter = isDroidsimSerialFn
	case AndroidTargetEmulator:
		candidates = other
		androidTargetFilter = func(s string) bool { return !isDroidsimSerialFn(s) }
	}

	if cfg.Parallel > 0 {
		if len(candidates) >= want {
			cfg.Devices = candidates[:want]
			return nil
		}
		if target == AndroidTargetDroidsim {
			// Emulators started for the shortage would only be filtered out.
			return fmt.Errorf("--android-target droidsim: --parallel %d needs %d droidsim devices, %d connected; pass --start-droidsim or lower --parallel", cfg.Parallel, want, len(candidates))
		}
		// Otherwise determineExecutionMode auto-detects (through
		// androidTargetFilter), starts emulators with --auto-start-emulator,
		// or explains the shortage.
		return nil
	}
	if len(candidates) == 0 {
		hint := "connect one, or pass --start-droidsim"
		if target == AndroidTargetEmulator {
			hint = "start one (--start-emulator <avd>) or connect a phone"
		}
		return fmt.Errorf("--android-target %s: no %s device connected; %s", target, target, hint)
	}
	cfg.Devices = []string{candidates[0]}
	return nil
}

// printFlowSkipped is the sequential run's console line for a flow skipped
// because the device may not run it.
func printFlowSkipped(name, file, reason string) {
	fmt.Printf("  %s– %s (%s) skipped: %s%s\n", color(colorCyan), name, file, reason, color(colorReset))
}

// warnNothingRan flags a run in which every flow was skipped, typically
// because the devices' kind excluded them all (emulator-only flows on a
// droidsim-only pool). The exit code stays 0: nothing failed.
func warnNothingRan(result *executor.RunResult) {
	if result == nil || result.TotalFlows == 0 || result.PassedFlows+result.FailedFlows > 0 {
		return
	}
	fmt.Printf("  %s⚠ No flow ran: all %d flow(s) were skipped (reasons above). Check --android-target, --emulator-tags and the emulator-only/droidsim-only tags.%s\n",
		color(colorYellow), result.TotalFlows, color(colorReset))
}
