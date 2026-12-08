//go:build !linux

package cli

// OpenInTerminal is a Linux concern: double-clicking Bento opens Terminal on
// macOS and a console window on Windows, so it already has a terminal.
func OpenInTerminal(args []string) bool { return false }
