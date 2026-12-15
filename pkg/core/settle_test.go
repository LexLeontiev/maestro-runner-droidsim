package core

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestParseSettleMode(t *testing.T) {
	tests := []struct {
		in      string
		want    SettleMode
		wantErr bool
	}{
		{"", SettleAuto, false},
		{"auto", SettleAuto, false},
		{"maestro", SettleMaestro, false},
		{"FAST", SettleFast, false},
		{" fast ", SettleFast, false},
		{"slow", "", true},
	}
	for _, tt := range tests {
		got, err := ParseSettleMode(tt.in)
		if (err != nil) != tt.wantErr || got != tt.want {
			t.Errorf("ParseSettleMode(%q) = %q, %v; want %q, err=%v", tt.in, got, err, tt.want, tt.wantErr)
		}
	}
}

func TestSettleModeFast(t *testing.T) {
	tests := []struct {
		mode      SettleMode
		supported bool
		want      bool
	}{
		{SettleAuto, true, true},
		{SettleAuto, false, false},
		{SettleFast, true, true},
		{SettleFast, false, false},
		{SettleMaestro, true, false},
		{SettleMaestro, false, false},
		{"", true, true}, // the zero value is auto
		{"", false, false},
	}
	for _, tt := range tests {
		if got := tt.mode.Fast(tt.supported); got != tt.want {
			t.Errorf("%q.Fast(%v) = %v, want %v", tt.mode, tt.supported, got, tt.want)
		}
	}
}

func TestSettleTracker(t *testing.T) {
	a := SettleSample{Tree: 1, Frames: "vsync=1 swaps=1"}
	b := SettleSample{Tree: 1, Frames: "vsync=2 swaps=2"} // a frame was drawn
	c := SettleSample{Tree: 2, Frames: "vsync=1 swaps=1"} // the tree changed
	cfg := SettleConfig{Window: 250 * time.Millisecond, Floor: 300 * time.Millisecond}
	type obs struct {
		at time.Duration
		s  SettleSample
	}
	tests := []struct {
		name    string
		samples []obs
		want    int // index of the first settled sample, -1 for none
	}{
		{"still screen settles at the floor", []obs{{0, a}, {100 * ms, a}, {250 * ms, a}, {300 * ms, a}}, 3},
		{"window counts from the last change", []obs{{0, a}, {200 * ms, b}, {400 * ms, b}, {450 * ms, b}}, 3},
		{"frames keep it unsettled", []obs{{0, a}, {100 * ms, b}, {200 * ms, a}, {300 * ms, b}, {400 * ms, a}}, -1},
		{"tree change resets", []obs{{0, a}, {280 * ms, c}, {500 * ms, c}, {530 * ms, c}}, 3},
		{"one sample never settles", []obs{{time.Second, a}}, -1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			start := time.Unix(1000, 0)
			tr := NewSettleTracker(cfg, start)
			got := -1
			for i, o := range tt.samples {
				if tr.Observe(o.s, start.Add(o.at)) {
					got = i
					break
				}
			}
			if got != tt.want {
				t.Errorf("settled at sample %d, want %d", got, tt.want)
			}
		})
	}
}

func TestSettleTrackerReset(t *testing.T) {
	a := SettleSample{Tree: 1}
	start := time.Unix(1000, 0)
	tr := NewSettleTracker(SettleConfig{Window: 100 * ms, Floor: 0}, start)
	tr.Observe(a, start)
	tr.Reset() // an unreadable sample in between
	if tr.Observe(a, start.Add(200*ms)) {
		t.Error("settled across a gap in the samples")
	}
	if !tr.Observe(a, start.Add(300*ms)) {
		t.Error("not settled a window after the gap")
	}
}

const ms = time.Millisecond

// fakeProbe returns samples from next, or err.
type fakeProbe struct {
	mu   sync.Mutex
	on   bool
	cfg  SettleConfig
	n    int
	next func(n int) (SettleSample, error)
}

func (p *fakeProbe) SettleConfig() (SettleConfig, bool) { return p.cfg, p.on }

func (p *fakeProbe) SettleSample(context.Context) (SettleSample, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.n++
	return p.next(p.n)
}

func TestSettleContext(t *testing.T) {
	cfg := SettleConfig{Window: 60 * ms, Floor: 100 * ms, Interval: 10 * ms}
	still := func(int) (SettleSample, error) { return SettleSample{Tree: 7, Frames: "x"}, nil }
	drawing := func(n int) (SettleSample, error) { return SettleSample{Tree: 7, Frames: string(rune('a' + n%20))}, nil }
	failing := func(int) (SettleSample, error) { return SettleSample{}, errors.New("socket gone") }

	tests := []struct {
		name        string
		probe       *fakeProbe
		wantSettled bool
		minWait     time.Duration
	}{
		{"still UI settles after the floor", &fakeProbe{on: true, cfg: cfg, next: still}, true, 100 * ms},
		{"drawing UI runs to the deadline", &fakeProbe{on: true, cfg: cfg, next: drawing}, false, 400 * ms},
		{"unreadable UI runs to the deadline", &fakeProbe{on: true, cfg: cfg, next: failing}, false, 400 * ms},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parent, cancelParent := context.WithTimeout(context.Background(), 400*ms)
			defer cancelParent()
			start := time.Now()
			ctx, cancel := SettleContext(parent, tt.probe)
			defer cancel()
			<-ctx.Done()
			took := time.Since(start)
			if got := UISettled(ctx); got != tt.wantSettled {
				t.Errorf("UISettled = %v, want %v (cause %v)", got, tt.wantSettled, context.Cause(ctx))
			}
			if took < tt.minWait-5*ms {
				t.Errorf("ended after %s, want at least %s", took, tt.minWait)
			}
			if tt.wantSettled && took > 300*ms {
				t.Errorf("settling took %s", took)
			}
		})
	}
}

func TestSettleContextOff(t *testing.T) {
	parent := context.Background()
	for name, p := range map[string]SettleProbe{
		"nil probe": nil,
		"disabled":  &fakeProbe{on: false},
	} {
		ctx, cancel := SettleContext(parent, p)
		if ctx != parent {
			t.Errorf("%s: got a new context", name)
		}
		cancel()
	}
}

func TestSettleContextCancelWaitsForSampler(t *testing.T) {
	p := &fakeProbe{on: true, cfg: SettleConfig{Window: time.Hour, Interval: 5 * ms}, next: func(n int) (SettleSample, error) {
		return SettleSample{Tree: uint64(n)}, nil
	}}
	ctx, cancel := SettleContext(context.Background(), p)
	time.Sleep(30 * ms)
	cancel() // returns once the sampler has stopped
	if UISettled(ctx) {
		t.Error("a cancelled context reads as settled")
	}
	p.mu.Lock()
	n := p.n
	p.mu.Unlock()
	time.Sleep(30 * ms)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.n != n {
		t.Errorf("still sampling after cancel returned: %d -> %d", n, p.n)
	}
}
