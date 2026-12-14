package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/device"
	dsdriver "github.com/devicelab-dev/maestro-runner/pkg/driver/droidsim"
	"github.com/devicelab-dev/maestro-runner/pkg/droidsim"
	"github.com/devicelab-dev/maestro-runner/pkg/logger"
)

// droidsimDriverName is the --driver value of the droidsim driver.
const droidsimDriverName = "droidsim"

// droidsimDrivers holds the drivers createDroidsimDriver made, so reports
// name the driver that ran rather than the --driver default.
var droidsimDrivers sync.Map // core.Driver -> struct{}

// resolveDriverNameFor is resolveDriverName that reports "droidsim" for a
// driver created on droidsim.
func resolveDriverNameFor(cfg *RunConfig, platform string, driver core.Driver) string {
	if driver != nil {
		if _, ok := droidsimDrivers.Load(driver); ok {
			return droidsimDriverName
		}
	}
	return resolveDriverName(cfg, platform)
}

// resolveDroidsimDriver settles the driver for a device. On droidsim the
// droidsim driver is the default and the only Android driver that works: the
// on-device servers (uiautomator2, devicelab) cannot run there, so asking for
// one fails fast instead of timing out on a server start. requested is the
// --driver value ("" when unset), def the platform default.
func resolveDroidsimDriver(requested, def string, isDroidsim bool) (string, error) {
	switch {
	case isDroidsim && (requested == "" || requested == droidsimDriverName):
		return droidsimDriverName, nil
	case isDroidsim:
		return "", fmt.Errorf("--driver %s cannot run on droidsim: it needs an on-device server droidsim does not host\n"+
			"Hint: leave --driver unset (or pass --driver droidsim) on droidsim, or run the flow on an emulator", requested)
	case requested == droidsimDriverName:
		return "", fmt.Errorf("--driver droidsim needs a droidsim device (getprop %s is not 1)", droidsim.PropKey)
	case requested == "":
		return def, nil
	}
	return requested, nil
}

// droidsimSocket returns the control-socket client for dev's instance.
func droidsimSocket(dev *device.AndroidDevice) *droidsim.Client {
	return droidsim.NewClient(droidsim.InstanceFor(dev, dev.Serial()))
}

// droidsimOwnerFile is the PID file that marks a droidsim instance as driven
// by a maestro-runner process.
func droidsimOwnerFile(instance string) string {
	return filepath.Join(droidsim.RunDir(), instance+".maestro-runner.pid")
}

// claimDroidsimInstance marks dev's instance as ours, failing when another
// live maestro-runner drives it: two runners on one instance would
// interleave taps and dumps. A file left by a dead process is taken over.
func claimDroidsimInstance(dev *device.AndroidDevice) error {
	return claimInstance(dev.Serial(), droidsim.InstanceFor(dev, dev.Serial()))
}

func claimInstance(serial, instance string) error {
	path := droidsimOwnerFile(instance)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("droidsim: %w", err)
	}
	me := os.Getpid()
	for attempt := 0; attempt < 2; attempt++ {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err == nil {
			_, werr := f.WriteString(strconv.Itoa(me))
			cerr := f.Close()
			return errors.Join(werr, cerr)
		}
		if !errors.Is(err, os.ErrExist) {
			return fmt.Errorf("droidsim: %w", err)
		}
		if pid := ownerPID(path); pid != 0 && pid != me && pidAlive(pid) {
			return fmt.Errorf("device %s (droidsim instance %s) is already in use\n"+
				"Another maestro-runner instance (pid %d) is using it.\n"+
				"Lock: %s\n"+
				"Hint: Wait for it to finish or use a different droidsim port", serial, instance, pid, path)
		} else if pid == me {
			return nil
		}
		_ = os.Remove(path) // stale: its owner is gone
	}
	return fmt.Errorf("droidsim: could not claim instance %s (%s)", instance, path)
}

// releaseDroidsimInstance removes the claim if it is ours.
func releaseDroidsimInstance(instance string) {
	path := droidsimOwnerFile(instance)
	if ownerPID(path) == os.Getpid() {
		_ = os.Remove(path)
	}
}

func ownerPID(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	return pid
}

func pidAlive(pid int) bool {
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return proc.Signal(syscall.Signal(0)) == nil
}

// stopDroidsimApp stops the app running on dev, if any, before an install:
// droidsim replaces the APK under a running app badly. appID "" stops
// whatever runs.
func stopDroidsimApp(dev *device.AndroidDevice, appID string) {
	sock := droidsimSocket(dev)
	if !sock.SocketExists() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var err error
	if appID != "" {
		err = sock.ForceStop(ctx, appID)
	} else {
		_, err = sock.Cmd(ctx, "quit")
	}
	if err == nil {
		err = sock.WaitGone(ctx, 20*time.Millisecond)
	}
	if err != nil {
		logger.Warn("droidsim: stopping the app before install: %v", err)
	}
}

// createDroidsimDriver creates the droidsim driver: the uiautomator2 Driver
// over the instance's control socket. No server is installed or started and
// no port is forwarded.
func createDroidsimDriver(cfg *RunConfig, dev *device.AndroidDevice, info device.DeviceInfo) (core.Driver, func(), error) {
	sock := droidsimSocket(dev)
	logger.Info("droidsim: instance %s, control socket %s", sock.Instance(), sock.SocketPath)

	var screenW, screenH int
	if out, err := dev.Shell("wm size"); err == nil {
		screenW, screenH = core.ParseWmSize(out)
	}
	if screenW == 0 || screenH == 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if d, err := sock.Display(ctx); err == nil {
			screenW, screenH = d.Width, d.Height
		}
		cancel()
	}
	if screenW == 0 || screenH == 0 {
		return nil, nil, fmt.Errorf("droidsim: could not read the display size of %s", dev.Serial())
	}

	appVersion, appBuild := "", ""
	if cfg.AppID != "" {
		appVersion, appBuild = dev.GetAppVersionAndBuild(cfg.AppID)
	}

	platformInfo := &core.PlatformInfo{
		Platform:     "android",
		DeviceID:     info.Serial,
		DeviceName:   fmt.Sprintf("droidsim %s", sock.Instance()),
		OSVersion:    info.SDK,
		IsSimulator:  true,
		ScreenWidth:  screenW,
		ScreenHeight: screenH,
		AppID:        cfg.AppID,
		AppVersion:   appVersion,
		AppBuild:     appBuild,
	}
	driver, _ := dsdriver.New(sock, dev, platformInfo)
	printSetupSuccess(fmt.Sprintf("droidsim driver ready (%s, %dx%d)", sock.Instance(), screenW, screenH))

	droidsimDrivers.Store(core.Driver(driver), struct{}{})
	cleanup := func() {
		driver.StopMockLocation()
		releaseDroidsimInstance(sock.Instance())
		droidsimDrivers.Delete(core.Driver(driver))
	}
	return driver, cleanup, nil
}
