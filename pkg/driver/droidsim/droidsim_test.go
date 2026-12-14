package droidsim

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	uia2driver "github.com/devicelab-dev/maestro-runner/pkg/driver/uiautomator2"
	"github.com/devicelab-dev/maestro-runner/pkg/droidsim"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
	"github.com/devicelab-dev/maestro-runner/pkg/uiautomator2"
)

// fakeSim is a control socket serving the login-screen fixture.
type fakeSim struct {
	path  string
	mu    sync.Mutex
	lines []string
	dumps int
	dump  []byte
	gone  bool // force-stop removes the socket
}

func newFakeSim(t *testing.T) *fakeSim {
	t.Helper()
	dump, err := os.ReadFile(filepath.Join("..", "..", "droidsim", "testdata", "dump_login.json"))
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "dsd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	f := &fakeSim{path: filepath.Join(dir, "control.sock"), dump: dump}
	ln, err := net.Listen("unix", f.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(c, ln)
		}
	}()
	return f
}

func (f *fakeSim) serve(c net.Conn, ln net.Listener) {
	defer c.Close()
	line, _ := bufio.NewReader(c).ReadString('\n')
	line = strings.TrimRight(line, "\n")
	f.mu.Lock()
	f.lines = append(f.lines, line)
	var payload string
	switch {
	case line == "dump-views":
		f.dumps++
		payload = string(f.dump)
	case line == "display":
		payload = `{"width":1080,"height":2400,"rotation":90,"densityDpi":420}`
	case line == "night":
		payload = "Night mode: no (configuration night=no)\n"
	case line == "screenshot":
		payload = "\x89PNG\r\n\x1a\n"
	case strings.HasPrefix(line, "am force-stop"):
		f.gone = true
	}
	f.mu.Unlock()
	_, _ = io.WriteString(c, fmt.Sprintf("OK %d\n%s", len(payload), payload))
	if f.gone {
		_ = os.Remove(f.path)
	}
}

func (f *fakeSim) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.lines...)
}

type rawShell struct {
	mu   sync.Mutex
	cmds []string
	out  map[string]string
}

func (r *rawShell) Shell(cmd string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cmds = append(r.cmds, cmd)
	return r.out[cmd], nil
}

func newTestClient(t *testing.T) (*Client, *fakeSim, *rawShell) {
	f := newFakeSim(t)
	raw := &rawShell{out: map[string]string{}}
	c := NewClient(droidsim.NewClientAt(f.path), raw)
	c.MinInterval = 0
	return c, f, raw
}

func TestParseUiSelector(t *testing.T) {
	for _, src := range []string{
		`new UiSelector().text("a \"b\"")`,
		`new UiSelector().textMatches("(?ims)(?:sign\.in)").clickable(true).enabled(false)`,
		`new UiSelector().resourceIdMatches("(?ims)(?:.*/)?(?:login)").instance(1)`,
		`new UiSelector().description("x").selected(true).checked(false).focused(true)`,
	} {
		if _, err := parseUiSelector(src); err != nil {
			t.Errorf("%s: %v", src, err)
		}
	}
	for _, src := range []string{
		`new UiSelector().childSelector(new UiSelector())`,
		`new UiSelector().text("open`,
		`new UiSelector().clickable(maybe)`,
		`new UiSelector().textMatches("(?=a)b")`,
		`//xpath`,
	} {
		if _, err := parseUiSelector(src); err == nil {
			t.Errorf("%s: expected an error", src)
		}
	}
}

func TestFindElementOverDump(t *testing.T) {
	c, f, _ := newTestClient(t)
	find := func(q string) *uiautomator2.Element {
		t.Helper()
		e, err := c.FindElement(uiautomator2.StrategyUIAutomator, q)
		if err != nil {
			return nil
		}
		return e
	}
	// Tier queries the driver builds for `tapOn: Demo mode`.
	if find(`new UiSelector().text("Demo mode").clickable(true)`) != nil {
		t.Error("the Demo mode text node is not clickable; its parent is")
	}
	e := find(`new UiSelector().text("Demo mode")`)
	if e == nil {
		t.Fatal("Demo mode not found")
	}
	if txt, _ := e.Text(); txt != "Demo mode" {
		t.Errorf("text = %q", txt)
	}
	if r, _ := e.Rect(); r.Y != 2109 {
		t.Errorf("rect = %+v", r)
	}
	for _, re := range core.UiSelectorTextTiers("bestgym", false) {
		for _, body := range re {
			if strings.HasPrefix(body, ".textMatches") && find(`new UiSelector()`+body) == nil {
				t.Errorf("case-insensitive %s missed BestGym", body)
			}
		}
	}
	if find(`new UiSelector().text("Sign in").enabled(true)`) != nil {
		t.Error("Sign in is disabled")
	}
	if find(`new UiSelector().description("Show password")`) == nil {
		t.Error("content-desc not found")
	}
	if _, err := c.FindElement(uiautomator2.StrategyClassName, "div"); !IsUnsupported(err) {
		t.Errorf("CSS find: %v", err)
	}
	// Several queries share one dump; asking one again reads a new one.
	before := f.dumps
	find(`new UiSelector().text("BestGym")`)
	find(`new UiSelector().text("BestGym")`)
	if got := f.dumps - before; got != 1 {
		t.Errorf("repeat query read %d dumps, want 1", got)
	}

	// Click taps the centre and drops the cache.
	if err := e.Click(); err != nil {
		t.Fatal(err)
	}
	sent := f.sent()
	if last := sent[len(sent)-1]; last != "input tap 579 2133" {
		t.Errorf("click sent %q", last)
	}
	if c.snap != nil {
		t.Error("click kept the cached dump")
	}
}

func TestDriverAssertAndTapOnDump(t *testing.T) {
	c, f, raw := newTestClient(t)
	drv := uia2New(c, raw)
	res := drv.Execute(&flow.AssertVisibleStep{Selector: flow.Selector{Text: "Forgot password"}})
	if !res.Success {
		t.Fatalf("assertVisible: %s %v", res.Message, res.Error)
	}
	res = drv.Execute(&flow.TapOnStep{Selector: flow.Selector{Text: "Demo mode"}})
	if !res.Success {
		t.Fatalf("tapOn: %s %v", res.Message, res.Error)
	}
	sent := f.sent()
	if last := sent[len(sent)-1]; !strings.HasPrefix(last, "input tap ") {
		t.Errorf("tap sent %q", last)
	}
	start := time.Now()
	res = drv.Execute(&flow.AssertVisibleStep{Selector: flow.Selector{Text: "Nope"}, BaseStep: flow.BaseStep{TimeoutMs: 300}})
	if res.Success {
		t.Error("missing text asserted visible")
	}
	if time.Since(start) > 3*time.Second {
		t.Errorf("not-found took %s", time.Since(start))
	}
}

func TestShellShim(t *testing.T) {
	c, f, raw := newTestClient(t)
	sh := NewShell(raw, c)
	must := func(cmd string) string {
		t.Helper()
		out, err := sh.Shell(cmd)
		if err != nil {
			t.Fatalf("%s: %v", cmd, err)
		}
		return out
	}
	if out := must("pidof a.b || true"); out == "" {
		t.Error("pidof with the socket up should report a pid")
	}
	if out := must("dumpsys window InputMethod"); !strings.Contains(out, "mInputShown=false") {
		t.Errorf("InputMethod = %q", out)
	}
	if out := must("dumpsys display"); out != "mCurrentOrientation=1\n" {
		t.Errorf("dumpsys display = %q", out)
	}
	if out := must("cmd uimode night"); !strings.HasPrefix(out, "Night mode: no") {
		t.Errorf("night = %q", out)
	}
	must("input swipe 1 2 3 4 300")
	must("input keyevent 66")
	must("input text 'a%sb'")
	must("settings put system user_rotation 3")
	must("am start-foreground-service --user 0 -n io.appium.settings/.LocationService --es latitude 52.1 --es longitude 21.5")
	must("cmd uimode night yes")
	must("wm size")
	must("am start-activity -W -n a.b/.Main")
	for _, cmd := range []string{
		"cmd statusbar expand-notifications",
		"cmd connectivity airplane-mode enable",
		"am start -a android.intent.action.VIEW -d 'https://example.com'",
		"screenrecord /sdcard/x.mp4 </dev/null >/dev/null 2>&1 &",
		"dumpsys package a.b | grep x",
	} {
		if _, err := sh.Shell(cmd); !IsUnsupported(err) {
			t.Errorf("%s: want unsupported, got %v", cmd, err)
		}
	}
	if out := must("dumpsys activity activities | grep -cE 'x'; dumpsys window windows | grep -cE 'y'; true"); strings.Fields(out)[0] != "1" || len(strings.Fields(out)) != 2 {
		t.Errorf("clear check = %q", out)
	}
	must("pm clear a.b") // stops via the socket first
	if out := must("pidof a.b || true"); out != "" {
		t.Errorf("pidof after stop = %q", out)
	}
	if out := must("dumpsys activity activities | grep -cE 'x'; true"); out != "0\n" {
		t.Errorf("clear check after stop = %q", out)
	}
	must("am force-stop a.b") // nothing running: fine

	got := strings.Join(f.sent(), "\n")
	for _, want := range []string{"input swipe 1 2 3 4 300", "input key 66", `input text "a b"`, "rotate 270",
		"location set 52.1 21.5", "night yes", "am force-stop a.b"} {
		if !strings.Contains(got, want) {
			t.Errorf("socket did not get %q:\n%s", want, got)
		}
	}
	rawGot := strings.Join(raw.cmds, "\n")
	for _, want := range []string{"wm size", "am start -W -n a.b/.Main", "pm clear a.b"} {
		if !strings.Contains(rawGot, want) {
			t.Errorf("adb did not get %q:\n%s", want, rawGot)
		}
	}
}

func TestLauncherFromInstalledAPK(t *testing.T) {
	apk, err := filepath.Abs(filepath.Join("..", "..", "..", "drivers", "android", "settings_apk-debug.apk"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(apk); err != nil {
		t.Skip("bundled settings APK not present")
	}
	run, err := os.MkdirTemp("", "dsr")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(run)
	t.Setenv("APKSIM_RUN_DIR", run)
	dir := filepath.Join(run, "inst", "data", "app", "x")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(apk, filepath.Join(dir, "base.apk")); err != nil {
		t.Fatal(err)
	}
	raw := &rawShell{out: map[string]string{"pm path io.appium.settings": "package:/data/app/x/base.apk\n"}}
	c := NewClient(droidsim.NewClient("inst"), raw)
	comp, err := c.Launcher("io.appium.settings")
	if err != nil {
		t.Fatal(err)
	}
	if comp != "io.appium.settings/io.appium.settings.Settings" {
		t.Errorf("launcher = %q", comp)
	}
	if _, err := c.Launcher("io.appium.settings"); err != nil || len(raw.cmds) != 1 {
		t.Errorf("launcher not cached: %v %v", err, raw.cmds)
	}
}

func TestIntentExtrasAndFingerPath(t *testing.T) {
	got := intentExtras(map[string]interface{}{"b": true, "a": "x y", "n": 3.0})
	if got != ` --es 'a' 'x y' --ez 'b' true --ei 'n' 3` {
		t.Errorf("extras = %q", got)
	}
	x1, y1, x2, y2, err := fingerPath(uiautomator2.NewRect(0, 0, 100, 200), "up", 0.5)
	if err != nil || x1 != 50 || y1 != 150 || x2 != 50 || y2 != 50 {
		t.Errorf("up path = %d,%d -> %d,%d %v", x1, y1, x2, y2, err)
	}
}

func uia2New(c *Client, raw *rawShell) *uia2driver.Driver {
	info := &core.PlatformInfo{Platform: "android", ScreenWidth: 1080, ScreenHeight: 2400}
	d := uia2driver.New(c, info, NewShell(raw, c))
	d.SetFindTimeout(2000)
	return d
}
