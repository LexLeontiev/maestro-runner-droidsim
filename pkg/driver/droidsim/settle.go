package droidsim

import (
	"context"
	"fmt"
	"hash/fnv"
	"regexp"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
)

// The client is a core.SettleProbe: droidsim shows both halves of "the UI
// has settled" cheaply. The view dump says what is on screen; the vsync and
// gpu counters say whether the app is still drawing frames (a spinner or an
// animation keeps them moving while the view tree stays the same).
var _ core.SettleProbe = (*Client)(nil)

// SetSettleMode turns fast settling on or off for this client. auto and fast
// turn it on: droidsim supports it.
func (c *Client) SetSettleMode(m core.SettleMode) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.settleOn = m.Fast(true)
	if c.settleCfg == (core.SettleConfig{}) {
		c.settleCfg = core.DefaultSettleConfig()
	}
}

// SettleConfig implements core.SettleProbe.
func (c *Client) SettleConfig() (core.SettleConfig, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.settleCfg, c.settleOn
}

// settleKey is the dump-cache query key of the settle sampler. Asking it
// again reads a fresh dump, no sooner than MinInterval after the last one, and
// a find polling in parallel shares that dump.
const settleKey = "\x00settle"

// SettleSample implements core.SettleProbe: a hash of the view tree (as the
// UIAutomator XML the selectors match, which leaves out droidsim's counters
// and other volatile fields) and the app's frame counters.
func (c *Client) SettleSample(ctx context.Context) (core.SettleSample, error) {
	frames, err := c.frameCounters(ctx)
	if err != nil {
		return core.SettleSample{}, err
	}
	s, err := c.snapshotFor(settleKey)
	if err != nil {
		return core.SettleSample{}, err
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(s.xml))
	return core.SettleSample{Tree: h.Sum64(), Frames: frames}, nil
}

var (
	vsyncDelivered = regexp.MustCompile(`(?:^|\s)delivered=(\d+)`)
	gpuSwaps       = regexp.MustCompile(`(?:^|\s)swaps=(\d+)`)
)

// frameCounters reads the vsync callbacks delivered to the app (one per
// frame it asks for) and the renderer's buffer swaps (one per frame drawn).
func (c *Client) frameCounters(ctx context.Context) (string, error) {
	v, err := c.sock.Cmd(ctx, "vsync")
	if err != nil {
		return "", err
	}
	g, err := c.sock.Cmd(ctx, "gpu")
	if err != nil {
		return "", err
	}
	return parseFrameCounters(string(v), string(g))
}

// parseFrameCounters reduces the vsync and gpu replies to one comparable
// string. A reply without its counter is an error: settling on the view
// tree alone would miss a spinner.
func parseFrameCounters(vsync, gpu string) (string, error) {
	d := vsyncDelivered.FindStringSubmatch(vsync)
	if d == nil {
		return "", fmt.Errorf("droidsim: vsync reply has no delivered counter: %q", vsync)
	}
	s := gpuSwaps.FindStringSubmatch(gpu)
	if s == nil {
		return "", fmt.Errorf("droidsim: gpu reply has no swaps counter: %q", gpu)
	}
	return "vsync=" + d[1] + " swaps=" + s[1], nil
}
