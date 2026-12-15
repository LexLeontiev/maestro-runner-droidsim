package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// SettleMode picks how a check for absence ends. In Maestro's timing
// (SettleMaestro) a check whose answer is "not there" waits out its timeout:
// a `when: visible:` on a missing element, a `while: notVisible:` on one that
// stays, each scroll of a scrollUntilVisible that misses. SettleFast ends
// such a check as soon as the UI has settled: nothing on screen changed and
// no frame was drawn for a settle window. It needs a driver that can watch
// the UI (SettleProbe); today that is droidsim only.
type SettleMode string

const (
	// SettleAuto is fast on a driver that supports it, Maestro elsewhere.
	SettleAuto SettleMode = "auto"
	// SettleMaestro keeps Maestro's timing.
	SettleMaestro SettleMode = "maestro"
	// SettleFast ends absence checks once the UI has settled.
	SettleFast SettleMode = "fast"
)

// ParseSettleMode reads a --settle-mode value. Empty means auto.
func ParseSettleMode(s string) (SettleMode, error) {
	switch m := SettleMode(strings.ToLower(strings.TrimSpace(s))); m {
	case "":
		return SettleAuto, nil
	case SettleAuto, SettleMaestro, SettleFast:
		return m, nil
	}
	return "", fmt.Errorf("invalid settle mode %q: want auto, maestro or fast", s)
}

// Fast reports whether m turns fast settling on for a driver; supported says
// whether the driver can watch the UI settle. The zero value means auto.
func (m SettleMode) Fast(supported bool) bool {
	return supported && (m == SettleFast || m == SettleAuto || m == "")
}

// Defaults for fast settling.
const (
	// DefaultSettleWindow is how long the UI must stay unchanged, with no
	// frame drawn, to count as settled.
	DefaultSettleWindow = 250 * time.Millisecond
	// DefaultSettleFloor is the least time a check waits before settling
	// may end it: the step before it may still be on its way to the screen.
	DefaultSettleFloor = 300 * time.Millisecond
	// DefaultSettleInterval spaces the UI samples.
	DefaultSettleInterval = 40 * time.Millisecond
)

// SettleConfig tunes fast settling.
type SettleConfig struct {
	Window   time.Duration
	Floor    time.Duration
	Interval time.Duration
}

// DefaultSettleConfig returns the default window, floor and interval.
func DefaultSettleConfig() SettleConfig {
	return SettleConfig{Window: DefaultSettleWindow, Floor: DefaultSettleFloor, Interval: DefaultSettleInterval}
}

// withDefaults fills zero fields.
func (c SettleConfig) withDefaults() SettleConfig {
	d := DefaultSettleConfig()
	if c.Window <= 0 {
		c.Window = d.Window
	}
	if c.Floor < 0 {
		c.Floor = 0
	}
	if c.Interval <= 0 {
		c.Interval = d.Interval
	}
	return c
}

// SettleSample is one look at the UI: a fingerprint of what is on screen and
// the frame counters. Two equal samples mean nothing changed in between.
type SettleSample struct {
	Tree   uint64 // hash of the view tree, volatile fields left out
	Frames string // frame counters, e.g. "vsync=12 swaps=9"
}

// SettleProbe is the optional driver capability behind fast settling. A
// client or driver implements it when it can sample the UI cheaply.
// SettleConfig reports ok=false when fast settling is off for this run.
type SettleProbe interface {
	SettleConfig() (SettleConfig, bool)
	SettleSample(ctx context.Context) (SettleSample, error)
}

// ErrUISettled is the cause of a settle context cancelled because the UI
// settled.
var ErrUISettled = errors.New("UI settled")

// SettleTracker decides when a run of samples has settled.
type SettleTracker struct {
	cfg         SettleConfig
	start       time.Time
	have        bool
	last        SettleSample
	stableSince time.Time
}

// NewSettleTracker starts tracking at start.
func NewSettleTracker(cfg SettleConfig, start time.Time) *SettleTracker {
	return &SettleTracker{cfg: cfg.withDefaults(), start: start}
}

// Observe records a sample taken at now and reports whether the UI has
// settled: the floor has passed since start, and the samples have been equal
// for at least the window.
func (t *SettleTracker) Observe(s SettleSample, now time.Time) bool {
	if !t.have || s != t.last {
		t.have = true
		t.last = s
		t.stableSince = now
		return false
	}
	return now.Sub(t.start) >= t.cfg.Floor && now.Sub(t.stableSince) >= t.cfg.Window
}

// Reset forgets the samples, after one that could not be read: a gap in
// the samples never counts as stable.
func (t *SettleTracker) Reset() { t.have = false }

// SettleContext returns a context that is cancelled, with ErrUISettled as
// its cause, once probe reports the UI settled; parent's deadline stays the
// upper bound. When probe is nil or fast settling is off, it returns parent
// unchanged (with a no-op cancel). Call cancel when done: it stops the
// sampler and waits for it to return.
func SettleContext(parent context.Context, probe SettleProbe) (context.Context, context.CancelFunc) {
	if probe == nil {
		return parent, func() {}
	}
	cfg, ok := probe.SettleConfig()
	if !ok {
		return parent, func() {}
	}
	cfg = cfg.withDefaults()
	ctx, cancel := context.WithCancelCause(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tr := NewSettleTracker(cfg, time.Now())
		tick := time.NewTicker(cfg.Interval)
		defer tick.Stop()
		for {
			s, err := probe.SettleSample(ctx)
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				tr.Reset()
			} else if tr.Observe(s, time.Now()) {
				cancel(ErrUISettled)
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	return ctx, func() {
		cancel(context.Canceled)
		<-done
	}
}

// UISettled reports whether ctx ended because the UI settled.
func UISettled(ctx context.Context) bool {
	return errors.Is(context.Cause(ctx), ErrUISettled)
}
