package cli

import (
	"runtime"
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
	if runtime.GOOS == "windows" {
		t.Skip("droidsim does not run on Windows; the instance lock is a no-op there")
	}
	t.Setenv("APKSIM_RUN_DIR", t.TempDir())
	if err := claimInstance("127.0.0.1:5586", "inst"); err != nil {
		t.Fatal(err)
	}
	if err := claimInstance("127.0.0.1:5586", "inst"); err != nil {
		t.Errorf("re-claim by the same process: %v", err)
	}
	releaseDroidsimInstance("inst")

	// Another holder of the flock (a separate open file description, as
	// another process would have) blocks the claim until it lets go.
	other, err := lockInstanceFile(droidsimOwnerFile("inst"))
	if err != nil {
		t.Fatal(err)
	}
	if err := claimInstance("127.0.0.1:5586", "inst"); err == nil || !strings.Contains(err.Error(), "already in use") {
		t.Errorf("claim of a held instance: %v", err)
	}
	_ = other.Close() // as when the other runner exits or dies
	if err := claimInstance("127.0.0.1:5586", "inst"); err != nil {
		t.Errorf("claim after the holder went away: %v", err)
	}
	releaseDroidsimInstance("inst")
}
