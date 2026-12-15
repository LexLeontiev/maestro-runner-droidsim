package cli

import (
	"github.com/urfave/cli/v2"

	"github.com/devicelab-dev/maestro-runner/pkg/appstate"
)

// EXPERIMENTAL app-state snapshots (docs/experimental-app-state.md): the
// --app-state-dir flag, added here so removing the feature touches no other
// flag code.
func init() {
	GlobalFlags = append(GlobalFlags, &cli.StringFlag{
		Name:        "app-state-dir",
		Usage:       "EXPERIMENTAL, droidsim only: where saveAppState/restoreAppState keep app-state snapshots (default ~/.cache/maestro-runner/app-state)",
		EnvVars:     []string{appstate.EnvDir},
		Destination: &appstate.Dir,
	})
}
