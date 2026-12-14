package cli

import (
	"context"
	"fmt"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/device"
	dsdriver "github.com/devicelab-dev/maestro-runner/pkg/driver/droidsim"
	"github.com/devicelab-dev/maestro-runner/pkg/droidsim"
	"github.com/devicelab-dev/maestro-runner/pkg/logger"
)

// droidsimDriverName is the --driver value of the droidsim driver.
const droidsimDriverName = "droidsim"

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

	cleanup := func() {
		driver.StopMockLocation()
	}
	return driver, cleanup, nil
}
