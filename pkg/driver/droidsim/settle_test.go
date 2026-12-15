package droidsim

import (
	"bytes"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	uia2driver "github.com/devicelab-dev/maestro-runner/pkg/driver/uiautomator2"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
)

func TestParseFrameCounters(t *testing.T) {
	tests := []struct {
		vsync, gpu string
		want       string
		wantErr    bool
	}{
		// The real replies (droidsim 2026-12): other delivered_* keys do not count.
		{"source=timer hz=60.000 period_ns=16666667 profile_hz=60.000 delivered=3 delivered_presenter=0 delivered_timer=3 last_vsync_id=5 source_switches=0 receivers=1\n",
			"renderer=gpu surfaces=1 swaps=1 readback_ms_avg=0.25 latches=2 transactions=6\n", "vsync=3 swaps=1", false},
		{"delivered=0\n", "swaps=0\n", "vsync=0 swaps=0", false},
		{"delivered=2 receivers=1\ndelivered=5 receivers=1\n", "swaps=4\nswaps=1", "vsync=7 swaps=5", false}, // one line per receiver: summed
		{"delivered_timer=3", "swaps=1", "", true},
		{"undelivered=3", "swaps=1", "", true},
		{"delivered=x", "swaps=1", "", true},
		{"delivered=3", "gpu off", "", true},
		{"", "", "", true},
	}
	for _, tt := range tests {
		got, err := parseFrameCounters(tt.vsync, tt.gpu)
		if (err != nil) != tt.wantErr || got != tt.want {
			t.Errorf("parseFrameCounters(%q, %q) = %q, %v; want %q, err=%v", tt.vsync, tt.gpu, got, err, tt.want, tt.wantErr)
		}
	}
}

func TestSetSettleMode(t *testing.T) {
	tests := []struct {
		mode core.SettleMode
		want bool
	}{
		{core.SettleAuto, true},
		{core.SettleFast, true},
		{core.SettleMaestro, false},
	}
	for _, tt := range tests {
		c, _, _ := newTestClient(t)
		if _, on := c.SettleConfig(); on {
			t.Fatalf("settling on before SetSettleMode")
		}
		c.SetSettleMode(tt.mode)
		cfg, on := c.SettleConfig()
		if on != tt.want {
			t.Errorf("%s: on = %v, want %v", tt.mode, on, tt.want)
		}
		if cfg != core.DefaultSettleConfig() {
			t.Errorf("%s: config = %+v", tt.mode, cfg)
		}
	}
}

// frameReplies makes the fake answer vsync and gpu; with drawing set, each
// vsync reply counts one more frame; with broken set, vsync has no counter.
func frameReplies(f *fakeSim, drawing bool, broken ...bool) {
	bad := len(broken) > 0 && broken[0]
	var n atomic.Int64
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reply = func(line string) string {
		switch line {
		case "vsync":
			if bad {
				return "source=timer"
			}
			if drawing {
				return "delivered=" + strconv.FormatInt(n.Add(1), 10)
			}
			return "delivered=5"
		case "gpu":
			return "swaps=3"
		}
		return ""
	}
}

func TestSettleSample(t *testing.T) {
	c, f, _ := newTestClient(t)
	frameReplies(f, false)
	a, err := c.SettleSample(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	b, err := c.SettleSample(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if a != b || a.Frames != "vsync=5 swaps=3" || a.Tree == 0 {
		t.Errorf("samples of a still screen: %+v, %+v", a, b)
	}

	// A top window that has not finished a draw (an activity on its way
	// in) never counts as settled.
	f.mu.Lock()
	f.dump = bytes.Replace(f.dump, []byte(`"drawsFinished": 1`), []byte(`"drawsFinished": 0`), 1)
	f.mu.Unlock()
	c.Invalidate()
	if _, err := c.SettleSample(t.Context()); !errors.Is(err, errNoFinishedDraw) {
		t.Errorf("sample of an undrawn window: err %v", err)
	}
}

// noProbe hides the client's SettleProbe, as any other client would.
type noProbe struct{ uia2driver.UIA2Client }

// TestSettleEndsConditions runs absence checks through the uia2 driver on the
// fake: only the executor's when/while conditions, in fast mode, on a still
// and drawn screen, end before their timeout.
func TestSettleEndsConditions(t *testing.T) {
	const timeoutMs = 2500
	missing := flow.Selector{Text: "Nothing like this"}
	present := flow.Selector{Text: "Sample Home"}
	cond := flow.BaseStep{TimeoutMs: timeoutMs, Optional: true, SettleCondition: true}
	userOptional := flow.BaseStep{TimeoutMs: timeoutMs, Optional: true}
	required := flow.BaseStep{TimeoutMs: timeoutMs}
	tests := []struct {
		name     string
		mode     core.SettleMode
		drawing  bool
		broken   bool // vsync replies without a counter: every sample fails
		hide     bool // a client without SettleProbe
		step     flow.Step
		wantFast bool
	}{
		{"visible condition, fast", core.SettleFast, false, false, false, &flow.AssertVisibleStep{BaseStep: cond, Selector: missing}, true},
		{"visible condition, auto", core.SettleAuto, false, false, false, &flow.AssertVisibleStep{BaseStep: cond, Selector: missing}, true},
		{"visible condition, maestro", core.SettleMaestro, false, false, false, &flow.AssertVisibleStep{BaseStep: cond, Selector: missing}, false},
		{"visible condition, drawing", core.SettleFast, true, false, false, &flow.AssertVisibleStep{BaseStep: cond, Selector: missing}, false},
		{"visible condition, probe errors", core.SettleFast, false, true, false, &flow.AssertVisibleStep{BaseStep: cond, Selector: missing}, false},
		{"visible condition, no probe", core.SettleFast, false, false, true, &flow.AssertVisibleStep{BaseStep: cond, Selector: missing}, false},
		{"user optional assertVisible", core.SettleFast, false, false, false, &flow.AssertVisibleStep{BaseStep: userOptional, Selector: missing}, false},
		{"user optional tapOn", core.SettleFast, false, false, false, &flow.TapOnStep{BaseStep: userOptional, Selector: missing}, false},
		{"required assertVisible", core.SettleFast, false, false, false, &flow.AssertVisibleStep{BaseStep: required, Selector: missing}, false},
		{"notVisible condition, fast", core.SettleFast, false, false, false, &flow.AssertNotVisibleStep{BaseStep: cond, Selector: present}, true},
		{"notVisible condition, maestro", core.SettleMaestro, false, false, false, &flow.AssertNotVisibleStep{BaseStep: cond, Selector: present}, false},
		{"notVisible condition, probe errors", core.SettleFast, false, true, false, &flow.AssertNotVisibleStep{BaseStep: cond, Selector: present}, false},
		{"notVisible condition, no probe", core.SettleFast, false, false, true, &flow.AssertNotVisibleStep{BaseStep: cond, Selector: present}, false},
		{"user optional assertNotVisible", core.SettleFast, false, false, false, &flow.AssertNotVisibleStep{BaseStep: userOptional, Selector: present}, false},
		{"required assertNotVisible", core.SettleFast, false, false, false, &flow.AssertNotVisibleStep{BaseStep: required, Selector: present}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, f, raw := newTestClient(t)
			frameReplies(f, tt.drawing, tt.broken)
			c.SetSettleMode(tt.mode)
			drv := uia2New(c, raw)
			if tt.hide {
				info := &core.PlatformInfo{Platform: "android", ScreenWidth: 1080, ScreenHeight: 2400}
				drv = uia2driver.New(noProbe{c}, info, NewShell(raw, c))
				drv.SetFindTimeout(2000)
			}
			start := time.Now()
			res := drv.Execute(tt.step)
			took := time.Since(start)
			if res.Success {
				t.Fatalf("check passed: %+v", res)
			}
			if tt.wantFast && took > timeoutMs*time.Millisecond/2 {
				t.Errorf("took %s, want an early end on a settled screen", took)
			}
			if !tt.wantFast && took < timeoutMs*time.Millisecond*9/10 {
				t.Errorf("took %s, want the full %d ms timeout", took, timeoutMs)
			}
			if tt.wantFast && res.Error != nil && !strings.Contains(res.Error.Error(), "settled") && !strings.Contains(res.Error.Error(), "visible") {
				t.Errorf("error %q does not say why the check ended", res.Error)
			}
			sampled := false
			for _, l := range f.sent() {
				sampled = sampled || l == "vsync"
			}
			if tt.hide && sampled {
				t.Error("sampled the UI through a client without SettleProbe")
			}
		})
	}
}

// Each scroll of scrollUntilVisible looks for its element for up to 1 s; on a
// still screen in fast mode that find ends once the UI settles.
func TestSettleShortensScrollFind(t *testing.T) {
	run := func(mode core.SettleMode) time.Duration {
		c, f, raw := newTestClient(t)
		frameReplies(f, false)
		c.SetSettleMode(mode)
		drv := uia2New(c, raw)
		start := time.Now()
		res := drv.Execute(&flow.ScrollUntilVisibleStep{BaseStep: flow.BaseStep{TimeoutMs: 20000}, Element: flow.Selector{Text: "Nothing like this"}, MaxScrolls: 2})
		if res.Success {
			t.Fatalf("%s: scroll found a missing element", mode)
		}
		return time.Since(start)
	}
	var fast, slow time.Duration
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); fast = run(core.SettleFast) }()
	go func() { defer wg.Done(); slow = run(core.SettleMaestro) }()
	wg.Wait()
	if slow-fast < 800*time.Millisecond {
		t.Errorf("fast scroll took %s, maestro %s: want the finds to end on settle", fast, slow)
	}
}
