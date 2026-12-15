package uiautomator2

import "time"

// launchPause is how long launchApp waits after the server endpoint reports a
// launch, so the app has time to show its first screen.
const launchPause = time.Second

// LaunchReadyClient is an optional client capability: its LaunchApp returns
// only once the app has drawn and stopped changing, so no pause follows.
// droidsim has it, reading readiness from its control socket.
type LaunchReadyClient interface {
	WaitsForLaunchReady()
}

// pauseAfterLaunch is the wait launchApp still owes after client.LaunchApp.
func pauseAfterLaunch(client any) time.Duration {
	if _, ok := client.(LaunchReadyClient); ok {
		return 0
	}
	return launchPause
}
