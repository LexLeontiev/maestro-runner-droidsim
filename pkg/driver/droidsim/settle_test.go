package droidsim

import (
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
)

func TestParseFrameCounters(t *testing.T) {
	tests := []struct {
		vsync, gpu string
		want       string
		wantErr    bool
	}{
		{"source=choreographer delivered=42 requested=43", "renderer=gpu swaps=7", "vsync=42 swaps=7", false},
		{"delivered=0\n", "swaps=0\n", "vsync=0 swaps=0", false},
		{"undelivered=3", "swaps=1", "", true},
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
// vsync reply counts one more frame.
func frameReplies(f *fakeSim, drawing bool) {
	var n atomic.Int64
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reply = func(line string) string {
		switch line {
		case "vsync":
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
}

// TestSettleEndsOptionalChecks runs absence checks through the uia2 driver
// on the fake: only optional checks in fast mode on a still screen end
// before their timeout.
func TestSettleEndsOptionalChecks(t *testing.T) {
	const timeoutMs = 2500
	missing := flow.Selector{Text: "Nothing like this"}
	present := flow.Selector{Text: "Sample Home"}
	tests := []struct {
		name     string
		mode     core.SettleMode
		drawing  bool
		step     flow.Step
		wantFast bool
	}{
		{"optional assertVisible, fast", core.SettleFast, false,
			&flow.AssertVisibleStep{BaseStep: flow.BaseStep{TimeoutMs: timeoutMs, Optional: true}, Selector: missing}, true},
		{"optional assertVisible, maestro", core.SettleMaestro, false,
			&flow.AssertVisibleStep{BaseStep: flow.BaseStep{TimeoutMs: timeoutMs, Optional: true}, Selector: missing}, false},
		{"optional assertVisible, drawing", core.SettleFast, true,
			&flow.AssertVisibleStep{BaseStep: flow.BaseStep{TimeoutMs: timeoutMs, Optional: true}, Selector: missing}, false},
		{"required assertVisible, fast", core.SettleFast, false,
			&flow.AssertVisibleStep{BaseStep: flow.BaseStep{TimeoutMs: timeoutMs}, Selector: missing}, false},
		{"optional assertNotVisible, fast", core.SettleFast, false,
			&flow.AssertNotVisibleStep{BaseStep: flow.BaseStep{TimeoutMs: timeoutMs, Optional: true}, Selector: present}, true},
		{"optional assertNotVisible, maestro", core.SettleMaestro, false,
			&flow.AssertNotVisibleStep{BaseStep: flow.BaseStep{TimeoutMs: timeoutMs, Optional: true}, Selector: present}, false},
		{"required assertNotVisible, fast", core.SettleFast, false,
			&flow.AssertNotVisibleStep{BaseStep: flow.BaseStep{TimeoutMs: timeoutMs}, Selector: present}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c, f, raw := newTestClient(t)
			frameReplies(f, tt.drawing)
			c.SetSettleMode(tt.mode)
			drv := uia2New(c, raw)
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
		})
	}
}
