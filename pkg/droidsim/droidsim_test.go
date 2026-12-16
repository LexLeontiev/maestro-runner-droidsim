package droidsim_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	uia2 "github.com/devicelab-dev/maestro-runner/pkg/driver/uiautomator2"
	"github.com/devicelab-dev/maestro-runner/pkg/droidsim"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
)

func loadDump(t *testing.T, name string) *droidsim.ViewDump {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	d, err := droidsim.ParseViewDump(data)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// pageSource converts a fixture (captured from testapps/android) and parses
// it with the uiautomator2 page-source parser.
func pageSource(t *testing.T, name string) []*uia2.ParsedElement {
	t.Helper()
	xmlData, err := droidsim.ToUIAutomatorXML(loadDump(t, name))
	if err != nil {
		t.Fatal(err)
	}
	elems, err := uia2.ParsePageSource(string(xmlData))
	if err != nil {
		t.Fatalf("ParsePageSource: %v\n%s", err, xmlData)
	}
	for _, e := range elems {
		if strings.Contains(e.ClassName, "ViewStub") {
			t.Errorf("%s: invisible node %s was kept", name, e.ClassName)
		}
		if !e.Displayed {
			t.Errorf("%s: node %s not displayed", name, e.ClassName)
		}
	}
	return elems
}

func one(t *testing.T, elems []*uia2.ParsedElement, sel flow.Selector) *uia2.ParsedElement {
	t.Helper()
	got := uia2.FilterBySelector(elems, sel)
	if len(got) != 1 {
		t.Fatalf("%+v matched %d elements", sel, len(got))
	}
	return got[0]
}

func TestFixtureHomeTestTagsAsIDs(t *testing.T) {
	elems := pageSource(t, "dump_home.json")
	one(t, elems, flow.Selector{Text: "Sample Home"})
	nav := one(t, elems, flow.Selector{ID: "nav_form"})
	if !nav.Clickable || nav.Bounds.Y != 306 || nav.Bounds.Height != 126 {
		t.Errorf("nav_form = %+v", nav)
	}
	// The button label is an unmerged child; a tap goes to the clickable parent.
	label := one(t, elems, flow.Selector{Text: "Form"})
	if click := uia2.GetClickableElement(label); click.ResourceID != "nav_form" {
		t.Errorf("clickable parent of Form = %+v", click)
	}
	if got := uia2.FilterBySelector(elems, flow.Selector{ID: "content"}); len(got) != 1 {
		t.Errorf("android:id/content matched %d", len(got))
	}
}

func TestFixtureFormCheckedAndFocus(t *testing.T) {
	elems := pageSource(t, "dump_form.json")
	if cb := one(t, elems, flow.Selector{ID: "agree_checkbox"}); !cb.Checked {
		t.Errorf("agree_checkbox should be checked: %+v", cb)
	}
	if sw := one(t, elems, flow.Selector{ID: "notify_switch"}); sw.Checked {
		t.Errorf("notify_switch should be unchecked: %+v", sw)
	}
	name := one(t, elems, flow.Selector{ID: "name_field"})
	if name.Text != "Ada" || !name.Focused {
		t.Errorf("name_field = %+v", name)
	}
	d := loadDump(t, "dump_form.json")
	if n := d.FocusedNode(); n == nil || droidsim.Str(n.ID) != "name_field" {
		t.Errorf("FocusedNode = %+v", n)
	}
	if !d.WindowsDrawn() {
		t.Error("fixture window is drawn")
	}
}

func TestFixtureListClippedToDisplay(t *testing.T) {
	elems := pageSource(t, "dump_list.json")
	one(t, elems, flow.Selector{ID: "long_list"})
	one(t, elems, flow.Selector{Text: "Item 11"})
	if got := uia2.FilterBySelector(elems, flow.Selector{Text: "Item 1"}); len(got) != 0 {
		t.Errorf("Item 1 is scrolled off, matched %d", len(got))
	}
	for _, e := range elems {
		if e.Bounds.Y+e.Bounds.Height > 2400 {
			t.Errorf("%q extends below the display: %+v", e.Text, e.Bounds)
		}
	}
}

func TestFixtureDialogTopWindowFirst(t *testing.T) {
	elems := pageSource(t, "dump_dialog.json")
	var order []string
	for _, e := range elems {
		if e.Text == "Confirm action" || e.Text == "Dialog Screen" {
			order = append(order, e.Text)
		}
	}
	if strings.Join(order, "|") != "Confirm action|Dialog Screen" {
		t.Errorf("order = %q, want the dialog window first", order)
	}
	ok := one(t, elems, flow.Selector{Text: "OK"})
	if ok.Bounds.X < 172 || ok.Bounds.X > 907 || ok.Bounds.Y < 953 || ok.Bounds.Y > 1447 {
		t.Errorf("OK is not inside the dialog frame: %+v", ok.Bounds)
	}
	if click := uia2.GetClickableElement(ok); !click.Clickable {
		t.Errorf("OK has no clickable parent: %+v", click)
	}
}

func TestFixtureLegacyHidesActivityBelow(t *testing.T) {
	elems := pageSource(t, "dump_legacy.json")
	in := one(t, elems, flow.Selector{ID: "legacy_input"})
	if in.ResourceID != "dev.maestrorunner.sample:id/legacy_input" {
		t.Errorf("legacy_input = %+v", in)
	}
	one(t, elems, flow.Selector{Text: "Legacy Go"})
	if got := uia2.FilterBySelector(elems, flow.Selector{Text: "Sample Home"}); len(got) != 0 {
		t.Errorf("the activity under LegacyActivity leaked into the source: %d", len(got))
	}
}

func TestToUIAutomatorXMLWindowsTopFirstAndIDs(t *testing.T) {
	str := func(s string) *string { return &s }
	f := false
	d := &droidsim.ViewDump{
		Display: droidsim.Display{Width: 100, Height: 200},
		Windows: []droidsim.Window{
			{Title: "a.b/.Main", Root: &droidsim.Node{Class: "android.widget.FrameLayout", Bounds: []int{0, 0, 100, 200},
				Children: []*droidsim.Node{
					{Class: "android.widget.TextView", Text: str("under"), Bounds: []int{0, 0, 50, 50}, ResourceID: str("a.b:id/title")},
					{Class: "android.widget.TextView", Text: str("hidden"), Bounds: []int{0, 0, 50, 50}, Visibility: "INVISIBLE"},
					{Class: "android.widget.TextView", Text: str("gone"), Bounds: []int{0, 0, 50, 50}, Shown: &f},
				}}},
			{Title: "a.b/.Main", Root: &droidsim.Node{Class: "android.widget.FrameLayout", Bounds: []int{10, 50, 90, 150},
				Children: []*droidsim.Node{
					{Class: "android.view.View", Virtual: true, Text: str("dialog <&> \"ok\""), Bounds: []int{10, 50, 90, 80}, TestTag: str("confirm")},
				}}},
		},
	}
	x, err := droidsim.ToUIAutomatorXML(d)
	if err != nil {
		t.Fatal(err)
	}
	elems, err := uia2.ParsePageSource(string(x))
	if err != nil {
		t.Fatal(err)
	}
	var texts, ids []string
	for _, e := range elems {
		if e.Text != "" {
			texts = append(texts, e.Text)
		}
		if e.ResourceID != "" {
			ids = append(ids, e.ResourceID)
		}
	}
	if strings.Join(texts, "|") != `dialog <&> "ok"|under` {
		t.Errorf("texts = %q (want top window first, hidden nodes dropped)", texts)
	}
	if strings.Join(ids, "|") != "confirm|a.b:id/title" {
		t.Errorf("ids = %q", ids)
	}
	if got := uia2.FilterBySelector(elems, flow.Selector{ID: "title"}); len(got) != 1 {
		t.Errorf("id title matched %d", len(got))
	}
}

// fakeServer answers control-socket commands like droidsim.
type fakeServer struct {
	path  string
	ln    net.Listener
	mu    sync.Mutex
	lines []string
	reply func(line string) string
}

func newFakeServer(t *testing.T, reply func(string) string) *fakeServer {
	t.Helper()
	dir, err := os.MkdirTemp("", "dsim")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	p := filepath.Join(dir, "control.sock")
	ln, err := net.Listen("unix", p)
	if err != nil {
		t.Fatal(err)
	}
	s := &fakeServer{path: p, ln: ln, reply: reply}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				line, _ := bufio.NewReader(c).ReadString('\n')
				line = strings.TrimRight(line, "\n")
				s.mu.Lock()
				s.lines = append(s.lines, line)
				s.mu.Unlock()
				_, _ = io.WriteString(c, s.reply(line))
			}(c)
		}
	}()
	return s
}

func ok(payload string) string { return fmt.Sprintf("OK %d\n%s", len(payload), payload) }

func TestClientCommands(t *testing.T) {
	dump, _ := os.ReadFile(filepath.Join("testdata", "dump_home.json"))
	srv := newFakeServer(t, func(line string) string {
		switch {
		case line == "dump-views":
			return ok(string(dump))
		case line == "display":
			return ok(`{"width":1080,"height":2400,"rotation":0,"densityDpi":420}`)
		case line == "screenshot":
			return ok("\x89PNG\r\n\x1a\nxx")
		case strings.HasPrefix(line, "input key FOO"):
			return "ERR input: unknown key: FOO\n"
		default:
			return ok("done")
		}
	})
	c := droidsim.NewClientAt(srv.path)
	ctx := context.Background()
	if !c.Available() {
		t.Fatal("fake socket should be available")
	}
	d, err := c.DumpViews(ctx)
	if err != nil || len(d.Windows) != 1 {
		t.Fatalf("DumpViews: %v %+v", err, d)
	}
	disp, err := c.Display(ctx)
	if err != nil || disp.Width != 1080 {
		t.Fatalf("Display: %v %+v", err, disp)
	}
	if png, err := c.Screenshot(ctx); err != nil || len(png) != 10 {
		t.Fatalf("Screenshot: %v %d", err, len(png))
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(c.Tap(ctx, 1, 2))
	must(c.Swipe(ctx, 1, 2, 3, 4, 300))
	must(c.Text(ctx, `say "hi"`))
	must(c.Rotate(ctx, 90))
	must(c.ForceStop(ctx, "a.b"))
	must(c.SetLocation(ctx, 52.5, 13.25))
	err = c.Key(ctx, "FOO")
	var ce *droidsim.CmdError
	if !errors.As(err, &ce) || !strings.Contains(ce.Msg, "unknown key") {
		t.Errorf("ERR reply → %v", err)
	}
	if err := c.Rotate(ctx, 45); err == nil {
		t.Error("rotate 45 should be refused")
	}
	srv.mu.Lock()
	got := strings.Join(srv.lines, "\n")
	srv.mu.Unlock()
	for _, want := range []string{"input tap 1 2", "input swipe 1 2 3 4 300", `input text "say \"hi\""`,
		"rotate 90", "am force-stop a.b", "location set 52.5 13.25", "input key FOO"} {
		if !strings.Contains(got, want) {
			t.Errorf("command %q not sent; got:\n%s", want, got)
		}
	}
}

func TestClientNotRunningAndTimeout(t *testing.T) {
	c := droidsim.NewClientAt(filepath.Join(t.TempDir(), "missing.sock"))
	if c.Available() {
		t.Error("missing socket reported available")
	}
	if _, err := c.Cmd(context.Background(), "display"); !errors.Is(err, droidsim.ErrNotRunning) {
		t.Errorf("missing socket → %v", err)
	}
	if err := c.ForceStop(context.Background(), "a.b"); err != nil {
		t.Errorf("force-stop with nothing running should succeed: %v", err)
	}

	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	srv := newFakeServer(t, func(string) string { <-block; return ok("") })
	c = droidsim.NewClientAt(srv.path)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := c.Cmd(ctx, "dump-views"); err == nil {
		t.Error("hung server should time out")
	}
	if time.Since(start) > 2*time.Second {
		t.Error("ctx deadline not honoured")
	}
}

func TestInstanceFor(t *testing.T) {
	t.Setenv(droidsim.EnvInstance, "")
	sh := shellFunc(func(cmd string) (string, error) {
		if cmd == "getprop ro.droidsim.instance" {
			return "my-inst\n", nil
		}
		return "", nil
	})
	if got := droidsim.InstanceFor(sh, "127.0.0.1:5586"); got != "my-inst" {
		t.Errorf("prop → %q", got)
	}
	empty := shellFunc(func(string) (string, error) { return "\n", nil })
	if got := droidsim.InstanceFor(empty, "127.0.0.1:5586"); got != "droidsim-5586" {
		t.Errorf("fallback → %q", got)
	}
	t.Setenv(droidsim.EnvInstance, "forced")
	if got := droidsim.InstanceFor(empty, "127.0.0.1:5586"); got != "forced" {
		t.Errorf("env → %q", got)
	}
	// The device's own property wins over the env (two droidsims in parallel).
	if got := droidsim.InstanceFor(sh, "127.0.0.1:5586"); got != "my-inst" {
		t.Errorf("prop over env → %q", got)
	}
}

type shellFunc func(string) (string, error)

func (f shellFunc) Shell(cmd string) (string, error) { return f(cmd) }

func TestLauncherActivity(t *testing.T) {
	apk := filepath.Join("..", "..", "drivers", "android", "settings_apk-debug.apk")
	if _, err := os.Stat(apk); err != nil {
		t.Skip("bundled settings APK not present")
	}
	got, err := droidsim.LauncherActivity(apk)
	if err != nil {
		t.Fatal(err)
	}
	if got != "io.appium.settings/io.appium.settings.Settings" {
		t.Errorf("launcher = %q", got)
	}
	if _, err := droidsim.LauncherActivity(filepath.Join("..", "..", "drivers", "android", "appium-uiautomator2-server-v9.11.1.apk")); err == nil {
		t.Error("an APK without a launcher should error")
	}
	if _, err := droidsim.LauncherFromManifest([]byte("not xml")); err == nil {
		t.Error("garbage manifest should error")
	}
}

func TestRunningPackagesAndStaleSocket(t *testing.T) {
	srv := newFakeServer(t, func(line string) string {
		if line == "windows" {
			return ok(`{"windows":[{"title":"a.b/a.b.Main","activity":"a.b/.Main"},{"title":"a.b/a.b.Main","activity":"a.b/.Main"}]}`)
		}
		return ok("")
	})
	c := droidsim.NewClientAt(srv.path)
	ctx := context.Background()
	if pkgs, err := c.RunningPackages(ctx); err != nil || strings.Join(pkgs, ",") != "a.b" {
		t.Errorf("RunningPackages = %v %v", pkgs, err)
	}
	if !c.IsRunning(ctx, "a.b") || c.IsRunning(ctx, "c.d") {
		t.Error("IsRunning should match the windows' package only")
	}
	if err := c.ForceStop(ctx, "c.d"); err != nil {
		t.Fatal(err)
	}
	srv.mu.Lock()
	for _, l := range srv.lines {
		if strings.HasPrefix(l, "am force-stop") {
			t.Errorf("force-stop of another package was sent: %q", l)
		}
	}
	srv.mu.Unlock()

	// A socket file nobody listens on (the app crashed hard) is not running.
	dir, err := os.MkdirTemp("", "dss")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	p := filepath.Join(dir, "control.sock")
	ln, err := net.Listen("unix", p)
	if err != nil {
		t.Fatal(err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	ln.Close()
	stale := droidsim.NewClientAt(p)
	if !stale.SocketExists() || stale.IsRunning(ctx, "a.b") {
		t.Error("stale socket should exist on disk but not count as running")
	}
	wctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := stale.WaitGone(wctx, 10*time.Millisecond); err != nil {
		t.Errorf("WaitGone on a stale socket: %v", err)
	}
}

// A View-based ScrollView under a toolbar (hand-made fixture): rows are
// clipped to the scroller, so a row half under the toolbar reports only its
// visible part (and is tapped there), and a row scrolled out is left out.
func TestFixtureScrolledChildClippedByScroller(t *testing.T) {
	elems := pageSource(t, "dump_scrolled.json")
	if got := uia2.FilterBySelector(elems, flow.Selector{ID: "row_gone"}); len(got) != 0 {
		t.Errorf("row scrolled out entirely matched %d", len(got))
	}
	partial := one(t, elems, flow.Selector{ID: "row_partial"})
	if partial.Bounds.Y != 200 || partial.Bounds.Height != 200 {
		t.Errorf("row_partial bounds = %+v, want y=200 h=200 (clipped under the toolbar)", partial.Bounds)
	}
	if cy := partial.Bounds.Y + partial.Bounds.Height/2; cy < 200 {
		t.Errorf("tap centre %d lands on the toolbar", cy)
	}
	if mid := one(t, elems, flow.Selector{ID: "row_middle"}); mid.Bounds.Y != 500 || mid.Bounds.Height != 200 {
		t.Errorf("row_middle bounds = %+v, want unchanged", mid.Bounds)
	}
	if bottom := one(t, elems, flow.Selector{ID: "row_bottom"}); bottom.Bounds.Y+bottom.Bounds.Height != 2400 {
		t.Errorf("row_bottom bounds = %+v, want clipped at 2400", bottom.Bounds)
	}
	one(t, elems, flow.Selector{Text: "Scrolled Screen"})
}

func TestClientRefusesOversizedReply(t *testing.T) {
	srv := newFakeServer(t, func(string) string { return "OK 68719476736\nxx" })
	c := droidsim.NewClientAt(srv.path)
	if _, err := c.Cmd(context.Background(), "dump-views"); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Errorf("64 GiB reply length → %v, want a refusal", err)
	}
}

// testdata/windows_sample.json is a real `windows` reply captured from a
// live droidsim with the sample app in front: it has a `windows` array with
// title and activity, so IsRunning tells packages apart.
func TestRunningPackagesFromRealWindowsReply(t *testing.T) {
	reply, err := os.ReadFile(filepath.Join("testdata", "windows_sample.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := newFakeServer(t, func(line string) string {
		if line == "windows" {
			return ok(string(reply))
		}
		return ok("")
	})
	c := droidsim.NewClientAt(srv.path)
	ctx := context.Background()
	if pkgs, err := c.RunningPackages(ctx); err != nil || strings.Join(pkgs, ",") != "dev.maestrorunner.sample" {
		t.Errorf("RunningPackages = %v %v", pkgs, err)
	}
	if !c.IsRunning(ctx, "dev.maestrorunner.sample") {
		t.Error("the sample app runs")
	}
	if c.IsRunning(ctx, "com.other.app") {
		t.Error("another package must not count as running")
	}
}

func TestInputFocus(t *testing.T) {
	field := &droidsim.Node{Class: "androidx.appcompat.widget.AppCompatEditText", Focused: true}
	focusedRoot := &droidsim.Node{Class: "android.widget.FrameLayout", Focused: true}
	for _, tc := range []struct {
		name    string
		windows []droidsim.Window
		editor  bool
	}{
		{"no window has focus", []droidsim.Window{{Root: &droidsim.Node{Children: []*droidsim.Node{field}}}}, false},
		{"field in the focused window", []droidsim.Window{
			{HasWindowFocus: false, Root: focusedRoot},
			{HasWindowFocus: true, Root: &droidsim.Node{Children: []*droidsim.Node{field}}},
		}, true},
		{"field in a window without focus", []droidsim.Window{
			{HasWindowFocus: true, Root: focusedRoot},
			{HasWindowFocus: false, Root: &droidsim.Node{Children: []*droidsim.Node{field}}},
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &droidsim.ViewDump{Windows: tc.windows}
			if got := d.InputFocus().IsEditor(); got != tc.editor {
				t.Errorf("InputFocus().IsEditor() = %v, want %v", got, tc.editor)
			}
		})
	}
}
