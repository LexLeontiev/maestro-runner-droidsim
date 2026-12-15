package droidsim

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/droidsim"
)

// LaunchApp starts appID's launcher activity with `am start -W -n` and waits
// until its window is drawn, answering on the control socket and settled.
func (c *Client) LaunchApp(appID string, arguments map[string]interface{}) error {
	comp, err := c.Launcher(appID)
	if err != nil {
		return err
	}
	cmd := "am start -W -n " + comp + intentExtras(arguments)
	out, err := c.shell.Shell(cmd)
	if err != nil {
		return fmt.Errorf("droidsim: %s: %w", cmd, err)
	}
	if strings.Contains(out, "Error") || strings.Contains(out, "Exception") {
		return fmt.Errorf("droidsim: %s: %s", cmd, strings.TrimSpace(out))
	}
	c.Invalidate()
	if err := c.WaitForApp(appID, c.LaunchTimeout); err != nil {
		return err
	}
	c.awaitFirstFrame()
	return nil
}

// WaitForApp waits until appID has a drawn window on the control socket.
func (c *Client) WaitForApp(appID string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var last error
	for {
		if c.sock.SocketExists() {
			cx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			d, err := c.sock.DumpViews(cx)
			cancel()
			switch {
			case err != nil:
				last = err
			case d.WindowsDrawn() && hasAppWindow(d, appID):
				return nil
			default:
				last = fmt.Errorf("no drawn window of %s yet", appID)
			}
		} else {
			last = droidsim.ErrNotRunning
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w: %s within %s: %v", errNoApp, appID, timeout, last)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func hasAppWindow(d *droidsim.ViewDump, appID string) bool {
	for _, w := range d.Windows {
		if strings.HasPrefix(w.Title, appID+"/") || w.Title == appID {
			return true
		}
	}
	// Windows without a title (dialogs) still belong to the one running app.
	return len(d.Windows) > 0 && d.Windows[0].Title == ""
}

// intentExtras renders launch arguments as am extras, as the uiautomator2
// driver's shell launch does, in a stable order.
func intentExtras(arguments map[string]interface{}) string {
	keys := make([]string, 0, len(arguments))
	for k := range arguments {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, key := range keys {
		k := core.ShellQuote(key)
		switch v := arguments[key].(type) {
		case string:
			fmt.Fprintf(&b, " --es %s %s", k, core.ShellQuote(v))
		case int:
			fmt.Fprintf(&b, " --ei %s %d", k, v)
		case int64:
			fmt.Fprintf(&b, " --ei %s %d", k, v)
		case float64:
			if v == float64(int(v)) {
				fmt.Fprintf(&b, " --ei %s %d", k, int(v))
			} else {
				fmt.Fprintf(&b, " --ef %s %f", k, v)
			}
		case bool:
			fmt.Fprintf(&b, " --ez %s %t", k, v)
		default:
			fmt.Fprintf(&b, " --es %s %s", k, core.ShellQuote(fmt.Sprintf("%v", v)))
		}
	}
	return b.String()
}

// Launcher returns appID's launcher component ("pkg/cls"), cached per app.
// droidsim's package manager does not resolve launcher intents, so it is read
// from the installed APK's manifest on the host.
func (c *Client) Launcher(appID string) (string, error) {
	c.mu.Lock()
	comp, ok := c.launchers[appID]
	c.mu.Unlock()
	if ok {
		return comp, nil
	}
	out, err := c.shell.Shell("pm path " + appID)
	if err != nil {
		return "", fmt.Errorf("droidsim: pm path %s: %w", appID, err)
	}
	var lastErr error = fmt.Errorf("%s is not installed", appID)
	for _, line := range strings.Split(out, "\n") {
		p := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "package:"))
		if !strings.HasSuffix(p, ".apk") {
			continue
		}
		comp, err := droidsim.LauncherActivity(droidsim.HostPath(c.sock.Instance(), p))
		if err != nil {
			lastErr = err
			continue
		}
		c.mu.Lock()
		c.launchers[appID] = comp
		c.mu.Unlock()
		return comp, nil
	}
	return "", fmt.Errorf("droidsim: no launcher activity for %s: %w", appID, lastErr)
}

// ForgetLauncher drops a cached launcher, after the app is reinstalled.
func (c *Client) ForgetLauncher(appID string) {
	c.mu.Lock()
	delete(c.launchers, appID)
	c.mu.Unlock()
}
