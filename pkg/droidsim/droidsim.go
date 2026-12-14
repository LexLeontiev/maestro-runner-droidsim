// Package droidsim talks to droidsim (apksim, `android apksim`), which runs an
// Android app natively on the host instead of in an emulator. Its adbd only
// supports a subset of shell commands, so UI automation goes through the
// per-instance control socket instead.
//
// This file is the signatures-only contract from the project brief; stream S1
// fills in the bodies (client.go, viewdump.go, xml.go) and S2 adds process.go.
package droidsim

import (
	"context"
	"errors"
	"strings"
)

// PropKey is the system property that droidsim sets to "1".
const PropKey = "ro.droidsim"

// ErrNotImplemented is returned by contract stubs not yet filled in.
var ErrNotImplemented = errors.New("droidsim: not implemented")

// Shell runs one adb shell command on a device.
type Shell interface {
	Shell(cmd string) (string, error)
}

// IsDroidsim reports whether the device behind sh is a droidsim instance.
func IsDroidsim(sh Shell) bool {
	if sh == nil {
		return false
	}
	out, err := sh.Shell("getprop " + PropKey)
	return err == nil && strings.TrimSpace(out) == "1"
}

// InstanceForSerial returns the droidsim instance name for an adb serial.
func InstanceForSerial(serial string) string {
	return instanceForSerial(serial)
}

// ViewDump is the parsed `dump-views` reply.
type ViewDump struct{}

// Display is the parsed `display` reply.
type Display struct {
	Width      int `json:"width"`
	Height     int `json:"height"`
	DensityDpi int `json:"densityDpi"`
	Rotation   int `json:"rotation"`
}

// Client talks to one instance's control socket.
type Client struct {
	instance string
}

// NewClient returns a client for the named instance.
func NewClient(instance string) *Client { return &Client{instance: instance} }

// Available reports whether the control socket exists and answers.
func (c *Client) Available() bool { return false }

// Cmd sends one command line and returns the payload.
func (c *Client) Cmd(ctx context.Context, line string) ([]byte, error) { return nil, ErrNotImplemented }

// DumpViews returns the view hierarchy of the running app.
func (c *Client) DumpViews(ctx context.Context) (*ViewDump, error) { return nil, ErrNotImplemented }

// Screenshot returns a PNG of the screen.
func (c *Client) Screenshot(ctx context.Context) ([]byte, error) { return nil, ErrNotImplemented }

// Display returns the screen geometry.
func (c *Client) Display(ctx context.Context) (*Display, error) { return nil, ErrNotImplemented }

// Tap taps at x, y.
func (c *Client) Tap(ctx context.Context, x, y int) error { return ErrNotImplemented }

// Swipe swipes from x1,y1 to x2,y2 over ms milliseconds.
func (c *Client) Swipe(ctx context.Context, x1, y1, x2, y2, ms int) error { return ErrNotImplemented }

// Key presses a key by name (BACK, ENTER, DEL) or keycode.
func (c *Client) Key(ctx context.Context, key string) error { return ErrNotImplemented }

// Text types text into the focused field.
func (c *Client) Text(ctx context.Context, s string) error { return ErrNotImplemented }

// Rotate sets the screen rotation in degrees (0, 90, 180, 270).
func (c *Client) Rotate(ctx context.Context, deg int) error { return ErrNotImplemented }

// ForceStop stops the app with the given package.
func (c *Client) ForceStop(ctx context.Context, pkg string) error { return ErrNotImplemented }

// SetLocation sets the fake LocationManager fix.
func (c *Client) SetLocation(ctx context.Context, lat, lon float64) error { return ErrNotImplemented }

// ToUIAutomatorXML converts a view dump to UIAutomator-style page-source XML.
func ToUIAutomatorXML(d *ViewDump) ([]byte, error) { return nil, ErrNotImplemented }
