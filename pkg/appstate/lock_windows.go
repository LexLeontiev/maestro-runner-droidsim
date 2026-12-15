package appstate

// lockDir does not lock on Windows (droidsim runs on macOS and Linux).
func lockDir(string) (func(), error) { return func() {}, nil }
