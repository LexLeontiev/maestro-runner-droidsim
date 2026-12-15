package executor

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
	"github.com/devicelab-dev/maestro-runner/pkg/report"
)

// stateDriver is a mockDriver with the app-state capability.
type stateDriver struct {
	mockDriver
	calls []string
	err   error
}

func (d *stateDriver) SaveAppState(appID, name string) (string, error) {
	d.calls = append(d.calls, "save "+appID+" "+name)
	return "saved", d.err
}

func (d *stateDriver) RestoreAppState(appID, name string) (string, error) {
	d.calls = append(d.calls, "restore "+appID+" "+name)
	return "restored", d.err
}

// wrapper is a driver wrapper (as FlutterDriver) around another driver.
type wrapper struct {
	core.Driver
}

func (w wrapper) Inner() core.Driver { return w.Driver }

func TestAppStateSteps(t *testing.T) {
	const yaml = `appId: ${APP}
---
- saveAppState: ${NAME}
- restoreAppState:
    name: other
    appId: com.override
- runFlow:
    commands:
      - restoreAppState: nested
`
	for _, tc := range []struct {
		name      string
		driver    func(*stateDriver) core.Driver
		failWith  error
		wantErr   string
		wantCalls []string
	}{
		{
			name:      "droidsim driver",
			driver:    func(d *stateDriver) core.Driver { return d },
			wantCalls: []string{"save com.app logged_in", "restore com.override other", "restore com.app nested"},
		},
		{
			name:      "wrapped",
			driver:    func(d *stateDriver) core.Driver { return wrapper{d} },
			wantCalls: []string{"save com.app logged_in", "restore com.override other", "restore com.app nested"},
		},
		{
			name:    "other drivers",
			driver:  func(d *stateDriver) core.Driver { return &d.mockDriver },
			wantErr: "saveAppState/restoreAppState are experimental and droidsim-only",
		},
		{
			name:      "driver error",
			driver:    func(d *stateDriver) core.Driver { return d },
			failWith:  errors.New("boom"),
			wantErr:   "boom",
			wantCalls: []string{"save com.app logged_in"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := flow.Parse([]byte(yaml), "flow.yaml")
			if err != nil {
				t.Fatal(err)
			}
			sd := &stateDriver{err: tc.failWith}
			runner := New(tc.driver(sd), RunnerConfig{
				OutputDir: t.TempDir(),
				Artifacts: ArtifactNever,
				Device:    report.Device{ID: "test", Platform: "android"},
				Env:       map[string]string{"APP": "com.app", "NAME": "logged_in"},
			})
			result, err := runner.Run(context.Background(), []flow.Flow{*f})
			if err != nil {
				t.Fatal(err)
			}
			fr := result.FlowResults[0]
			if tc.wantErr == "" {
				if result.Status != report.StatusPassed {
					t.Fatalf("status = %s: %s", result.Status, fr.Error)
				}
			} else if result.Status != report.StatusFailed || !strings.Contains(fr.Error, tc.wantErr) {
				t.Fatalf("status = %s, error %q, want %q", result.Status, fr.Error, tc.wantErr)
			}
			if strings.Join(sd.calls, "|") != strings.Join(tc.wantCalls, "|") {
				t.Fatalf("calls = %q, want %q", sd.calls, tc.wantCalls)
			}
		})
	}
}

func TestRunAppStateNeedsAppID(t *testing.T) {
	r := runAppState(&stateDriver{}, true, "", "x")
	if r.Success || !strings.Contains(r.Message, "need an appId") {
		t.Fatalf("result = %+v", r)
	}
}
