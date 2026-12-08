//go:build !windows

package cli

// ownsConsole is a Windows concern: a terminal the user opened on Linux or
// macOS stays open when the program in it exits, and so does the Terminal
// window macOS opens when bento is double-clicked. The window Bento opens for
// itself on Linux is held by HoldWindow.
func ownsConsole() bool { return false }
