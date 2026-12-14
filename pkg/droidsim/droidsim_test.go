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

	"github.com/devicelab-dev/maestro-runner/pkg/droidsim"
	uia2 "github.com/devicelab-dev/maestro-runner/pkg/driver/uiautomator2"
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

func TestToUIAutomatorXMLParses(t *testing.T) {
	d := loadDump(t, "dump_login.json")
	xmlData, err := droidsim.ToUIAutomatorXML(d)
	if err != nil {
		t.Fatal(err)
	}
	elems, err := uia2.ParsePageSource(string(xmlData))
	if err != nil {
		t.Fatalf("ParsePageSource: %v\n%s", err, xmlData)
	}
	byText := map[string]*uia2.ParsedElement{}
	for _, e := range elems {
		if e.Text != "" {
			byText[e.Text] = e
		}
		if strings.Contains(e.ClassName, "ViewStub") || strings.Contains(e.ClassName, "EdgeToEdge") {
			t.Errorf("invisible node %s was kept", e.ClassName)
		}
		if !e.Displayed {
			t.Errorf("node %s not displayed", e.ClassName)
		}
	}
	demo := byText["Demo mode"]
	if demo == nil {
		t.Fatal(`"Demo mode" not in the page source`)
	}
	if got := demo.Bounds; got.X != 466 || got.Y != 2109 || got.Width != 227 || got.Height != 49 {
		t.Errorf("Demo mode bounds = %+v", got)
	}
	click := uia2.GetClickableElement(demo)
	if !click.Clickable || click.Bounds.Y != 2060 {
		t.Errorf("clickable parent of Demo mode = %+v", click)
	}
	// "Sign in" sits in a disabled button: the text node inherits it.
	if signIn := byText["Sign in"]; signIn == nil || signIn.Enabled {
		t.Errorf("Sign in should be present and disabled: %+v", signIn)
	}
	// Compose content description.
	found := false
	for _, e := range elems {
		if e.ContentDesc == "Show password" {
			found = true
		}
	}
	if !found {
		t.Error(`content-desc "Show password" missing`)
	}
	// Selector matching through the shared filters.
	if got := uia2.FilterBySelector(elems, flow.Selector{Text: "BestGym"}); len(got) != 1 {
		t.Errorf("text BestGym matched %d", len(got))
	}
	if sc := uia2.FindLargestScrollable(elems); sc == nil || sc.Bounds.Height != 2060 {
		t.Errorf("largest scrollable = %+v", sc)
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

func TestFocusedNode(t *testing.T) {
	d := loadDump(t, "dump_login.json")
	if n := d.FocusedNode(); n != nil {
		t.Errorf("nothing focused in fixture, got %+v", n)
	}
	d.Windows[0].Root.Children[0].Children[1].Focused = true
	if n := d.FocusedNode(); n == nil {
		t.Error("focused node not found")
	}
	if !d.WindowsDrawn() {
		t.Error("fixture window is drawn")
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
	dump, _ := os.ReadFile(filepath.Join("testdata", "dump_login.json"))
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
	if got := droidsim.InstanceFor(sh, "127.0.0.1:5586"); got != "forced" {
		t.Errorf("env → %q", got)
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
