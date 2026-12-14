package cli

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestResolveDroidsimDriver(t *testing.T) {
	cases := []struct {
		requested, def string
		droidsim       bool
		want           string
		wantErr        bool
	}{
		{"", "devicelab", true, "droidsim", false},
		{"droidsim", "droidsim", true, "droidsim", false},
		{"devicelab", "devicelab", true, "", true},
		{"uiautomator2", "uiautomator2", true, "", true},
		{"", "devicelab", false, "devicelab", false},
		{"uiautomator2", "uiautomator2", false, "uiautomator2", false},
		{"droidsim", "droidsim", false, "", true},
	}
	for _, c := range cases {
		got, err := resolveDroidsimDriver(c.requested, c.def, c.droidsim)
		if (err != nil) != c.wantErr || got != c.want {
			t.Errorf("resolveDroidsimDriver(%q, %q, %v) = %q, %v", c.requested, c.def, c.droidsim, got, err)
		}
	}
}

func TestClaimDroidsimInstance(t *testing.T) {
	t.Setenv("APKSIM_RUN_DIR", t.TempDir())
	if err := claimInstance("127.0.0.1:5586", "inst"); err != nil {
		t.Fatal(err)
	}
	if err := claimInstance("127.0.0.1:5586", "inst"); err != nil {
		t.Errorf("re-claim by the same process: %v", err)
	}
	path := droidsimOwnerFile("inst")
	// Another live process owns it: the parent of this test is alive.
	if err := os.WriteFile(path, []byte(strconv.Itoa(os.Getppid())), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := claimInstance("127.0.0.1:5586", "inst"); err == nil || !strings.Contains(err.Error(), "already in use") {
		t.Errorf("claim of a live owner's instance: %v", err)
	}
	// A dead owner's file is taken over.
	if err := os.WriteFile(path, []byte("999999"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := claimInstance("127.0.0.1:5586", "inst"); err != nil {
		t.Errorf("stale claim not taken over: %v", err)
	}
	releaseDroidsimInstance("inst")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("release left %s", path)
	}
}
