// Package droidsim talks to droidsim (apksim, `android apksim`), which runs an
// Android app natively on the host instead of in an emulator. Its adbd only
// supports a subset of shell commands, so UI automation goes through the
// per-instance control socket instead.
//
// Files: droidsim.go (contract, client), instance.go (instance name),
// viewdump.go (dump-views JSON), xml.go (UIAutomator XML), manifest.go
// (launcher activity from an APK), process.go (start/stop, stream S2).
package droidsim

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// PropKey is the system property that droidsim sets to "1".
const PropKey = "ro.droidsim"

// InstancePropKey is the system property that names the droidsim instance.
const InstancePropKey = "ro.droidsim.instance"

// ErrNotImplemented is returned by contract stubs not yet filled in.
var ErrNotImplemented = errors.New("droidsim: not implemented")

// ErrNotRunning is returned when the instance's control socket is missing:
// it only exists while an app runs.
var ErrNotRunning = errors.New("droidsim: no app running (control socket missing)")

// Shell runs one adb shell command on a device.
type Shell interface {
	Shell(cmd string) (string, error)
}

// IsDroidsim reports whether the device behind sh is a droidsim instance.
func IsDroidsim(sh Shell) bool {
	is, _ := CheckDroidsim(sh)
	return is
}

// CheckDroidsim is IsDroidsim that reports a failed getprop, so callers
// cache only a definite answer.
func CheckDroidsim(sh Shell) (bool, error) {
	if sh == nil {
		return false, nil
	}
	out, err := sh.Shell("getprop " + PropKey)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) == "1", nil
}

// Display is the parsed `display` reply.
type Display struct {
	Width      int `json:"width"`
	Height     int `json:"height"`
	DensityDpi int `json:"densityDpi"`
	Rotation   int `json:"rotation"`
}

// Default timeouts for one control-socket command.
const (
	DefaultDialTimeout = 2 * time.Second
	DefaultCmdTimeout  = 15 * time.Second
)

// Client talks to one instance's control socket.
type Client struct {
	instance string
	// SocketPath is the control socket; derived from the instance name.
	SocketPath  string
	DialTimeout time.Duration
	CmdTimeout  time.Duration
}

// NewClient returns a client for the named instance.
func NewClient(instance string) *Client {
	return &Client{
		instance:    instance,
		SocketPath:  SocketPath(instance),
		DialTimeout: DefaultDialTimeout,
		CmdTimeout:  DefaultCmdTimeout,
	}
}

// NewClientAt returns a client for an explicit socket path (tests).
func NewClientAt(socketPath string) *Client {
	c := NewClient("")
	c.SocketPath = socketPath
	return c
}

// Instance returns the instance name the client was created for.
func (c *Client) Instance() string { return c.instance }

// SocketPath returns the control socket path of an instance:
// ~/.apksim/run/<instance>/control.sock ($APKSIM_RUN_DIR overrides the root).
func SocketPath(instance string) string {
	return filepath.Join(RunDir(), instance, "control.sock")
}

// RunDir is the root of the per-instance directories.
func RunDir() string {
	if v := strings.TrimSpace(os.Getenv("APKSIM_RUN_DIR")); v != "" {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = os.Getenv("HOME")
	}
	return filepath.Join(home, ".apksim", "run")
}

// Available reports whether the control socket exists and answers.
func (c *Client) Available() bool {
	if _, err := os.Stat(c.SocketPath); err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := c.Cmd(ctx, "display")
	return err == nil
}

// SocketExists reports whether the control socket file exists (no round trip).
func (c *Client) SocketExists() bool {
	_, err := os.Stat(c.SocketPath)
	return err == nil
}

// Cmd sends one command line and returns the payload.
func (c *Client) Cmd(ctx context.Context, line string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Deadline(); !ok && c.CmdTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.CmdTimeout)
		defer cancel()
	}
	if _, err := os.Stat(c.SocketPath); err != nil {
		return nil, ErrNotRunning
	}
	dialer := net.Dialer{Timeout: c.DialTimeout}
	conn, err := dialer.DialContext(ctx, "unix", c.SocketPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || strings.Contains(err.Error(), "connection refused") {
			return nil, ErrNotRunning
		}
		return nil, fmt.Errorf("droidsim: dial %s: %w", c.SocketPath, err)
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	// Close the connection when ctx is cancelled before the reply arrives.
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.SetDeadline(time.Now())
		case <-done:
		}
	}()

	if _, err := io.WriteString(conn, strings.TrimRight(line, "\n")+"\n"); err != nil {
		return nil, fmt.Errorf("droidsim: write %q: %w", firstWord(line), err)
	}
	if uc, ok := conn.(*net.UnixConn); ok {
		_ = uc.CloseWrite()
	}
	payload, err := readReply(bufio.NewReader(conn))
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("droidsim: %s: %w", firstWord(line), ctx.Err())
		}
		return nil, fmt.Errorf("droidsim: %s: %w", firstWord(line), err)
	}
	return payload, nil
}

// CmdError is an `ERR <msg>` reply.
type CmdError struct{ Msg string }

func (e *CmdError) Error() string { return "droidsim: " + e.Msg }

// maxReplyLen caps the length an OK reply may announce, so a corrupt header
// cannot make the client allocate gigabytes.
const maxReplyLen = 64 << 20

// readReply parses `OK <len>\n<payload>` or `ERR <msg>\n`.
func readReply(r *bufio.Reader) ([]byte, error) {
	head, err := r.ReadString('\n')
	if err != nil && head == "" {
		return nil, fmt.Errorf("empty reply: %w", err)
	}
	head = strings.TrimRight(head, "\r\n")
	switch {
	case strings.HasPrefix(head, "ERR"):
		msg := strings.TrimSpace(strings.TrimPrefix(head, "ERR"))
		if rest, _ := io.ReadAll(r); len(rest) > 0 {
			msg = strings.TrimSpace(msg + " " + string(rest))
		}
		return nil, &CmdError{Msg: msg}
	case strings.HasPrefix(head, "OK"):
		n, convErr := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(head, "OK")))
		if convErr != nil || n < 0 {
			// No length: take everything that follows.
			return io.ReadAll(r)
		}
		if n > maxReplyLen {
			return nil, fmt.Errorf("reply length %d exceeds %d bytes", n, maxReplyLen)
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, fmt.Errorf("short reply (%d bytes expected): %w", n, err)
		}
		return buf, nil
	default:
		return nil, fmt.Errorf("unexpected reply %q", truncate(head, 80))
	}
}

func firstWord(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, " \t"); i > 0 {
		return s[:i]
	}
	return s
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// DumpViews returns the view hierarchy of the running app.
func (c *Client) DumpViews(ctx context.Context) (*ViewDump, error) {
	data, err := c.Cmd(ctx, "dump-views")
	if err != nil {
		return nil, err
	}
	return ParseViewDump(data)
}

// Screenshot returns a PNG of the screen.
func (c *Client) Screenshot(ctx context.Context) ([]byte, error) {
	data, err := c.Cmd(ctx, "screenshot")
	if err != nil {
		return nil, err
	}
	if !bytes.HasPrefix(data, []byte("\x89PNG")) {
		return nil, fmt.Errorf("droidsim: screenshot: not a PNG (%d bytes)", len(data))
	}
	return data, nil
}

// Display returns the screen geometry.
func (c *Client) Display(ctx context.Context) (*Display, error) {
	data, err := c.Cmd(ctx, "display")
	if err != nil {
		return nil, err
	}
	var d Display
	if err := json.Unmarshal(data, &d); err != nil {
		return nil, fmt.Errorf("droidsim: display: %w", err)
	}
	return &d, nil
}

// Tap taps at x, y.
func (c *Client) Tap(ctx context.Context, x, y int) error {
	_, err := c.Cmd(ctx, fmt.Sprintf("input tap %d %d", x, y))
	return err
}

// Swipe swipes from x1,y1 to x2,y2 over ms milliseconds.
func (c *Client) Swipe(ctx context.Context, x1, y1, x2, y2, ms int) error {
	line := fmt.Sprintf("input swipe %d %d %d %d", x1, y1, x2, y2)
	if ms > 0 {
		line += fmt.Sprintf(" %d", ms)
	}
	_, err := c.Cmd(ctx, line)
	return err
}

// Touch sends one pointer event: action is down, move or up.
func (c *Client) Touch(ctx context.Context, action string, x, y int) error {
	_, err := c.Cmd(ctx, fmt.Sprintf("input %s %d %d", action, x, y))
	return err
}

// Key presses a key by name (BACK, ENTER, DEL, CTRL+A) or Android keycode.
func (c *Client) Key(ctx context.Context, key string) error {
	_, err := c.Cmd(ctx, "input key "+key)
	return err
}

// Text types text into the focused field (IME commitText).
func (c *Client) Text(ctx context.Context, s string) error {
	q, err := json.Marshal(s)
	if err != nil {
		return err
	}
	_, err = c.Cmd(ctx, "input text "+string(q))
	return err
}

// Rotate sets the screen rotation in degrees (0, 90, 180, 270).
func (c *Client) Rotate(ctx context.Context, deg int) error {
	switch deg {
	case 0, 90, 180, 270:
	default:
		return fmt.Errorf("droidsim: rotate: %d is not 0, 90, 180 or 270", deg)
	}
	_, err := c.Cmd(ctx, fmt.Sprintf("rotate %d", deg))
	return err
}

// ForceStop stops the app with the given package. Nothing running (no
// socket, a stale one, or another app) is success.
func (c *Client) ForceStop(ctx context.Context, pkg string) error {
	if !c.IsRunning(ctx, pkg) {
		return nil
	}
	_, err := c.Cmd(ctx, "am force-stop "+pkg)
	if errors.Is(err, ErrNotRunning) {
		return nil
	}
	return err
}

// WaitGone waits until the app exited: the control socket is gone, or it is
// stale (left behind by a hard crash, so connecting is refused).
func (c *Client) WaitGone(ctx context.Context, interval time.Duration) error {
	for {
		if !c.alive(ctx) {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("droidsim: app still running: %w", ctx.Err())
		case <-time.After(interval):
		}
	}
}

// alive reports whether the socket exists and accepts a connection. Errors
// other than "not running" count as alive: the app may just be busy.
func (c *Client) alive(ctx context.Context) bool {
	if !c.SocketExists() {
		return false
	}
	pctx, cancel := context.WithTimeout(ctx, c.DialTimeout)
	defer cancel()
	_, err := c.Cmd(pctx, "ping")
	return !errors.Is(err, ErrNotRunning)
}

// RunningPackages returns the packages of the app's windows (one app runs per
// instance; an app with no window open yields none). Nothing running, or a
// stale socket, returns nil and ErrNotRunning.
func (c *Client) RunningPackages(ctx context.Context) ([]string, error) {
	data, err := c.Cmd(ctx, "windows")
	if err != nil {
		return nil, err
	}
	var w struct {
		Windows []struct {
			Title    string `json:"title"`
			Activity string `json:"activity"`
		} `json:"windows"`
	}
	if err := json.Unmarshal(data, &w); err != nil {
		return nil, fmt.Errorf("droidsim: windows: %w", err)
	}
	var out []string
	seen := map[string]bool{}
	for _, win := range w.Windows {
		name := win.Activity
		if name == "" {
			name = win.Title
		}
		i := strings.Index(name, "/")
		if i <= 0 || seen[name[:i]] {
			continue
		}
		seen[name[:i]] = true
		out = append(out, name[:i])
	}
	return out, nil
}

// IsRunning reports whether pkg runs on the instance. When the app runs but
// shows no window its package is unknown, and any pkg counts as running.
func (c *Client) IsRunning(ctx context.Context, pkg string) bool {
	if !c.SocketExists() {
		return false
	}
	pkgs, err := c.RunningPackages(ctx)
	if errors.Is(err, ErrNotRunning) {
		return false
	}
	if err != nil || len(pkgs) == 0 || pkg == "" {
		return true
	}
	for _, p := range pkgs {
		if p == pkg {
			return true
		}
	}
	return false
}

// SetLocation sets the fake LocationManager fix.
func (c *Client) SetLocation(ctx context.Context, lat, lon float64) error {
	_, err := c.Cmd(ctx, "location set "+strconv.FormatFloat(lat, 'f', -1, 64)+" "+strconv.FormatFloat(lon, 'f', -1, 64))
	return err
}

// Night switches dark mode on or off.
func (c *Client) Night(ctx context.Context, on bool) error {
	arg := "no"
	if on {
		arg = "yes"
	}
	_, err := c.Cmd(ctx, "night "+arg)
	return err
}

// ToUIAutomatorXML converts a view dump to UIAutomator-style page-source XML.
func ToUIAutomatorXML(d *ViewDump) ([]byte, error) {
	return toUIAutomatorXML(d)
}
