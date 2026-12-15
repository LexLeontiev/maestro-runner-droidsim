package uiautomator2

import (
	"context"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
)

// Fast settling (--settle-mode fast): a check whose "not there" answer is not
// a failure ends once the UI has settled instead of waiting out its timeout.
// Two kinds of check qualify: the when/while conditions the executor builds
// (flow.BaseStep.SettleCondition) and the find in each scroll of
// scrollUntilVisible. A step the flow marks `optional: true` does not: it may
// wait for a popup that comes after a quiet pause. Settling is on only when
// the client implements core.SettleProbe and reports it enabled (droidsim);
// every other client keeps Maestro's timing.

// beginSettle records whether step's optional finds may settle, and returns
// the reset. Execute runs one step at a time per driver.
func (d *Driver) beginSettle(step flow.Step) func() {
	switch s := step.(type) {
	case *flow.AssertVisibleStep:
		d.settleStep = s.SettleCondition
	case *flow.AssertNotVisibleStep:
		d.settleStep = s.SettleCondition
	case *flow.ScrollUntilVisibleStep:
		d.settleStep = true
	default:
		d.settleStep = false
	}
	return func() { d.settleStep = false }
}

// settleProbe returns the client's settle probe when fast settling is on.
func (d *Driver) settleProbe() core.SettleProbe {
	p, ok := d.client.(core.SettleProbe)
	if !ok {
		return nil
	}
	if _, on := p.SettleConfig(); !on {
		return nil
	}
	return p
}

// optionalSettleContext bounds an optional find of a settling step (see
// beginSettle) by the UI settling as well as by ctx. Any other find is
// returned unchanged: it waits for its element as Maestro does, however still
// the screen is.
func (d *Driver) optionalSettleContext(ctx context.Context, optional bool) (context.Context, context.CancelFunc) {
	if !optional || !d.settleStep {
		return ctx, func() {}
	}
	return core.SettleContext(ctx, d.settleProbe())
}

// absenceWait paces assertNotVisible's polling. With fast settling on and a
// notVisible condition, it polls faster and reports when the UI has settled with
// the element still there, which ends the check early.
type absenceWait struct {
	ctx      context.Context
	stop     context.CancelFunc
	interval time.Duration
}

func (d *Driver) newAbsenceWait(optional bool, interval time.Duration) *absenceWait {
	w := &absenceWait{stop: func() {}, interval: interval}
	if !optional || !d.settleStep {
		return w
	}
	p := d.settleProbe()
	if p == nil {
		return w
	}
	w.ctx, w.stop = core.SettleContext(d.parentContext(), p)
	if fast := 100 * time.Millisecond; w.interval > fast {
		w.interval = fast
	}
	return w
}

// settled reports whether the UI settled.
func (w *absenceWait) settled() bool {
	return w.ctx != nil && core.UISettled(w.ctx)
}

// sleep waits one poll interval, waking early when the UI settles.
func (w *absenceWait) sleep() {
	if w.ctx == nil {
		time.Sleep(w.interval)
		return
	}
	t := time.NewTimer(w.interval)
	defer t.Stop()
	select {
	case <-t.C:
	case <-w.ctx.Done():
		if !w.settled() { // the run was cancelled: keep the pace
			<-t.C
		}
	}
}
