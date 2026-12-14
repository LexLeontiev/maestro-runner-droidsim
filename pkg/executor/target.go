package executor

import (
	"fmt"
	"strings"
	"sync"

	"github.com/devicelab-dev/maestro-runner/pkg/flow"
	"github.com/devicelab-dev/maestro-runner/pkg/logger"
	"github.com/devicelab-dev/maestro-runner/pkg/report"
)

// Device kinds a flow can be restricted to. An empty kind (iOS, web, Appium,
// or a run that did not classify its devices) accepts every flow.
const (
	DeviceKindDroidsim = "droidsim"
	// DeviceKindEmulator is any Android device that is not droidsim: an
	// emulator or a real phone.
	DeviceKindEmulator = "emulator"
)

// Flow tags that restrict where a flow may run.
const (
	TagEmulatorOnly = "emulator-only"
	TagDroidsimOnly = "droidsim-only"
)

// FlowEligible reports whether f may run on a device of kind, and why not.
// extraEmulatorTags are more tags that mean emulator-only (--emulator-tags).
func FlowEligible(f *flow.Flow, kind string, extraEmulatorTags []string) (bool, string) {
	if kind == "" || f == nil {
		return true, ""
	}
	emuTag := matchTag(f.Config.Tags, append([]string{TagEmulatorOnly}, extraEmulatorTags...))
	dsTag := matchTag(f.Config.Tags, []string{TagDroidsimOnly})
	switch {
	case emuTag != "" && dsTag != "":
		return false, fmt.Sprintf("tags %s and %s exclude every device", emuTag, dsTag)
	case emuTag != "" && kind == DeviceKindDroidsim:
		return false, fmt.Sprintf("needs emulator (tag %s)", emuTag)
	case dsTag != "" && kind != DeviceKindDroidsim:
		return false, fmt.Sprintf("needs droidsim (tag %s)", dsTag)
	}
	return true, ""
}

// eligibleAnywhere reports whether f may run on at least one of kinds, and
// otherwise the reason from the first kind.
func eligibleAnywhere(f *flow.Flow, kinds []string, extra []string) (bool, string) {
	reason := ""
	for _, k := range kinds {
		ok, why := FlowEligible(f, k, extra)
		if ok {
			return true, ""
		}
		if reason == "" {
			reason = why
		}
	}
	return false, reason
}

func matchTag(tags, wanted []string) string {
	for _, t := range tags {
		for _, w := range wanted {
			w = strings.TrimSpace(w)
			if w != "" && strings.EqualFold(strings.TrimSpace(t), w) {
				return t
			}
		}
	}
	return ""
}

// skipIneligible marks a flow skipped in the report because no device in
// the run may run it.
func skipIneligible(f *flow.Flow, detail *report.FlowDetail, indexWriter *report.IndexWriter, reason string) FlowResult {
	msg := "not run: " + reason
	logger.Info("flow %q %s", detail.Name, msg)
	indexWriter.UpdateFlow(detail.ID, &report.FlowUpdate{Status: report.StatusSkipped, Error: &msg})
	return FlowResult{
		ID:         detail.ID,
		Name:       detail.Name,
		SourceFile: f.SourcePath,
		Status:     report.StatusSkipped,
		Error:      msg,
	}
}

// eligibleQueue is the parallel work queue when devices differ in kind: each
// worker takes the first queued flow it may run, so the pull-based balancing
// of the plain channel queue is kept.
type eligibleQueue struct {
	mu    sync.Mutex
	items []workItem
	extra []string
}

func newEligibleQueue(items []workItem, extra []string) *eligibleQueue {
	return &eligibleQueue{items: items, extra: extra}
}

// next removes and returns the first item a worker of kind may run.
func (q *eligibleQueue) next(kind string) (workItem, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i, it := range q.items {
		if ok, _ := FlowEligible(&it.flow, kind, q.extra); ok {
			q.items = append(q.items[:i], q.items[i+1:]...)
			return it, true
		}
	}
	return workItem{}, false
}
