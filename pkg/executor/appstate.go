package executor

import (
	"github.com/devicelab-dev/maestro-runner/pkg/appstate"
	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/flow"
)

// runAppStateStep runs the EXPERIMENTAL saveAppState / restoreAppState
// (docs/experimental-app-state.md). ok is false for any other step.
func (fr *FlowRunner) runAppStateStep(step flow.Step) (result *core.CommandResult, ok bool) {
	s, ok := step.(*flow.AppStateStep)
	if !ok {
		return nil, false
	}
	appID := s.AppID
	if appID == "" {
		appID = fr.flow.Config.EffectiveAppID()
	}
	return runAppState(fr.driver, s.Save(),
		fr.script.ExpandVariables(appID), fr.script.ExpandVariables(s.Name)), true
}

// runAppState runs one app-state command on driver, which must implement
// appstate.Driver (directly or under wrappers).
func runAppState(driver core.Driver, save bool, appID, name string) *core.CommandResult {
	fail := func(err error) *core.CommandResult {
		return &core.CommandResult{Success: false, Error: err, Message: err.Error()}
	}
	d, ok := driver.(appstate.Driver)
	if !ok {
		if d, ok = core.Unwrap(driver).(appstate.Driver); !ok {
			return fail(appstate.ErrUnsupported)
		}
	}
	if appID == "" {
		return fail(errNoAppID)
	}
	var (
		msg string
		err error
	)
	if save {
		msg, err = d.SaveAppState(appID, name)
	} else {
		msg, err = d.RestoreAppState(appID, name)
	}
	if err != nil {
		return fail(err)
	}
	return &core.CommandResult{Success: true, Message: msg}
}

type appStateError string

func (e appStateError) Error() string { return string(e) }

const errNoAppID = appStateError("saveAppState/restoreAppState need an appId (the flow's appId, or appId: on the step)")
