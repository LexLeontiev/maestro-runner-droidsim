package cli

import "testing"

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
