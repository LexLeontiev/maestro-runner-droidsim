package droidsim

import "github.com/devicelab-dev/maestro-runner/pkg/logger"

// isPermissionChange reports whether f is `pm grant|revoke <pkg> <perm>`.
// droidsim grants every permission and ignores revoke, and its pm accepts any
// package and permission without a word, so the shim answers these itself and
// saves an adb round trip for each: launchApp's default `all: allow` is 27 of
// them.
func isPermissionChange(f []string) bool {
	return len(f) >= 4 && f[0] == "pm" && (f[1] == "grant" || f[1] == "revoke")
}

// changePermission answers a permission change. A grant is already true; a
// revoke (`deny` or `unset` in a flow) cannot happen, which is said once.
func (s *Shell) changePermission(f []string) {
	if f[1] == "revoke" {
		s.revokeWarned.Do(func() {
			logger.Warn("droidsim grants all permissions; deny/unset ignored")
		})
	}
}
