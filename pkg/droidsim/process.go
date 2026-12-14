package droidsim

// Portable parts of process management; the process control itself is in
// process_unix.go (process_windows.go is a stub).

import (
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
)

// ErrPortBusy is returned by Start when another process holds the port or its
// reservation; callers try the next port.
var ErrPortBusy = errors.New("droidsim: port busy")

// StartTimeout bounds how long Start waits for the device to answer when ctx
// has no earlier deadline and the apksim pack is installed (later starts take
// about a second). FirstStartTimeout applies when the pack is missing, as the
// first run downloads ~280 MB. MAESTRO_DROIDSIM_START_TIMEOUT ("90s" or "90")
// overrides both.
var (
	StartTimeout      = 60 * time.Second
	FirstStartTimeout = 300 * time.Second
)

// androidBinary is the android CLI: $DROIDSIM_ANDROID (as the wrapper honours)
// or `android` on PATH.
func androidBinary() string {
	if v := strings.TrimSpace(os.Getenv("DROIDSIM_ANDROID")); v != "" {
		return v
	}
	return "android"
}

// DefaultInstance is the instance name the droidsim wrapper uses for a port.
func DefaultInstance(port int) string { return "droidsim-" + strconv.Itoa(port) }

// SerialForPort is the adb serial of a droidsim adbd on port.
func SerialForPort(port int) string { return "127.0.0.1:" + strconv.Itoa(port) }

// PortBusy reports whether anything accepts or holds port on loopback, over
// IPv4 or IPv6, or on the wildcard address (a plain listen check misses a
// wildcard listener when SO_REUSEADDR is set).
func PortBusy(port int) bool { return portBusy(port) }

func portBusy(port int) bool {
	for _, host := range []string{"127.0.0.1", "::1"} {
		if c, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 200*time.Millisecond); err == nil {
			_ = c.Close()
			return true
		}
	}
	for _, addr := range []string{"127.0.0.1:" + strconv.Itoa(port), ":" + strconv.Itoa(port)} {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return true
		}
		_ = ln.Close()
	}
	return false
}

// ErrNoFreePort is returned by PickFreePorts when the range has too few free
// ports.
var ErrNoFreePort = errors.New("droidsim: no free even port")

// PortRangeStart and PortRangeEnd bound the even ports droidsim instances use
// (one per parallel agent, as the wrapper documents).
const (
	PortRangeStart = 5584
	PortRangeEnd   = 5598
)

// PickFreePorts returns n even ports from PortRangeStart..PortRangeEnd for
// which inUse is false, lowest first.
func PickFreePorts(n int, inUse func(port int) bool) ([]int, error) {
	return PickFreePortsIn(PortRangeStart, PortRangeEnd, n, inUse)
}

// PortRangeFromEnv reads MAESTRO_DROIDSIM_PORTS ("5588" or "5588-5598") so
// parallel agents can keep to their own ports; the default range otherwise.
func PortRangeFromEnv() (lo, hi int, err error) {
	v := strings.TrimSpace(os.Getenv("MAESTRO_DROIDSIM_PORTS"))
	if v == "" {
		return PortRangeStart, PortRangeEnd, nil
	}
	a, b, found := strings.Cut(v, "-")
	lo, err = strconv.Atoi(strings.TrimSpace(a))
	if err != nil {
		return 0, 0, fmt.Errorf("MAESTRO_DROIDSIM_PORTS=%q: %w", v, err)
	}
	hi = PortRangeEnd
	if found {
		if hi, err = strconv.Atoi(strings.TrimSpace(b)); err != nil {
			return 0, 0, fmt.Errorf("MAESTRO_DROIDSIM_PORTS=%q: %w", v, err)
		}
	}
	if lo <= 0 || hi > 65535 || lo > hi {
		return 0, 0, fmt.Errorf("MAESTRO_DROIDSIM_PORTS=%q: invalid range", v)
	}
	return lo, hi, nil
}

// PickFreePortsIn returns n even ports from lo..hi for which inUse is false,
// lowest first.
func PickFreePortsIn(lo, hi, n int, inUse func(port int) bool) ([]int, error) {
	if lo%2 != 0 {
		lo++
	}
	var ports []int
	for p := lo; p <= hi && len(ports) < n; p += 2 {
		if inUse != nil && inUse(p) {
			continue
		}
		ports = append(ports, p)
	}
	if len(ports) < n {
		return ports, fmt.Errorf("%w (range %d-%d): need %d, found %d", ErrNoFreePort, lo, hi, n, len(ports))
	}
	return ports, nil
}
