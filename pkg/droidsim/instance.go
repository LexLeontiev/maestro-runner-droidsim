package droidsim

import (
	"os"
	"strings"
)

// EnvInstance names the instance when the device does not report one. The
// device's own ro.droidsim.instance wins, so with several droidsims (e.g.
// --parallel) each device still drives its own instance.
const EnvInstance = "MAESTRO_DROIDSIM_INSTANCE"

// instanceForSerial: MAESTRO_DROIDSIM_INSTANCE, else the wrapper convention
// droidsim-<port>. It cannot ask the device; prefer InstanceFor.
func instanceForSerial(serial string) string {
	if v := strings.TrimSpace(os.Getenv(EnvInstance)); v != "" {
		return v
	}
	port := serial
	if i := strings.LastIndex(serial, ":"); i >= 0 {
		port = serial[i+1:]
	}
	return "droidsim-" + port
}

// InstanceFor resolves the instance name of the droidsim device behind sh:
//  1. the device's ro.droidsim.instance property (droidsim sets it);
//  2. MAESTRO_DROIDSIM_INSTANCE;
//  3. the wrapper convention droidsim-<port> from the serial.
func InstanceFor(sh Shell, serial string) string {
	if sh != nil {
		if out, err := sh.Shell("getprop " + InstancePropKey); err == nil {
			if v := strings.TrimSpace(out); v != "" && !strings.ContainsAny(v, " /\n") {
				return v
			}
		}
	}
	return instanceForSerial(serial)
}
