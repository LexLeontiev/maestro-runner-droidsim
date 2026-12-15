package flow

import (
	"fmt"

	"gopkg.in/yaml.v3"
)

// EXPERIMENTAL, fork-only (droidsim): app-state snapshots. Removable; see
// docs/experimental-app-state.md.
const (
	StepSaveAppState    StepType = "saveAppState"
	StepRestoreAppState StepType = "restoreAppState"
)

// AppStateStep is saveAppState or restoreAppState, as `saveAppState: <name>`
// or the long form with name: and appId: (default: the flow's appId).
type AppStateStep struct {
	BaseStep `yaml:",inline"`
	Name     string `yaml:"name"`
	AppID    string `yaml:"appId"`
}

// Save reports whether the step is saveAppState.
func (s *AppStateStep) Save() bool { return s.StepType == StepSaveAppState }

// Describe returns a human-readable description.
func (s *AppStateStep) Describe() string {
	return fmt.Sprintf("%s: %s", s.StepType, s.Name)
}

// parseAppStateStep parses `saveAppState:` / `restoreAppState:`. ok is false
// when node is neither, so the caller parses it normally.
func parseAppStateStep(node *yaml.Node, sourcePath string) (Step, bool, error) {
	if len(node.Content) < 2 {
		return nil, false, nil
	}
	key, val := node.Content[0].Value, node.Content[1]
	if t := StepType(key); t != StepSaveAppState && t != StepRestoreAppState {
		return nil, false, nil
	}
	s := &AppStateStep{}
	switch val.Kind {
	case yaml.ScalarNode:
		s.Name = val.Value
	case yaml.MappingNode:
		if err := val.Decode(s); err != nil {
			return nil, true, wrapParseError(sourcePath, val.Line, err)
		}
	default:
		return nil, true, &ParseError{Path: sourcePath, Line: val.Line, Message: key + " needs a name"}
	}
	s.StepType = StepType(key)
	if s.Name == "" {
		return nil, true, &ParseError{Path: sourcePath, Line: val.Line, Message: key + " needs a name"}
	}
	return s, true, nil
}
