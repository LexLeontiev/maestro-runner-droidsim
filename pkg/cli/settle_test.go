package cli

import (
	"testing"

	"github.com/urfave/cli/v2"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
)

// Device commands (hierarchy, screenshot) build their RunConfig without the
// test command's flags: SettleMode comes from MAESTRO_SETTLE_MODE, else auto
// (a bad value warns and also means auto).
func TestBuildDeviceRunConfigSettleMode(t *testing.T) {
	tests := []struct {
		env     string
		want    core.SettleMode
		wantErr bool
	}{
		{"", core.SettleAuto, false},
		{"maestro", core.SettleMaestro, false},
		{"fast", core.SettleFast, false},
		{"sometimes", core.SettleAuto, false}, // warns, falls back to auto
	}
	for _, tt := range tests {
		t.Setenv("MAESTRO_SETTLE_MODE", tt.env)
		var got core.SettleMode
		app := &cli.App{Flags: GlobalFlags, Action: func(c *cli.Context) error {
			cfg, err := buildDeviceRunConfig(c)
			if err != nil {
				return err
			}
			got = cfg.SettleMode
			return nil
		}}
		err := app.Run([]string{"maestro-runner"})
		if (err != nil) != tt.wantErr || got != tt.want {
			t.Errorf("MAESTRO_SETTLE_MODE=%q: SettleMode %q, err %v; want %q, err=%v", tt.env, got, err, tt.want, tt.wantErr)
		}
	}
}
