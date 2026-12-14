package executor

import (
	"context"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
	"github.com/devicelab-dev/maestro-runner/pkg/report"
)

func TestFlowEligible(t *testing.T) {
	tests := []struct {
		name   string
		tags   []string
		kind   string
		extra  []string
		ok     bool
		reason string
	}{
		{"untagged on droidsim", nil, DeviceKindDroidsim, nil, true, ""},
		{"untagged on emulator", []string{"smoke"}, DeviceKindEmulator, nil, true, ""},
		{"emulator-only on droidsim", []string{"emulator-only"}, DeviceKindDroidsim, nil, false, "needs emulator (tag emulator-only)"},
		{"emulator-only on emulator", []string{"emulator-only"}, DeviceKindEmulator, nil, true, ""},
		{"case-insensitive tag", []string{"Emulator-Only"}, DeviceKindDroidsim, nil, false, "needs emulator (tag Emulator-Only)"},
		{"droidsim-only on emulator", []string{"droidsim-only"}, DeviceKindEmulator, nil, false, "needs droidsim (tag droidsim-only)"},
		{"droidsim-only on droidsim", []string{"droidsim-only"}, DeviceKindDroidsim, nil, true, ""},
		{"extra emulator tag on droidsim", []string{"needs-gms"}, DeviceKindDroidsim, []string{"maps", "needs-gms"}, false, "needs emulator (tag needs-gms)"},
		{"extra emulator tag on emulator", []string{"needs-gms"}, DeviceKindEmulator, []string{"needs-gms"}, true, ""},
		{"unclassified device runs everything", []string{"emulator-only"}, "", nil, true, ""},
		{"both tags", []string{"emulator-only", "droidsim-only"}, DeviceKindEmulator, nil, false, "tags emulator-only and droidsim-only exclude every device"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &flow.Flow{Config: flow.Config{Tags: tt.tags}}
			ok, why := FlowEligible(f, tt.kind, tt.extra)
			if ok != tt.ok || why != tt.reason {
				t.Errorf("FlowEligible = %v, %q; want %v, %q", ok, why, tt.ok, tt.reason)
			}
		})
	}
}

func taggedFlow(name string, tags ...string) flow.Flow {
	return flow.Flow{
		SourcePath: name + ".yaml",
		Config:     flow.Config{Name: name, Tags: tags},
		Steps: []flow.Step{
			&flow.LaunchAppStep{BaseStep: flow.BaseStep{StepType: flow.StepLaunchApp}, AppID: name},
		},
	}
}

// targetRecDriver records the appId of every launchApp it runs, which the
// tests use as the flow name.
func targetRecDriver(id string, mu *sync.Mutex, ran map[string][]string) *mockDriver {
	return &mockDriver{
		executeFunc: func(step flow.Step) *core.CommandResult {
			if s, ok := step.(*flow.LaunchAppStep); ok {
				mu.Lock()
				ran[id] = append(ran[id], s.AppID)
				mu.Unlock()
			}
			return &core.CommandResult{Success: true}
		},
		platformFunc: func() *core.PlatformInfo {
			return &core.PlatformInfo{Platform: "android", DeviceID: id, DeviceName: id}
		},
	}
}

func testRunnerConfig(dir string) RunnerConfig {
	return RunnerConfig{
		OutputDir:     dir,
		Artifacts:     ArtifactNever,
		Device:        report.Device{Name: "test", Platform: "android"},
		App:           report.App{ID: "com.test"},
		RunnerVersion: "test",
		DriverName:    "mock",
	}
}

func TestRunner_SkipsIneligibleFlowOnDroidsim(t *testing.T) {
	dir := t.TempDir()
	var mu sync.Mutex
	ran := map[string][]string{}
	cfg := testRunnerConfig(dir)
	cfg.DeviceKind = DeviceKindDroidsim
	cfg.EmulatorTags = []string{"needs-gms"}
	var skippedNames []string
	cfg.OnFlowSkipped = func(name, file, reason string) { skippedNames = append(skippedNames, name+": "+reason) }
	r := New(targetRecDriver("ds", &mu, ran), cfg)

	flows := []flow.Flow{
		taggedFlow("plain"),
		taggedFlow("emu", "emulator-only"),
		taggedFlow("gms", "needs-gms"),
		taggedFlow("ds", "droidsim-only"),
	}
	result, err := r.Run(context.Background(), flows)
	if err != nil {
		t.Fatal(err)
	}
	if result.PassedFlows != 2 || result.SkippedFlows != 2 || result.FailedFlows != 0 {
		t.Errorf("passed/skipped/failed = %d/%d/%d, want 2/2/0", result.PassedFlows, result.SkippedFlows, result.FailedFlows)
	}
	if result.Status != report.StatusPassed {
		t.Errorf("status = %v, want passed", result.Status)
	}
	if got := strings.Join(ran["ds"], ","); got != "plain,ds" {
		t.Errorf("ran %q, want plain,ds", got)
	}
	if len(skippedNames) != 2 || skippedNames[0] != "emu: needs emulator (tag emulator-only)" {
		t.Errorf("OnFlowSkipped got %v", skippedNames)
	}
	if result.FlowResults[1].Error != "not run: needs emulator (tag emulator-only)" {
		t.Errorf("skip error = %q", result.FlowResults[1].Error)
	}

	index, err := report.ReadIndex(filepath.Join(dir, "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	entry := index.Flows[1]
	if entry.Status != report.StatusSkipped || entry.Error == nil || !strings.Contains(*entry.Error, "needs emulator") {
		t.Errorf("report entry = %+v", entry)
	}
	if index.Summary.Skipped != 2 {
		t.Errorf("summary skipped = %d, want 2", index.Summary.Skipped)
	}
}

func TestParallelRunner_MixedPoolRoutesFlowsByKind(t *testing.T) {
	dir := t.TempDir()
	var mu sync.Mutex
	ran := map[string][]string{}
	workers := []DeviceWorker{
		{ID: 0, DeviceID: "ds", Driver: targetRecDriver("ds", &mu, ran), Cleanup: func() {}, DeviceKind: DeviceKindDroidsim},
		{ID: 1, DeviceID: "emu", Driver: targetRecDriver("emu", &mu, ran), Cleanup: func() {}, DeviceKind: DeviceKindEmulator},
	}
	cfg := testRunnerConfig(dir)
	cfg.EmulatorTags = []string{"needs-gms"}
	pr := NewParallelRunner(workers, cfg)

	flows := []flow.Flow{
		taggedFlow("e1", "emulator-only"),
		taggedFlow("e2", "needs-gms"),
		taggedFlow("d1", "droidsim-only"),
		taggedFlow("a1"),
		taggedFlow("a2"),
		taggedFlow("e3", "emulator-only"),
	}
	result, err := pr.Run(context.Background(), flows)
	if err != nil {
		t.Fatal(err)
	}
	if result.PassedFlows != 6 || result.SkippedFlows != 0 {
		t.Errorf("passed/skipped = %d/%d, want 6/0", result.PassedFlows, result.SkippedFlows)
	}
	for _, name := range ran["ds"] {
		if strings.HasPrefix(name, "e") {
			t.Errorf("emulator flow %s ran on droidsim", name)
		}
	}
	for _, name := range ran["emu"] {
		if strings.HasPrefix(name, "d") {
			t.Errorf("droidsim flow %s ran on emulator", name)
		}
	}
	all := append(append([]string{}, ran["ds"]...), ran["emu"]...)
	sort.Strings(all)
	if got := strings.Join(all, ","); got != "a1,a2,d1,e1,e2,e3" {
		t.Errorf("flows run = %s", got)
	}
}

func TestParallelRunner_IneligibleEverywhereIsSkipped(t *testing.T) {
	dir := t.TempDir()
	var mu sync.Mutex
	ran := map[string][]string{}
	workers := []DeviceWorker{
		{ID: 0, DeviceID: "ds1", Driver: targetRecDriver("ds1", &mu, ran), Cleanup: func() {}, DeviceKind: DeviceKindDroidsim},
		{ID: 1, DeviceID: "ds2", Driver: targetRecDriver("ds2", &mu, ran), Cleanup: func() {}, DeviceKind: DeviceKindDroidsim},
	}
	pr := NewParallelRunner(workers, testRunnerConfig(dir))
	flows := []flow.Flow{taggedFlow("a1"), taggedFlow("e1", "emulator-only"), taggedFlow("a2")}
	result, err := pr.Run(context.Background(), flows)
	if err != nil {
		t.Fatal(err)
	}
	if result.PassedFlows != 2 || result.SkippedFlows != 1 || result.FailedFlows != 0 {
		t.Errorf("passed/skipped/failed = %d/%d/%d, want 2/1/0", result.PassedFlows, result.SkippedFlows, result.FailedFlows)
	}
	if result.Status != report.StatusPassed {
		t.Errorf("status = %v", result.Status)
	}
	if fr := result.FlowResults[1]; fr.Status != report.StatusSkipped || fr.Error != "not run: needs emulator (tag emulator-only)" {
		t.Errorf("e1 result = %+v", fr)
	}
}

// The in-runner parallel path reports ineligible skips through
// OnFlowSkipped too.
func TestRunner_ParallelismReportsIneligibleSkip(t *testing.T) {
	dir := t.TempDir()
	var mu sync.Mutex
	ran := map[string][]string{}
	cfg := testRunnerConfig(dir)
	cfg.Parallelism = 2
	cfg.DeviceKind = DeviceKindDroidsim
	var skipped []string
	cfg.OnFlowSkipped = func(name, file, reason string) {
		mu.Lock()
		defer mu.Unlock()
		skipped = append(skipped, name+": "+reason)
	}
	r := New(targetRecDriver("ds", &mu, ran), cfg)
	result, err := r.Run(context.Background(), []flow.Flow{taggedFlow("plain"), taggedFlow("emu", "emulator-only")})
	if err != nil {
		t.Fatal(err)
	}
	if result.PassedFlows != 1 || result.SkippedFlows != 1 {
		t.Errorf("passed/skipped = %d/%d, want 1/1", result.PassedFlows, result.SkippedFlows)
	}
	if strings.Join(skipped, ",") != "emu: needs emulator (tag emulator-only)" {
		t.Errorf("OnFlowSkipped got %v", skipped)
	}
}
