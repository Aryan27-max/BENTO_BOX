//go:build !windows

package environment

// platformBackend selects where environment changes are written. On a non
// Windows host there is only one possibility, because the Windows registry is
// not reachable from here.
func platformBackend(string) backend { return stateBackend{} }

// RefreshProcessPath is a no-op on Linux and macOS: package managers there
// install into directories that are already on PATH, and Bento tracks the
// directories it adds itself.
func RefreshProcessPath() error { return nil }
