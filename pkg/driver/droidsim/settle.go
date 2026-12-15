package droidsim

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"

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

// errNoFinishedDraw keeps a sample from counting while the top window has not
// finished a draw yet (an activity on its way in).
var errNoFinishedDraw = errors.New("droidsim: top window has no finished draw")

// SettleSample implements core.SettleProbe: a hash of the view tree (as the
// UIAutomator XML the selectors match, which leaves out droidsim's counters
// and other volatile fields) and of each window's identity, focus and
// finished draws, plus the app's frame counters. While the top window has no
// finished draw it reports an error, which never counts as settled.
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
	if s.dump != nil {
		if n := len(s.dump.Windows); n > 0 && s.dump.Windows[n-1].DrawsFinished == 0 {
			return core.SettleSample{}, errNoFinishedDraw
		}
		for _, w := range s.dump.Windows {
			_, _ = fmt.Fprintf(h, "\x00%s\x00%s\x00%d %t %t", w.Name, w.Title, w.DrawsFinished, w.Focused, w.HasWindowFocus)
		}
	}
	return core.SettleSample{Tree: h.Sum64(), Frames: frames}, nil
}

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
// string. Each reply is key=value tokens (vsync: "delivered=3
// delivered_presenter=0 delivered_timer=3 ..."); a counter is the sum of the
// tokens with exactly its key, over every line. A reply without its counter
// is an error: settling on the view tree alone would miss a spinner.
func parseFrameCounters(vsync, gpu string) (string, error) {
	d, ok := sumCounter(vsync, "delivered")
	if !ok {
		return "", fmt.Errorf("droidsim: vsync reply has no delivered counter: %q", vsync)
	}
	sw, ok := sumCounter(gpu, "swaps")
	if !ok {
		return "", fmt.Errorf("droidsim: gpu reply has no swaps counter: %q", gpu)
	}
	return "vsync=" + strconv.FormatUint(d, 10) + " swaps=" + strconv.FormatUint(sw, 10), nil
}

// sumCounter adds up the key=N tokens of reply with exactly key.
func sumCounter(reply, key string) (sum uint64, found bool) {
	for _, tok := range strings.Fields(reply) {
		k, v, ok := strings.Cut(tok, "=")
		if !ok || k != key {
			continue
		}
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			continue
		}
		sum += n
		found = true
	}
	return sum, found
}
