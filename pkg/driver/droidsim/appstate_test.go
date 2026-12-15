package droidsim

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/appstate"
)

const statePkg = "dev.maestrorunner.sample"

func newTestAppState(t *testing.T) (*AppState, *[]string) {
	t.Helper()
	inst := t.TempDir()
	apk := filepath.Join(inst, "data", "app", statePkg+"-1", "base.apk")
	mustWrite(t, apk, "apk-v1")
	mustWrite(t, filepath.Join(inst, "launcher.conf"),
		"var.H = /Users/u/.android/cli/packs/1.1.17205650/apksim/lib/apksim/host\n")
	var log []string
	a := &AppState{
		Store:       &appstate.Store{Root: t.TempDir(), Clone: appstate.CloneTree},
		InstanceDir: inst,
		Stop: func(appID string) error {
			log = append(log, "stop "+appID)
			return nil
		},
		APK: func(appID string) ([]appstate.APKFile, error) {
			log = append(log, "pm path "+appID)
			if appID != statePkg {
				return nil, errors.New(appID + " is not installed")
			}
			return []appstate.APKFile{{Host: apk, Device: "/data/app/" + statePkg + "-1/base.apk"}}, nil
		},
		Invalidate: func() { log = append(log, "invalidate") },
	}
	return a, &log
}

func mustWrite(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAppStateSaveRestore(t *testing.T) {
	a, log := newTestAppState(t)
	prefs := filepath.Join(a.InstanceDir, "data", "data", statePkg, "shared_prefs", "login.xml")
	mustWrite(t, prefs, "alice")

	msg, err := a.Save(statePkg, "logged_in")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg, `Saved app state "logged_in"`) || !strings.Contains(msg, "(1 folders)") {
		t.Fatalf("msg = %q", msg)
	}
	m, err := a.Store.Load(statePkg, "logged_in")
	if err != nil {
		t.Fatal(err)
	}
	if m.DroidsimVersion != "1.1.17205650" || m.APK.Path != "/data/app/"+statePkg+"-1/base.apk" || m.APK.SHA256 == "" {
		t.Fatalf("manifest = %+v", m)
	}

	mustWrite(t, prefs, "logged out")
	if _, err := a.Restore(statePkg, "logged_in"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(prefs)
	if err != nil || string(b) != "alice" {
		t.Fatalf("prefs = %q, %v", b, err)
	}
	p := "pm path " + statePkg
	want := p + "|stop " + statePkg + "|" + p + "|stop " + statePkg + "|invalidate"
	if got := strings.Join(*log, "|"); got != want {
		t.Fatalf("log = %q, want %q", got, want)
	}
}

func TestAppStateRestoreFailures(t *testing.T) {
	for _, tc := range []struct {
		name    string
		setup   func(t *testing.T, a *AppState)
		appID   string
		snap    string
		want    string
		stopped bool
	}{
		{name: "no snapshot", appID: statePkg, snap: "nope", want: "run saveAppState: nope first"},
		{name: "not installed", appID: "com.other", snap: "s", want: "no app state"},
		{
			name: "rebuilt apk", appID: statePkg, snap: "s", want: "different APK build",
			setup: func(t *testing.T, a *AppState) {
				files, _ := a.APK(statePkg)
				mustWrite(t, files[0].Host, "apk-v2-longer")
			},
			stopped: true,
		},
		{
			name: "stop fails", appID: statePkg, snap: "s", want: "stop " + statePkg + ": stuck",
			setup: func(t *testing.T, a *AppState) {
				a.Stop = func(string) error { return errors.New("stuck") }
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, log := newTestAppState(t)
			prefs := filepath.Join(a.InstanceDir, "data", "data", statePkg, "p")
			mustWrite(t, prefs, "saved")
			if _, err := a.Save(statePkg, "s"); err != nil {
				t.Fatal(err)
			}
			mustWrite(t, prefs, "current")
			*log = nil
			if tc.setup != nil {
				tc.setup(t, a)
			}
			_, err := a.Restore(tc.appID, tc.snap)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if b, _ := os.ReadFile(prefs); string(b) != "current" {
				t.Fatalf("a failed restore changed the data: %q", b)
			}
			if stopped := strings.Contains(strings.Join(*log, "|"), "stop "); stopped != tc.stopped {
				t.Fatalf("log = %q", *log)
			}
		})
	}
}

func TestAPKPaths(t *testing.T) {
	for _, tc := range []struct{ out, want string }{
		{"package:/data/app/x-1/base.apk\n", "/data/app/x-1/base.apk"},
		{"package:/data/app/x-1/base.apk\npackage:/data/app/x-1/split_a.apk\n", "/data/app/x-1/base.apk|/data/app/x-1/split_a.apk"},
		{"", ""},
	} {
		if got := strings.Join(apkPaths(tc.out), "|"); got != tc.want {
			t.Errorf("apkPaths(%q) = %q, want %q", tc.out, got, tc.want)
		}
	}
}

func TestAppStateBadNamesStopNothing(t *testing.T) {
	for _, tc := range []struct{ appID, name string }{
		{statePkg, "../x"},
		{"../etc", "s"},
		{"a;rm", "s"},
	} {
		a, log := newTestAppState(t)
		if _, err := a.Save(tc.appID, tc.name); err == nil || !strings.Contains(err.Error(), "invalid") {
			t.Fatalf("save %q %q: err = %v", tc.appID, tc.name, err)
		}
		if _, err := a.Restore(tc.appID, tc.name); err == nil || !strings.Contains(err.Error(), "invalid") {
			t.Fatalf("restore %q %q: err = %v", tc.appID, tc.name, err)
		}
		if len(*log) > 0 {
			t.Fatalf("ran %q before checking the names", *log)
		}
	}
}

// Stopping an app that is not the running one returns at once: the socket
// belongs to the other app, so waiting for it to go would time out.
func TestAppStateStopOtherAppRunning(t *testing.T) {
	c, f, _ := newTestClient(t)
	a := NewAppState(c)
	done := make(chan error, 1)
	go func() { done <- a.Stop("com.other") }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Stop waited on another app's socket")
	}
	for _, l := range f.sent() {
		if strings.HasPrefix(l, "am force-stop") {
			t.Fatalf("stopped the running app: %q", f.sent())
		}
	}
	// The running app itself is stopped.
	if err := a.Stop("dev.maestrorunner.sample"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.sent(), "|"); !strings.Contains(got, "am force-stop dev.maestrorunner.sample") {
		t.Fatalf("sent = %q", got)
	}
}

func TestAppStateDriverImplementsCapability(t *testing.T) {
	var _ appstate.Driver = (*AppStateDriver)(nil)
	if v := droidsimVersion(t.TempDir()); v != "" {
		t.Fatalf("no launcher.conf: version %q", v)
	}
}
