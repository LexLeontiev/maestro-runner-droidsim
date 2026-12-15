package cli

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/devicelab-dev/maestro-runner/pkg/device"
	"github.com/devicelab-dev/maestro-runner/pkg/driver/mock"
	"github.com/devicelab-dev/maestro-runner/pkg/droidsim"
	"github.com/devicelab-dev/maestro-runner/pkg/executor"
)

func TestParseAndroidTarget(t *testing.T) {
	for in, want := range map[string]string{
		"": "auto", "auto": "auto", "ANY": "auto",
		"droidsim": "droidsim", "apksim": "droidsim",
		"emulator": "emulator", " Emulator ": "emulator", "device": "emulator",
	} {
		got, err := parseAndroidTarget(in)
		if err != nil || got != want {
			t.Errorf("parseAndroidTarget(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := parseAndroidTarget("ios"); err == nil {
		t.Error("parseAndroidTarget(ios) accepted")
	}
}

func TestParseTagList(t *testing.T) {
	got := parseTagList([]string{"a, b", "", "c", " ,d"})
	if strings.Join(got, "|") != "a|b|c|d" {
		t.Errorf("parseTagList = %v", got)
	}
}

// targetFakes replaces device discovery and droidsim start/stop.
type targetFakes struct {
	ready     []string
	droidsims map[string]bool
	busyPorts map[int]bool
	available bool
	startErr  error
	taken     map[int]bool // ports another run grabs after the pre-check
	started   []int
	stopped   []string
}

func (f *targetFakes) install(t *testing.T) {
	t.Helper()
	oldIs, oldList, oldStart, oldAvail, oldPort, oldStop, oldFilter :=
		isDroidsimSerialFn, listReadyAndroidSerialsFn, startDroidsimFn, droidsimAvailableFn, droidsimPortInUseFn, stopDroidsimFn, androidTargetFilter
	t.Cleanup(func() {
		isDroidsimSerialFn, listReadyAndroidSerialsFn, startDroidsimFn, droidsimAvailableFn, droidsimPortInUseFn, stopDroidsimFn, androidTargetFilter =
			oldIs, oldList, oldStart, oldAvail, oldPort, oldStop, oldFilter
		startedDroidsims = nil
		readyDroidsims = map[*droidsim.Process]bool{}
	})
	if f.droidsims == nil {
		f.droidsims = map[string]bool{}
	}
	isDroidsimSerialFn = func(s string) bool { return f.droidsims[s] }
	listReadyAndroidSerialsFn = func() ([]string, error) { return f.ready, nil }
	droidsimAvailableFn = func() bool { return f.available }
	droidsimPortInUseFn = func(p int) bool { return f.busyPorts[p] }
	startDroidsimFn = func(ctx context.Context, port int, instance string, onSpawn func(*droidsim.Process)) (*droidsim.Process, error) {
		if f.taken[port] {
			return nil, fmt.Errorf("%w: port %d is reserved by another maestro-runner", droidsim.ErrPortBusy, port)
		}
		serial := droidsim.SerialForPort(port)
		p := &droidsim.Process{Port: port, Instance: droidsim.DefaultInstance(port), Serial: serial}
		onSpawn(p)
		if f.startErr != nil {
			return nil, f.startErr
		}
		f.started = append(f.started, port)
		f.droidsims[serial] = true
		return p, nil
	}
	stopDroidsimFn = func(p *droidsim.Process) error {
		f.stopped = append(f.stopped, p.Serial)
		return nil
	}
}

func TestResolveAndroidTarget_AutoChangesNothing(t *testing.T) {
	f := &targetFakes{ready: []string{"emulator-5554", "127.0.0.1:5584"}, droidsims: map[string]bool{"127.0.0.1:5584": true}}
	f.install(t)
	cfg := &RunConfig{AndroidTarget: AndroidTargetAuto}
	if err := resolveAndroidTarget(cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Devices) != 0 || androidTargetFilter != nil {
		t.Errorf("auto changed selection: devices %v, filter set %v", cfg.Devices, androidTargetFilter != nil)
	}
}

func TestResolveAndroidTarget_SingleDevicePicksKind(t *testing.T) {
	f := &targetFakes{ready: []string{"emulator-5554", "127.0.0.1:5584", "R5CT"}, droidsims: map[string]bool{"127.0.0.1:5584": true}}
	f.install(t)

	cfg := &RunConfig{AndroidTarget: AndroidTargetDroidsim}
	if err := resolveAndroidTarget(cfg); err != nil {
		t.Fatal(err)
	}
	if strings.Join(cfg.Devices, ",") != "127.0.0.1:5584" {
		t.Errorf("droidsim target picked %v", cfg.Devices)
	}

	cfg = &RunConfig{AndroidTarget: AndroidTargetEmulator}
	if err := resolveAndroidTarget(cfg); err != nil {
		t.Fatal(err)
	}
	if strings.Join(cfg.Devices, ",") != "emulator-5554" {
		t.Errorf("emulator target picked %v", cfg.Devices)
	}
	if androidTargetFilter == nil || androidTargetFilter("127.0.0.1:5584") || !androidTargetFilter("R5CT") {
		t.Error("emulator filter wrong")
	}
}

func TestResolveAndroidTarget_NoMatchErrors(t *testing.T) {
	f := &targetFakes{ready: []string{"emulator-5554"}}
	f.install(t)
	err := resolveAndroidTarget(&RunConfig{AndroidTarget: AndroidTargetDroidsim})
	if err == nil || !strings.Contains(err.Error(), "--start-droidsim") {
		t.Errorf("err = %v", err)
	}
}

func TestResolveAndroidTarget_FiltersDeviceList(t *testing.T) {
	f := &targetFakes{droidsims: map[string]bool{"127.0.0.1:5584": true}}
	f.install(t)
	cfg := &RunConfig{AndroidTarget: AndroidTargetEmulator, Devices: []string{"127.0.0.1:5584", "emulator-5554"}}
	if err := resolveAndroidTarget(cfg); err != nil {
		t.Fatal(err)
	}
	if strings.Join(cfg.Devices, ",") != "emulator-5554" {
		t.Errorf("devices = %v", cfg.Devices)
	}

	cfg = &RunConfig{AndroidTarget: AndroidTargetDroidsim, Devices: []string{"emulator-5554"}}
	if err := resolveAndroidTarget(cfg); err == nil {
		t.Error("no matching --device accepted")
	}

	// auto keeps a mixed list as given
	cfg = &RunConfig{AndroidTarget: AndroidTargetAuto, Devices: []string{"127.0.0.1:5584", "emulator-5554"}}
	if err := resolveAndroidTarget(cfg); err != nil || len(cfg.Devices) != 2 {
		t.Errorf("auto list = %v, %v", cfg.Devices, err)
	}
}

func TestResolveAndroidTarget_StartDroidsimParallel(t *testing.T) {
	f := &targetFakes{available: true, ready: []string{"emulator-5554"}, busyPorts: map[int]bool{5584: true}}
	f.install(t)
	cfg := &RunConfig{AndroidTarget: AndroidTargetDroidsim, StartDroidsim: true, Parallel: 2}
	if err := resolveAndroidTarget(cfg); err != nil {
		t.Fatal(err)
	}
	if len(f.started) != 2 || f.started[0] != 5586 || f.started[1] != 5588 {
		t.Errorf("started ports %v, want [5586 5588]", f.started)
	}
	if strings.Join(cfg.Devices, ",") != "127.0.0.1:5586,127.0.0.1:5588" {
		t.Errorf("devices = %v", cfg.Devices)
	}
	stopStartedDroidsims()
	if len(f.stopped) != 2 {
		t.Errorf("stopped %v", f.stopped)
	}
	stopStartedDroidsims() // nothing left to stop
	if len(f.stopped) != 2 {
		t.Errorf("stopped twice: %v", f.stopped)
	}
}

func TestResolveAndroidTarget_StartDroidsimReusesConnected(t *testing.T) {
	f := &targetFakes{available: true, ready: []string{"127.0.0.1:5590"}, droidsims: map[string]bool{"127.0.0.1:5590": true}}
	f.install(t)
	cfg := &RunConfig{AndroidTarget: AndroidTargetDroidsim, StartDroidsim: true}
	if err := resolveAndroidTarget(cfg); err != nil {
		t.Fatal(err)
	}
	if len(f.started) != 0 || strings.Join(cfg.Devices, ",") != "127.0.0.1:5590" {
		t.Errorf("started %v, devices %v", f.started, cfg.Devices)
	}

	// auto + --start-droidsim with a droidsim connected reuses it too.
	cfg = &RunConfig{AndroidTarget: AndroidTargetAuto, StartDroidsim: true}
	if err := resolveAndroidTarget(cfg); err != nil {
		t.Fatal(err)
	}
	if len(f.started) != 0 || strings.Join(cfg.Devices, ",") != "127.0.0.1:5590" {
		t.Errorf("auto: started %v, devices %v", f.started, cfg.Devices)
	}
}

// pixel is the shared USB phone: --start-droidsim must never pick it unless
// it is listed in --device.
const pixel = "99231FFAZ004RJ"

func TestResolveAndroidTarget_StartDroidsimNeverPicksPhone(t *testing.T) {
	cases := []struct {
		name        string
		ready       []string
		droidsims   []string
		parallel    int
		wantStarted int
		want        string
	}{
		{"droidsim connected, phone listed first", []string{pixel, "127.0.0.1:5590"}, []string{"127.0.0.1:5590"}, 0, 0, "127.0.0.1:5590"},
		{"only the phone", []string{pixel}, nil, 0, 1, "127.0.0.1:5584"},
		{"phone and emulator, parallel 2", []string{pixel, "emulator-5554"}, nil, 2, 2, "127.0.0.1:5584,127.0.0.1:5586"},
		{"one droidsim, parallel 2", []string{pixel, "127.0.0.1:5590"}, []string{"127.0.0.1:5590"}, 2, 1, "127.0.0.1:5584,127.0.0.1:5590"},
		{"nothing connected", nil, nil, 0, 1, "127.0.0.1:5584"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := &targetFakes{available: true, ready: c.ready, droidsims: map[string]bool{}, busyPorts: map[int]bool{5590: true}}
			for _, d := range c.droidsims {
				f.droidsims[d] = true
			}
			f.install(t)
			cfg := &RunConfig{AndroidTarget: AndroidTargetAuto, StartDroidsim: true, Parallel: c.parallel}
			if err := resolveAndroidTarget(cfg); err != nil {
				t.Fatal(err)
			}
			got := append([]string(nil), cfg.Devices...)
			sort.Strings(got)
			if len(f.started) != c.wantStarted || strings.Join(got, ",") != c.want {
				t.Errorf("started %v, devices %v; want %d started, devices %s", f.started, cfg.Devices, c.wantStarted, c.want)
			}
			for _, d := range cfg.Devices {
				if d == pixel {
					t.Errorf("phone picked: %v", cfg.Devices)
				}
			}
			if androidTargetFilter == nil || androidTargetFilter(pixel) || androidTargetFilter("emulator-5554") {
				t.Error("auto-detection filter must accept droidsim only")
			}
			stopStartedDroidsims()
		})
	}
}

func TestResolveAndroidTarget_StartDroidsimWithDeviceList(t *testing.T) {
	f := &targetFakes{available: true, ready: []string{pixel}}
	f.install(t)
	// Listed explicitly, the phone joins; nothing is started for it.
	cfg := &RunConfig{AndroidTarget: AndroidTargetAuto, StartDroidsim: true, Devices: []string{pixel}}
	if err := resolveAndroidTarget(cfg); err != nil {
		t.Fatal(err)
	}
	if len(f.started) != 0 || strings.Join(cfg.Devices, ",") != pixel {
		t.Errorf("started %v, devices %v", f.started, cfg.Devices)
	}
}

func TestResolveAndroidTarget_AutoStartDroidsimWhenNoneConnected(t *testing.T) {
	f := &targetFakes{available: true, ready: []string{"emulator-5554"}}
	f.install(t)
	cfg := &RunConfig{AndroidTarget: AndroidTargetAuto, StartDroidsim: true}
	if err := resolveAndroidTarget(cfg); err != nil {
		t.Fatal(err)
	}
	if len(f.started) != 1 || strings.Join(cfg.Devices, ",") != "127.0.0.1:5584" {
		t.Errorf("started %v, devices %v", f.started, cfg.Devices)
	}

	// --start-droidsim with the emulator target is a flag conflict.
	f2 := &targetFakes{available: true, ready: []string{"emulator-5554"}}
	f2.install(t)
	cfg = &RunConfig{AndroidTarget: AndroidTargetEmulator, StartDroidsim: true}
	err := resolveAndroidTarget(cfg)
	if err == nil || !strings.Contains(err.Error(), "conflicts") || len(f2.started) != 0 {
		t.Errorf("emulator: err %v, started %v", err, f2.started)
	}
}

func TestReadyAndroidSerials(t *testing.T) {
	f := &targetFakes{droidsims: map[string]bool{"127.0.0.1:5584": true, "127.0.0.1:5586": true}}
	f.install(t)
	oldSock, oldHeld := androidSocketInUseFn, droidsimSerialHeldFn
	t.Cleanup(func() { androidSocketInUseFn, droidsimSerialHeldFn = oldSock, oldHeld })
	androidSocketInUseFn = func(p string) bool { return p == "/tmp/uia2-emulator-5556.sock" }
	droidsimSerialHeldFn = func(s string) bool { return s == "127.0.0.1:5586" }

	out := "List of devices attached\n" +
		pixel + "\tdevice\n" +
		"emulator-5554\tdevice\n" +
		"emulator-5556\tdevice\n" +
		"emulator-5558\toffline\n" +
		"127.0.0.1:5584\tdevice\n" +
		"127.0.0.1:5586\tdevice\n"
	got := strings.Join(readyAndroidSerials(out), ",")
	if want := pixel + ",emulator-5554,127.0.0.1:5584"; got != want {
		t.Errorf("ready = %s, want %s", got, want)
	}
}

func TestCountAutoStartDevices(t *testing.T) {
	f := &targetFakes{droidsims: map[string]bool{"127.0.0.1:5584": true}}
	f.install(t)
	onlyDroidsim := []device.ConnectedDevice{{Serial: "127.0.0.1:5584", State: "device"}}
	mixed := append(onlyDroidsim, device.ConnectedDevice{Serial: pixel, State: "device"})
	cases := []struct {
		devs   []device.ConnectedDevice
		target string
		want   int
	}{
		{onlyDroidsim, "", 1},
		{onlyDroidsim, "auto", 1},
		{onlyDroidsim, "droidsim", 1},
		{onlyDroidsim, "emulator", 0},
		{mixed, "emulator", 1},
		{nil, "emulator", 0},
	}
	for _, c := range cases {
		if got := countAutoStartDevices(c.devs, c.target); got != c.want {
			t.Errorf("countAutoStartDevices(%v, %q) = %d, want %d", c.devs, c.target, got, c.want)
		}
	}
}

func TestResolveAndroidTarget_StartDroidsimErrors(t *testing.T) {
	f := &targetFakes{available: false}
	f.install(t)
	err := resolveAndroidTarget(&RunConfig{AndroidTarget: AndroidTargetDroidsim, StartDroidsim: true})
	if err == nil || !strings.Contains(err.Error(), "apksim") {
		t.Errorf("unavailable: err = %v", err)
	}

	f2 := &targetFakes{available: true, startErr: errors.New("boom")}
	f2.install(t)
	err = resolveAndroidTarget(&RunConfig{AndroidTarget: AndroidTargetDroidsim, StartDroidsim: true})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("start failure: err = %v", err)
	}

	f3 := &targetFakes{available: true, busyPorts: map[int]bool{5584: true, 5586: true, 5588: true, 5590: true, 5592: true, 5594: true, 5596: true, 5598: true}}
	f3.install(t)
	err = resolveAndroidTarget(&RunConfig{AndroidTarget: AndroidTargetDroidsim, StartDroidsim: true})
	if !errors.Is(err, droidsim.ErrNoFreePort) {
		t.Errorf("no ports: err = %v", err)
	}
}

func TestResolveAndroidTarget_IgnoredOffAndroid(t *testing.T) {
	f := &targetFakes{available: true}
	f.install(t)
	for _, cfg := range []*RunConfig{
		{Platform: "ios", AndroidTarget: AndroidTargetDroidsim, StartDroidsim: true},
		{Driver: "appium", AndroidTarget: AndroidTargetDroidsim, StartDroidsim: true},
	} {
		if err := resolveAndroidTarget(cfg); err != nil || len(f.started) != 0 || len(cfg.Devices) != 0 {
			t.Errorf("%+v: err %v, started %v", cfg.Platform+cfg.Driver, err, f.started)
		}
	}
}

func TestRunDeviceKind(t *testing.T) {
	f := &targetFakes{droidsims: map[string]bool{"127.0.0.1:5584": true}}
	f.install(t)
	ds := mock.New(mock.Config{Platform: "android", DeviceID: "127.0.0.1:5584"})
	emu := mock.New(mock.Config{Platform: "android", DeviceID: "emulator-5554"})
	ios := mock.New(mock.Config{Platform: "ios", DeviceID: "SIM"})
	if k := runDeviceKind(&RunConfig{}, ds); k != executor.DeviceKindDroidsim {
		t.Errorf("droidsim kind = %q", k)
	}
	if k := runDeviceKind(&RunConfig{Platform: "android"}, emu); k != executor.DeviceKindEmulator {
		t.Errorf("emulator kind = %q", k)
	}
	if k := runDeviceKind(&RunConfig{Platform: "ios"}, ios); k != "" {
		t.Errorf("ios kind = %q", k)
	}
	if k := runDeviceKind(&RunConfig{Driver: "appium"}, ds); k != "" {
		t.Errorf("appium kind = %q", k)
	}
}

func TestStartDroidsims_SkipsPortTakenMeanwhile(t *testing.T) {
	t.Setenv("MAESTRO_DROIDSIM_PORTS", "5588-5592")
	f := &targetFakes{available: true, taken: map[int]bool{5588: true}}
	f.install(t)
	serials, err := startDroidsims(2)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(serials, ",") != "127.0.0.1:5590,127.0.0.1:5592" {
		t.Errorf("serials = %v", serials)
	}
	// Range exhausted: error, and what was started is stopped again.
	f.taken[5590] = true
	f.started, f.stopped = nil, nil
	startedDroidsims = nil
	if _, err := startDroidsims(2); err == nil || !strings.Contains(err.Error(), "need 2, started 1") {
		t.Fatalf("err = %v", err)
	}
	if strings.Join(f.stopped, ",") != "127.0.0.1:5592" {
		t.Errorf("stopped = %v", f.stopped)
	}
}

// A droidsim is registered before it is ready, so Ctrl+C during the start
// finds it; a failed start is stopped.
func TestStartDroidsims_RegistersBeforeReady(t *testing.T) {
	t.Setenv("MAESTRO_DROIDSIM_PORTS", "5588-5590")
	f := &targetFakes{available: true, startErr: errors.New("not ready")}
	f.install(t)
	if _, err := startDroidsims(1); err == nil {
		t.Fatal("start error swallowed")
	}
	if strings.Join(f.stopped, ",") != "127.0.0.1:5588" {
		t.Errorf("half-started droidsim not stopped: %v", f.stopped)
	}
}

func TestStopPendingDroidsimsKeepsReadyOnes(t *testing.T) {
	f := &targetFakes{}
	f.install(t)
	ready := &droidsim.Process{Serial: "127.0.0.1:5588"}
	pending := &droidsim.Process{Serial: "127.0.0.1:5590"}
	registerDroidsim(ready)
	registerDroidsim(pending)
	readyDroidsims[ready] = true
	stopPendingDroidsims()
	if strings.Join(f.stopped, ",") != "127.0.0.1:5590" {
		t.Errorf("stopped = %v", f.stopped)
	}
	stopStartedDroidsims()
	if strings.Join(f.stopped, ",") != "127.0.0.1:5590,127.0.0.1:5588" {
		t.Errorf("stopped = %v", f.stopped)
	}
}

func TestResolveAndroidTarget_ParallelDroidsimShortage(t *testing.T) {
	f := &targetFakes{ready: []string{"emulator-5554", "127.0.0.1:5584"}, droidsims: map[string]bool{"127.0.0.1:5584": true}}
	f.install(t)
	cfg := &RunConfig{AndroidTarget: AndroidTargetDroidsim, Parallel: 2}
	err := resolveAndroidTarget(cfg)
	if err == nil || !strings.Contains(err.Error(), "needs 2 droidsim devices, 1 connected") {
		t.Fatalf("err = %v", err)
	}
}
