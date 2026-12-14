package droidsim

import (
	"github.com/devicelab-dev/maestro-runner/pkg/core"
	uia2driver "github.com/devicelab-dev/maestro-runner/pkg/driver/uiautomator2"
	"github.com/devicelab-dev/maestro-runner/pkg/droidsim"
)

// New returns the uiautomator2 Driver running on droidsim: its client is the
// control socket of sock's instance and its shell the droidsim shim over raw,
// the device's adb shell.
func New(sock *droidsim.Client, raw droidsim.Shell, info *core.PlatformInfo) (*uia2driver.Driver, *Client) {
	client := NewClient(sock, raw)
	return uia2driver.New(client, info, NewShell(raw, client)), client
}
