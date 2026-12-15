package uiautomator2

import (
	"testing"
	"time"
)

type readyClient struct{}

func (readyClient) WaitsForLaunchReady() {}

func TestPauseAfterLaunch(t *testing.T) {
	for _, tc := range []struct {
		name   string
		client any
		want   time.Duration
	}{
		{"server client", struct{}{}, time.Second},
		{"client that waits for readiness", readyClient{}, 0},
	} {
		if got := pauseAfterLaunch(tc.client); got != tc.want {
			t.Errorf("%s: pause = %s, want %s", tc.name, got, tc.want)
		}
	}
}
