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

// fakeSim is a control socket serving the sample app's home-screen fixture.
type fakeSim struct {
	path  string
	mu    sync.Mutex
	lines []string
	dumps int
	dump  []byte
	gone  bool // force-stop removes the socket
	// reply answers commands the switch below does not (settle_test.go).
	reply func(line string) string
}

func newFakeSim(t *testing.T) *fakeSim {
	t.Helper()
	dump, err := os.ReadFile(filepath.Join("..", "..", "droidsim", "testdata", "dump_home.json"))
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
	case line == "windows":
		payload = `{"windows":[{"title":"dev.maestrorunner.sample/dev.maestrorunner.sample.MainActivity","activity":"dev.maestrorunner.sample/.MainActivity"}]}`
	case line == "ping":
		payload = "pong"
	case line == "night":
		payload = "Night mode: no (configuration night=no)\n"
	case line == "screenshot":
		payload = "\x89PNG\r\n\x1a\n"
	case strings.HasPrefix(line, "am force-stop"):
		f.gone = true
	case f.reply != nil:
		payload = f.reply(line)
	}
	gone := f.gone
	f.mu.Unlock()
	_, _ = io.WriteString(c, fmt.Sprintf("OK %d\n%s", len(payload), payload))
	if gone {
		_ = os.Remove(f.path)
	}
}

// lastTap is the last `input tap` command sent: a tap is followed by the
// reads of its settle wait.
func lastTap(sent []string) string {
	for i := len(sent) - 1; i >= 0; i-- {
		if strings.HasPrefix(sent[i], "input tap") {
			return sent[i]
		}
	}
	return ""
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
	// Tier queries the driver builds for `tapOn: Form`.
	if find(`new UiSelector().text("Form").clickable(true)`) != nil {
		t.Error("the Form label is not clickable; its button is")
	}
	e := find(`new UiSelector().text("Form")`)
	if e == nil {
		t.Fatal("Form not found")
	}
	if txt, _ := e.Text(); txt != "Form" {
		t.Errorf("text = %q", txt)
	}
	if r, _ := e.Rect(); r.Y != 342 {
		t.Errorf("rect = %+v", r)
	}
	for _, re := range core.UiSelectorTextTiers("sample home", false) {
		for _, body := range re {
			if strings.HasPrefix(body, ".textMatches") && find(`new UiSelector()`+body) == nil {
				t.Errorf("case-insensitive %s missed Sample Home", body)
			}
		}
	}
	// Compose testTag (testTagsAsResourceId) is the resource-id.
	if find(`new UiSelector().resourceId("nav_form").clickable(true)`) == nil {
		t.Error("testTag nav_form not found as a resource id")
	}
	if find(`new UiSelector().resourceIdMatches("(?ims)(?:.*/)?(?:nav_list)")`) == nil {
		t.Error("resourceIdMatches nav_list missed")
	}
	if find(`new UiSelector().text("Form").enabled(false)`) != nil {
		t.Error("Form is enabled")
	}
	if _, err := c.FindElement(uiautomator2.StrategyClassName, "div"); !IsUnsupported(err) {
		t.Errorf("CSS find: %v", err)
	}
	// Several queries share one dump; asking one again reads a new one.
	before := f.dumps
	find(`new UiSelector().text("Sample Home")`)
	find(`new UiSelector().text("Sample Home")`)
	if got := f.dumps - before; got != 1 {
		t.Errorf("repeat query read %d dumps, want 1", got)
	}

	// Click taps the centre and drops the cache.
	if err := e.Click(); err != nil {
		t.Fatal(err)
	}
	if tap := lastTap(f.sent()); tap != "input tap 540 368" {
		t.Errorf("click sent %q", tap)
	}
	if c.snap != nil {
		t.Error("click kept the cached dump")
	}
}

func TestDriverAssertAndTapOnDump(t *testing.T) {
	c, f, raw := newTestClient(t)
	drv := uia2New(c, raw)
	res := drv.Execute(&flow.AssertVisibleStep{Selector: flow.Selector{Text: "Sample Home"}})
	if !res.Success {
		t.Fatalf("assertVisible: %s %v", res.Message, res.Error)
	}
	res = drv.Execute(&flow.TapOnStep{Selector: flow.Selector{Text: "Form"}})
	if !res.Success {
		t.Fatalf("tapOn: %s %v", res.Message, res.Error)
	}
	if tap := lastTap(f.sent()); tap == "" {
		t.Error("tapOn sent no tap")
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
	const app = "dev.maestrorunner.sample"
	if out := must("pidof " + app + " || true"); out == "" {
		t.Error("pidof of the running app should report a pid")
	}
	if out := must("pidof other.app || true"); out != "" {
		t.Errorf("pidof of another app = %q", out)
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
	deep := `am start -a android.intent.action.VIEW -d 'myapp://x?a=1&b=2'`
	must(deep)
	if raw.cmds[len(raw.cmds)-1] != deep {
		t.Errorf("deep link reached adb as %q", raw.cmds[len(raw.cmds)-1])
	}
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
	check := `dumpsys activity activities | grep -cE 'Hist .* u[0-9]+ dev\.maestrorunner\.sample/'; dumpsys window windows | grep -cE 'y'; true`
	if out := must(check); strings.Fields(out)[0] != "1" || len(strings.Fields(out)) != 2 {
		t.Errorf("clear check = %q", out)
	}
	if out := must(`dumpsys activity activities | grep -cE 'other\.app/'; true`); out != "0\n" {
		t.Errorf("clear check of another app = %q", out)
	}
	// Stopping or clearing another app leaves the running one alone.
	must("am force-stop other.app")
	must("pm clear other.app")
	if strings.Contains(strings.Join(f.sent(), "\n"), "am force-stop other.app") {
		t.Error("force-stop of a package that is not running reached the socket")
	}
	must("pm clear " + app) // stops via the socket first
	if out := must("pidof " + app + " || true"); out != "" {
		t.Errorf("pidof after stop = %q", out)
	}
	if out := must(check); strings.Fields(out)[0] != "0" {
		t.Errorf("clear check after stop = %q", out)
	}
	must("am force-stop " + app) // nothing running: fine

	got := strings.Join(f.sent(), "\n")
	for _, want := range []string{"input swipe 1 2 3 4 300", "input key 66", `input text "a b"`, "rotate 270",
		"location set 52.1 21.5", "night yes", "am force-stop " + app} {
		if !strings.Contains(got, want) {
			t.Errorf("socket did not get %q:\n%s", want, got)
		}
	}
	rawGot := strings.Join(raw.cmds, "\n")
	for _, want := range []string{"wm size", "am start -W -n a.b/.Main", "pm clear " + app, "pm clear other.app"} {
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

func TestInputTextDecoding(t *testing.T) {
	for in, want := range map[string]string{
		`input text 'a  b'`:       "a  b",
		`input text hello%sworld`: "hello world",
		`input text a\ b\\c`:      `a b\c`,
		`input text "x\y"`:        `x\y`,
	} {
		if got := inputText(in); got != want {
			t.Errorf("%s -> %q, want %q", in, got, want)
		}
	}
}

func TestClipAndTextAtResizedField(t *testing.T) {
	r := clip(uiautomator2.ElementRect{X: 0, Y: 2300, Width: 100, Height: 300}, 1080, 2400)
	if r.Y != 2300 || r.Height != 100 {
		t.Errorf("clip = %+v", r)
	}
	if x, y := center(r); x != 50 || y != 2350 {
		t.Errorf("centre = %d,%d", x, y)
	}
	c, _, _ := newTestClient(t)
	// The Basics button is 42,159-1038,285; a field that moved a little is
	// still found by most of its area.
	got, err := c.textAt(uiautomator2.ElementRect{X: 485, Y: 195, Width: 111, Height: 60}, "android.widget.TextView")
	if err != nil || got != "Basics" {
		t.Errorf("textAt resized = %q %v", got, err)
	}
	if _, err := c.textAt(uiautomator2.ElementRect{X: 0, Y: 2000, Width: 10, Height: 10}, "android.widget.TextView"); err == nil {
		t.Error("textAt of nothing should fail")
	}
}

func TestPartlyOffScreenElementKeepsRealBounds(t *testing.T) {
	c, f, _ := newTestClient(t)
	c.dispW, c.dispH = 1080, 2400
	// A row whose lower half is below the display.
	e := c.newElement(&uia2driver.ParsedElement{
		Text:      "Item 30",
		ClassName: "android.widget.TextView",
		Bounds:    core.Bounds{X: 0, Y: 2300, Width: 1080, Height: 200},
	})
	r, err := e.Rect()
	if err != nil {
		t.Fatal(err)
	}
	if r.Y != 2300 || r.Height != 200 {
		t.Errorf("reported rect = %+v, want the real 0,2300 1080x200", r)
	}
	if err := e.Click(); err != nil {
		t.Fatal(err)
	}
	if tap := lastTap(f.sent()); tap != "input tap 540 2350" {
		t.Errorf("click sent %q, want the centre of the on-screen part", tap)
	}
}

// A stale cached launcher makes `am start` fail: the launcher is resolved
// again from the APK and the start retried once with the new component. A
// launcher that resolves the same is not retried.
func TestLaunchAppRetriesWithFreshLauncher(t *testing.T) {
	apk, err := filepath.Abs(filepath.Join("..", "..", "drivers", "android", "settings_apk-debug.apk"))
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
	defer func() { _ = os.RemoveAll(run) }()
	t.Setenv("APKSIM_RUN_DIR", run)
	dir := filepath.Join(run, "inst", "data", "app", "x")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(apk, filepath.Join(dir, "base.apk")); err != nil {
		t.Fatal(err)
	}
	const (
		app   = "io.appium.settings"
		stale = app + "/" + app + ".Gone"
		fresh = app + "/" + app + ".Settings"
	)
	raw := &rawShell{out: map[string]string{
		"pm path " + app:          "package:/data/app/x/base.apk\n",
		"am start -W -n " + stale: "Error: Activity class {" + stale + "} does not exist.\n",
		"am start -W -n " + fresh: "Error: still broken\n",
	}}
	c := NewClient(droidsim.NewClient("inst"), raw)
	c.launchers[app] = stale
	err = c.LaunchApp(app, nil)
	if err == nil || !strings.Contains(err.Error(), "still broken") {
		t.Errorf("err = %v, want the retry's error", err)
	}
	starts := func() []string {
		raw.mu.Lock()
		defer raw.mu.Unlock()
		var out []string
		for _, cmd := range raw.cmds {
			if strings.HasPrefix(cmd, "am start") {
				out = append(out, cmd)
			}
		}
		return out
	}
	if got := starts(); len(got) != 2 || !strings.HasSuffix(got[1], fresh) {
		t.Errorf("am starts = %v, want the stale one then %s", got, fresh)
	}

	// Same component after re-resolving: no pointless second start.
	raw.mu.Lock()
	raw.cmds = nil
	raw.mu.Unlock()
	if err := c.LaunchApp(app, nil); err == nil {
		t.Error("a failing start should fail")
	}
	if got := starts(); len(got) != 1 {
		t.Errorf("am starts = %v, want one", got)
	}
}

func TestHasAppWindow(t *testing.T) {
	win := func(title, name string) droidsim.Window { return droidsim.Window{Title: title, Name: name} }
	for _, tc := range []struct {
		name string
		wins []droidsim.Window
		want bool
	}{
		{"title", []droidsim.Window{win("a.b/a.b.Main", "")}, true},
		{"bare package title", []droidsim.Window{win("a.b", "")}, true},
		{"name when untitled", []droidsim.Window{win("", "a.b/a.b.Main/android.view.ViewRootImpl@1")}, true},
		{"package prefix only", []droidsim.Window{win("a.bc/a.bc.Main", "")}, false},
		{"untitled window of another app", []droidsim.Window{win("", "x.y/x.y.Main/ViewRootImpl@2")}, false},
		{"untitled, unnamed", []droidsim.Window{win("", "")}, false},
		{"none", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := hasAppWindow(&droidsim.ViewDump{Windows: tc.wins}, "a.b"); got != tc.want {
				t.Errorf("hasAppWindow = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestFingerPathStaysInArea(t *testing.T) {
	area := uiautomator2.NewRect(10, 20, 100, 200) // x 10..109, y 20..219
	for _, dir := range []string{"up", "down", "left", "right"} {
		x1, y1, x2, y2, err := fingerPath(area, dir, 1)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range [][2]int{{x1, y1}, {x2, y2}} {
			if p[0] < 10 || p[0] > 109 || p[1] < 20 || p[1] > 219 {
				t.Errorf("%s: point %v outside the area", dir, p)
			}
		}
	}
	if _, _, _, _, err := fingerPath(area, "diagonal", 1); err == nil {
		t.Error("unknown direction accepted")
	}
}

// sheetDump is an activity under a bottom sheet with one text field.
func sheetDump(sheetFocus, fieldFocus bool) []byte {
	return []byte(fmt.Sprintf(`{"display":{"width":1080,"height":2400},"windows":[
{"name":"main","title":"a.b/a.b.Main","hasWindowFocus":false,"drawsFinished":1,
 "root":{"class":"android.widget.FrameLayout","bounds":[0,0,1080,2400],"focused":true}},
{"name":"sheet","title":"a.b/a.b.Main","hasWindowFocus":%t,"drawsFinished":1,
 "root":{"class":"android.widget.FrameLayout","bounds":[0,1600,1080,2400],"children":[
  {"class":"android.widget.EditText","resourceId":"edit_text","bounds":[0,1700,1080,1800],"focused":%t}]}}]}`,
		sheetFocus, fieldFocus))
}

// A tap that opens a bottom sheet returns before the sheet and its field have
// focus; typing into the focused element waits for the field and types there
// without tapping anything.
func TestActiveElementWaitsForFocusedTextField(t *testing.T) {
	c, f, _ := newTestClient(t)
	c.InputFocusTimeout = 2 * time.Second
	f.mu.Lock()
	f.dump = sheetDump(false, false)
	f.mu.Unlock()
	go func() {
		time.Sleep(100 * time.Millisecond)
		f.mu.Lock()
		f.dump = sheetDump(true, false)
		f.mu.Unlock()
		time.Sleep(100 * time.Millisecond)
		f.mu.Lock()
		f.dump = sheetDump(true, true)
		f.mu.Unlock()
	}()

	el, err := c.ActiveElement()
	if err != nil {
		t.Fatal(err)
	}
	if r, _ := el.Rect(); r != (uiautomator2.ElementRect{X: 0, Y: 1700, Width: 1080, Height: 100}) {
		t.Fatalf("active element at %+v, want the text field", r)
	}
	if err := el.SendKeys("hi"); err != nil {
		t.Fatal(err)
	}
	for _, line := range f.sent() {
		if strings.HasPrefix(line, "input tap") {
			t.Errorf("tapped before typing: %q", line)
		}
	}
	if sent := f.sent(); sent[len(sent)-1] != `input text "hi"` {
		t.Errorf("last command = %q", sent[len(sent)-1])
	}
}

// Without a text field, the focused element is returned after the timeout.
func TestActiveElementWithoutTextField(t *testing.T) {
	c, f, _ := newTestClient(t)
	c.InputFocusTimeout = 100 * time.Millisecond
	f.mu.Lock()
	f.dump = []byte(`{"display":{"width":1080,"height":2400},"windows":[
{"name":"main","title":"a.b/a.b.Main","hasWindowFocus":true,"drawsFinished":1,
 "root":{"class":"android.widget.FrameLayout","bounds":[0,0,1080,2400],"focused":true}}]}`)
	f.mu.Unlock()
	start := time.Now()
	el, err := c.ActiveElement()
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) < c.InputFocusTimeout {
		t.Error("returned before the timeout")
	}
	if r, _ := el.Rect(); r.Height != 2400 {
		t.Errorf("active element at %+v, want the focused root", r)
	}
}

// A swipe returns once the app has stopped drawing: frames keep coming for a
// while after the finger lifts (a card flying out), then stop.
func TestSwipeWaitsForTheScreenToSettle(t *testing.T) {
	c, f, raw := newTestClient(t)
	sh := NewShell(raw, c)
	const animation = 200 * time.Millisecond
	var lifted time.Time
	swaps := 0
	f.reply = func(line string) string { // called with f.mu held
		switch {
		case strings.HasPrefix(line, "input swipe"):
			lifted = time.Now()
		case line == "gpu":
			if time.Since(lifted) < animation {
				swaps++
			}
			return fmt.Sprintf("swaps=%d", swaps)
		case line == "vsync":
			return "delivered=1"
		}
		return ""
	}
	start := time.Now()
	if _, err := sh.Shell("input swipe 100 200 300 200 300"); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took < animation+actionQuiet-2*launchPoll || took >= actionSettleMax {
		t.Errorf("swipe returned after %s, want once the frames stop for %s", took, actionQuiet)
	}
}

// A tap returns once the view tree has stopped changing, even while frames
// keep coming (a looping animation).
func TestTapWaitsForTheTreeToSettle(t *testing.T) {
	c, f, raw := newTestClient(t)
	sh := NewShell(raw, c)
	const change = 200 * time.Millisecond
	home := f.dump
	other := []byte(strings.Replace(string(home), "Basics", "Basic", 1))
	swaps := 0
	f.reply = func(line string) string { // called with f.mu held
		switch {
		case strings.HasPrefix(line, "input tap"):
			go func() { // the tree changes twice within `change`, then stays
				for _, d := range [][]byte{other, home} {
					time.Sleep(change / 2)
					f.mu.Lock()
					f.dump = d
					f.mu.Unlock()
				}
			}()
		case line == "gpu":
			swaps++ // frames never stop
			return fmt.Sprintf("swaps=%d", swaps)
		case line == "vsync":
			return "delivered=1"
		}
		return ""
	}
	start := time.Now()
	if _, err := sh.Shell("input tap 10 10"); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took < change+actionQuiet-2*launchPoll || took >= actionSettleMax {
		t.Errorf("tap returned after %s, want once the tree stays the same for %s", took, actionQuiet)
	}
}
