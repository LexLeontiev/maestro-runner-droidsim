package droidsim

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/droidsim"
)

// Shell is the uiautomator2 driver's ShellExecutor on droidsim. droidsim's
// adbd runs a subset of the shell (no `sh -c`, pipes or most `cmd`
// services), so each command the driver issues is either sent to the control
// socket, answered here, passed to adb unchanged, or refused with an
// "unsupported on droidsim" error.
type Shell struct {
	raw    droidsim.Shell
	client *Client

	// StopTimeout bounds the wait for an app to exit after a stop.
	StopTimeout time.Duration
}

// NewShell returns the shim over raw, the device's adb shell.
func NewShell(raw droidsim.Shell, client *Client) *Shell {
	return &Shell{raw: raw, client: client, StopTimeout: 10 * time.Second}
}

// Screenshot captures the display through the socket (screencap does not
// work on droidsim).
func (s *Shell) Screenshot() ([]byte, error) { return s.client.Screenshot() }

var (
	reLocation = regexp.MustCompile(`--es latitude (\S+) --es longitude (\S+)`)
	reURL      = regexp.MustCompile(`-d\s+'?([^'\s]+)'?`)
)

// unsupportedPrefixes are commands with no droidsim equivalent.
var unsupportedPrefixes = []struct{ prefix, what string }{
	{"cmd statusbar", "openNotifications"},
	{"monkey", "monkey launch"},
	{"screenrecord", "startRecording"},
	{"pgrep screenrecord", "startRecording"},
	{"cmd connectivity", "setAirplaneMode"},
	{"settings put global airplane_mode_on", "setAirplaneMode"},
	{"am broadcast -a android.intent.action.AIRPLANE_MODE", "setAirplaneMode"},
	{"am broadcast -a android.intent.action.MEDIA_SCANNER_SCAN_FILE", "addMedia"},
	{"mkdir ", "addMedia"},
	{"cmd media_provider", "addMedia"},
	{"content ", "addMedia"},
}

// Shell runs one command the uiautomator2 driver issues.
func (s *Shell) Shell(cmd string) (string, error) {
	c := strings.TrimSpace(cmd)
	f := strings.Fields(c)
	if len(f) == 0 {
		return "", nil
	}
	arg := func(i int) string {
		if i < len(f) {
			return unquote(f[i])
		}
		return ""
	}

	for _, u := range unsupportedPrefixes {
		if strings.HasPrefix(c, u.prefix) {
			return "", errUnsupported(u.what + " (`" + c + "`)")
		}
	}

	switch {
	// App lifecycle.
	case strings.HasPrefix(c, "am force-stop "), strings.HasPrefix(c, "am kill "):
		return "", s.stopApp(arg(2))
	case strings.HasPrefix(c, "pm clear "):
		pkg := arg(2)
		if strings.HasPrefix(pkg, "com.android.providers.media") {
			return "", errUnsupported("removeMedia")
		}
		if err := s.stopApp(pkg); err != nil {
			return "", err
		}
		s.client.ForgetLauncher(pkg)
		return s.raw.Shell(c)
	case strings.HasPrefix(c, "pidof "):
		// One app runs per instance, and the socket exists while it does.
		if s.client.sock.SocketExists() {
			return "1\n", nil
		}
		return "", nil
	case strings.HasPrefix(c, "dumpsys activity activities |"):
		// The clear waits (core/androidclear.go): count the app's screens and
		// task as one per `grep -c` while the app runs.
		n := 0
		if s.client.sock.SocketExists() {
			n = 1
		}
		count := strings.Count(c, "grep -c")
		return strings.TrimSpace(strings.Repeat(strconv.Itoa(n)+"\n", count)) + "\n", nil
	case strings.HasPrefix(c, "cmd activity clear-exit-info"), strings.HasPrefix(c, "dumpsys activity exit-info"):
		return "", nil
	case strings.HasPrefix(c, "am start-activity "):
		return s.raw.Shell("am start " + strings.TrimPrefix(c, "am start-activity "))
	case strings.HasPrefix(c, "am start") && strings.Contains(c, "android.intent.action.VIEW"):
		m := reURL.FindStringSubmatch(c)
		if m != nil {
			u := strings.ToLower(m[1])
			if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
				return "", errUnsupported("openLink/openBrowser for web URLs (they open on the host)")
			}
		}
		return s.raw.Shell(c)

	// Input goes through the socket.
	case strings.HasPrefix(c, "input "):
		return s.input(f)

	// Keyboard: droidsim shows no soft keyboard.
	case strings.HasPrefix(c, "dumpsys window InputMethod"):
		return "mInputShown=false\n", nil

	// Display rotation.
	case c == "dumpsys display":
		cx, cancel := ctx()
		defer cancel()
		d, err := s.client.sock.Display(cx)
		if err != nil {
			return "", nil // unobservable: core.waitForRotation moves on
		}
		return fmt.Sprintf("mCurrentOrientation=%d\n", droidsim.RotationIndex(d.Rotation)), nil
	case strings.HasPrefix(c, "settings put system accelerometer_rotation"):
		return "", nil
	case strings.HasPrefix(c, "settings put system user_rotation "):
		r, err := strconv.Atoi(arg(4))
		if err != nil || r < 0 || r > 3 {
			return "", fmt.Errorf("droidsim: bad rotation in %q", c)
		}
		cx, cancel := ctx()
		defer cancel()
		err = s.client.sock.Rotate(cx, r*90)
		s.client.Invalidate()
		return "", err

	// Dark mode.
	case c == "cmd uimode night":
		cx, cancel := ctx()
		defer cancel()
		out, err := s.client.sock.Cmd(cx, "night")
		return string(out), err
	case strings.HasPrefix(c, "cmd uimode night "):
		on := arg(3) == "yes"
		cx, cancel := ctx()
		defer cancel()
		err := s.client.sock.Night(cx, on)
		s.client.Invalidate()
		return "", err

	// Location: the Appium settings app is not needed; the fake
	// LocationManager takes the fix directly.
	case strings.HasPrefix(c, "appops set io.appium.settings"),
		strings.HasPrefix(c, "pm grant io.appium.settings"),
		strings.HasPrefix(c, "am stopservice io.appium.settings"):
		return "", nil
	case (strings.HasPrefix(c, "am start-foreground-service") || strings.HasPrefix(c, "am startservice")) &&
		strings.Contains(c, "io.appium.settings"):
		m := reLocation.FindStringSubmatch(c)
		if m == nil {
			return "", fmt.Errorf("droidsim: no location in %q", c)
		}
		lat, err1 := strconv.ParseFloat(unquote(m[1]), 64)
		lon, err2 := strconv.ParseFloat(unquote(m[2]), 64)
		if err1 != nil || err2 != nil {
			return "", fmt.Errorf("droidsim: bad location in %q", c)
		}
		cx, cancel := ctx()
		defer cancel()
		return "Starting service: droidsim location\n", s.client.sock.SetLocation(cx, lat, lon)

	// Recording cleanup runs best-effort; nothing to clean.
	case strings.HasPrefix(c, "pkill -INT screenrecord"), strings.HasPrefix(c, "rm -f /sdcard/maestro"):
		return "", nil
	}

	if strings.ContainsAny(c, "|;&><`$") {
		return "", errUnsupported("the shell command `" + c + "`")
	}
	return s.raw.Shell(c)
}

// stopApp stops pkg through the socket and waits for it to exit. Nothing
// running is success.
func (s *Shell) stopApp(pkg string) error {
	sock := s.client.sock
	if !sock.SocketExists() {
		return nil
	}
	cx, cancel := context.WithTimeout(context.Background(), s.StopTimeout)
	defer cancel()
	if err := sock.ForceStop(cx, pkg); err != nil {
		return err
	}
	s.client.Invalidate()
	return sock.WaitGone(cx, 20*time.Millisecond)
}

// input maps `input tap|swipe|keyevent|text|draganddrop` to the socket.
func (s *Shell) input(f []string) (string, error) {
	if len(f) < 2 {
		return "", fmt.Errorf("droidsim: bad input command")
	}
	var line string
	switch f[1] {
	case "tap", "swipe":
		line = strings.Join(f, " ")
	case "keyevent":
		if len(f) < 3 {
			return "", fmt.Errorf("droidsim: input keyevent needs a key")
		}
		keys := f[2:]
		if keys[0] == "--longpress" {
			return "", errUnsupported("input keyevent --longpress")
		}
		for i, k := range keys {
			keys[i] = strings.TrimPrefix(unquote(k), "KEYCODE_")
		}
		line = "input key " + strings.Join(keys, " ")
	case "text":
		text := unquote(strings.Join(f[2:], " "))
		text = strings.ReplaceAll(text, "%s", " ")
		text = strings.ReplaceAll(text, `\`, "")
		return "", s.client.typeText(text)
	default:
		return "", errUnsupported("input " + f[1])
	}
	return "", s.client.cmd(line)
}

// unquote strips one layer of shell single or double quotes.
func unquote(s string) string {
	if len(s) >= 2 && (s[0] == '\'' && s[len(s)-1] == '\'' || s[0] == '"' && s[len(s)-1] == '"') {
		return strings.ReplaceAll(s[1:len(s)-1], `'\''`, `'`)
	}
	return s
}
