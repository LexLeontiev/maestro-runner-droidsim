package appstate

// lockDir does not lock on Windows (droidsim runs on macOS and Linux).
func lockDir(string) (func(), error) { return func() {}, nil }

// pidAlive cannot tell here, so it keeps what another process may own.
func pidAlive(int) bool { return true }
