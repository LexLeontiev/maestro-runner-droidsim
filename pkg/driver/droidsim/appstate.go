package droidsim

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/appstate"
	uia2driver "github.com/devicelab-dev/maestro-runner/pkg/driver/uiautomator2"
	"github.com/devicelab-dev/maestro-runner/pkg/droidsim"
	"github.com/devicelab-dev/maestro-runner/pkg/logger"
)

// AppStateDriver is the droidsim driver with the EXPERIMENTAL app-state
// snapshots (saveAppState / restoreAppState, appstate.Driver). It embeds the
// uiautomator2 Driver, so every other method and optional interface is
// unchanged. Remove it (and the WithAppState call in pkg/cli) to drop the
// feature: see docs/experimental-app-state.md.
type AppStateDriver struct {
	*uia2driver.Driver
	state *AppState
}

// WithAppState adds app-state snapshots to the driver New returned.
func WithAppState(d *uia2driver.Driver, c *Client) *AppStateDriver {
	return &AppStateDriver{Driver: d, state: NewAppState(c)}
}

// SaveAppState implements appstate.Driver.
func (d *AppStateDriver) SaveAppState(appID, name string) (string, error) {
	return d.state.Save(appID, name)
}

// RestoreAppState implements appstate.Driver.
func (d *AppStateDriver) RestoreAppState(appID, name string) (string, error) {
	return d.state.Restore(appID, name)
}

// AppState snapshots an app's data folders on one droidsim instance.
type AppState struct {
	Store       *appstate.Store
	InstanceDir string
	// Stop stops appID and waits until it exited.
	Stop func(appID string) error
	// APK returns the host and device paths of appID's base.apk.
	APK func(appID string) (host, device string, err error)
	// Invalidate drops cached UI state after the app's data changed.
	Invalidate func()
}

// NewAppState returns the snapshots of c's instance.
func NewAppState(c *Client) *AppState {
	instance := c.sock.Instance()
	return &AppState{
		Store:       appstate.NewStore(),
		InstanceDir: filepath.Join(droidsim.RunDir(), instance),
		Stop: func(appID string) error {
			cx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := c.sock.ForceStop(cx, appID); err != nil {
				return err
			}
			c.Invalidate()
			return c.sock.WaitGone(cx, 20*time.Millisecond)
		},
		APK: func(appID string) (string, string, error) {
			out, err := c.shell.Shell("pm path " + appID)
			if err != nil {
				return "", "", fmt.Errorf("droidsim: pm path %s: %w", appID, err)
			}
			dev := basePath(out)
			if dev == "" {
				return "", "", fmt.Errorf("droidsim: %s is not installed", appID)
			}
			return droidsim.HostPath(instance, dev), dev, nil
		},
		Invalidate: c.Invalidate,
	}
}

// Save stops appID and snapshots its data as name. The app stays stopped.
func (a *AppState) Save(appID, name string) (string, error) {
	start := time.Now()
	apk, err := a.identify(appID)
	if err != nil {
		return "", err
	}
	if err := a.Stop(appID); err != nil {
		return "", fmt.Errorf("saveAppState: stop %s: %w", appID, err)
	}
	m, err := a.Store.Save(a.InstanceDir, appID, name, apk, droidsimVersion(a.InstanceDir))
	if err != nil {
		return "", fmt.Errorf("saveAppState: %w", err)
	}
	return fmt.Sprintf("Saved app state %q of %s (%d folders) in %s", name, appID, present(m), since(start)), nil
}

// Restore stops appID and replaces its data with snapshot name. A following
// launchApp (without clearState) starts the app on it.
func (a *AppState) Restore(appID, name string) (string, error) {
	start := time.Now()
	if _, err := a.Store.Load(appID, name); err != nil {
		return "", fmt.Errorf("restoreAppState: %w", err)
	}
	apk, err := a.identify(appID)
	if err != nil {
		return "", err
	}
	if err := a.Stop(appID); err != nil {
		return "", fmt.Errorf("restoreAppState: stop %s: %w", appID, err)
	}
	m, err := a.Store.Restore(a.InstanceDir, appID, name, apk)
	if err != nil {
		return "", fmt.Errorf("restoreAppState: %w", err)
	}
	if a.Invalidate != nil {
		a.Invalidate()
	}
	if v := droidsimVersion(a.InstanceDir); m.DroidsimVersion != "" && v != "" && v != m.DroidsimVersion {
		logger.Warn("restoreAppState: %q was saved with droidsim %s, this instance runs %s", name, m.DroidsimVersion, v)
	}
	return fmt.Sprintf("Restored app state %q of %s (%d folders) in %s", name, appID, present(m), since(start)), nil
}

func (a *AppState) identify(appID string) (appstate.APK, error) {
	host, dev, err := a.APK(appID)
	if err != nil {
		return appstate.APK{}, err
	}
	return appstate.IdentifyAPK(host, dev)
}

func present(m *appstate.Manifest) int {
	n := 0
	for _, f := range m.Folders {
		if f.Present {
			n++
		}
	}
	return n
}

func since(t time.Time) string { return time.Since(t).Round(time.Millisecond).String() }

// basePath returns the base.apk path in `pm path` output (or the first APK).
func basePath(out string) string {
	first := ""
	for _, line := range strings.Split(out, "\n") {
		p := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "package:"))
		if !strings.HasSuffix(p, ".apk") {
			continue
		}
		if strings.HasSuffix(p, "/base.apk") {
			return p
		}
		if first == "" {
			first = p
		}
	}
	return first
}

// droidsimVersion reads the apksim pack version the instance runs from its
// launcher.conf (`.../packs/<version>/apksim/...`). "" when unknown.
func droidsimVersion(instanceDir string) string {
	f, err := os.Open(filepath.Join(instanceDir, "launcher.conf"))
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		i := strings.Index(line, "/packs/")
		if i < 0 {
			continue
		}
		rest := line[i+len("/packs/"):]
		if j := strings.Index(rest, "/"); j > 0 {
			return rest[:j]
		}
	}
	return ""
}
