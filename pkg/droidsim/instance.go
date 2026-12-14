package droidsim

import (
	"os"
	"strings"
)

// instanceForSerial: MAESTRO_DROIDSIM_INSTANCE, else the wrapper convention droidsim-<port>.
// S1 may extend the resolution order (see brief).
func instanceForSerial(serial string) string {
	if v := strings.TrimSpace(os.Getenv("MAESTRO_DROIDSIM_INSTANCE")); v != "" {
		return v
	}
	port := serial
	if i := strings.LastIndex(serial, ":"); i >= 0 {
		port = serial[i+1:]
	}
	return "droidsim-" + port
}
