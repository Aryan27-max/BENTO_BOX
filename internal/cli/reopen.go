package cli

import (
	"path/filepath"
	"strings"
)

// reopenedEnv marks the Bento that OpenInTerminal starts in a terminal
// window, so that it keeps the window on screen when it is done.
const reopenedEnv = "BENTO_REOPENED_IN_TERMINAL"

// reopenedInTerminal is true in the Bento that OpenInTerminal started.
var reopenedInTerminal bool

// inputKind says where standard input comes from.
type inputKind int

const (
	inputTerminal inputKind = iota
	inputFed                // a pipe, file or socket: something is feeding Bento input
	inputNone               // /dev/null or closed: what a file manager gives a program
)

// launch describes how Bento was started.
type launch struct {
	args           []string
	input          inputKind
	outputTerminal bool // standard output or standard error is a terminal
	reopened       bool // this Bento was started by OpenInTerminal
	getenv         func(string) string
}

// startedByFileManager reports whether Bento was opened from a file manager
// on a Linux desktop, by double-clicking it: no arguments, no terminal, nothing
// on standard input, and a graphical session. Run like that, Bento would ask
// its questions where nobody can see them. Anything else (a terminal, a
// script, a pipe, an argument) means someone started it on purpose.
func (l launch) startedByFileManager() bool {
	if len(l.args) > 0 || l.input != inputNone || l.outputTerminal || l.reopened {
		return false
	}
	return l.getenv("DISPLAY") != "" || l.getenv("WAYLAND_DISPLAY") != ""
}

// A terminalEmulator is a program that opens a window running a command.
type terminalEmulator struct {
	name string
	argv func(command []string) []string
}

// remaining builds the arguments of a terminal that takes the command and
// its arguments as the rest of its own, after the given flags.
func remaining(flags ...string) func([]string) []string {
	return func(command []string) []string {
		return append(append([]string{}, flags...), command...)
	}
}

// oneString builds the arguments of a terminal that takes the whole command
// as a single string, which it splits the way a shell would.
func oneString(flag string) func([]string) []string {
	return func(command []string) []string {
		return []string{flag, shellQuote(command)}
	}
}

// terminalEmulators lists the terminals Bento knows how to open a window
// with, most generic first.
var terminalEmulators = []terminalEmulator{
	// The freedesktop.org launcher: whichever terminal the user prefers.
	{"xdg-terminal-exec", remaining()},
	// Debian's and Ubuntu's system-wide choice.
	{"x-terminal-emulator", remaining("-e")},
	{"ptyxis", oneString("-x")}, // GNOME on Fedora 41+ and Ubuntu 25.10+
	{"kgx", remaining("--")},    // GNOME Console
	{"gnome-terminal", remaining("--")},
	{"konsole", remaining("-e")},
	{"xfce4-terminal", remaining("-x")},
	{"mate-terminal", remaining("-x")},
	{"io.elementary.terminal", remaining("-x")},
	{"qterminal", oneString("-e")},
	{"lxterminal", oneString("-e")},
	{"tilix", oneString("-e")},
	{"terminator", remaining("-x")},
	{"alacritty", remaining("-e")},
	{"kitty", remaining()},
	{"wezterm", remaining("start", "--")},
	{"foot", remaining()},
	{"ghostty", remaining("-e")},
	{"xterm", remaining("-e")},
	{"urxvt", remaining("-e")},
}

// desktopTerminals names each desktop's own terminal, by the desktop's name
// in XDG_CURRENT_DESKTOP, lower-cased.
var desktopTerminals = map[string][]string{
	"gnome":      {"ptyxis", "kgx", "gnome-terminal"},
	"kde":        {"konsole"},
	"xfce":       {"xfce4-terminal"},
	"mate":       {"mate-terminal"},
	"x-cinnamon": {"gnome-terminal"},
	"budgie":     {"tilix", "gnome-terminal"},
	"pantheon":   {"io.elementary.terminal"},
	"lxqt":       {"qterminal"},
	"lxde":       {"lxterminal"},
}

// terminalCommands returns, best first, the command lines that would open a
// terminal window running command: the user's own $TERMINAL, then the
// freedesktop.org launcher, then the desktop's own terminal, then any other.
// Only terminals that are installed are included.
func terminalCommands(command []string, getenv func(string) string, lookPath func(string) (string, error)) [][]string {
	var names []string
	if preferred := filepath.Base(getenv("TERMINAL")); preferred != "." && preferred != "/" {
		names = append(names, preferred)
	}
	names = append(names, "xdg-terminal-exec")
	for _, desktop := range strings.Split(getenv("XDG_CURRENT_DESKTOP"), ":") {
		names = append(names, desktopTerminals[strings.ToLower(desktop)]...)
	}
	for _, emulator := range terminalEmulators {
		names = append(names, emulator.name)
	}

	seen := map[string]bool{}
	var commands [][]string
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		emulator, known := findEmulator(name)
		if !known {
			continue
		}
		path, err := lookPath(name)
		if err != nil {
			continue
		}
		commands = append(commands, append([]string{path}, emulator.argv(command)...))
	}
	return commands
}

func findEmulator(name string) (terminalEmulator, bool) {
	for _, emulator := range terminalEmulators {
		if emulator.name == name {
			return emulator, true
		}
	}
	return terminalEmulator{}, false
}

// shellQuote joins a command into one string that a POSIX shell, or GLib's
// g_shell_parse_argv, splits back into the same arguments.
func shellQuote(command []string) string {
	quoted := make([]string, len(command))
	for i, argument := range command {
		quoted[i] = "'" + strings.ReplaceAll(argument, "'", `'\''`) + "'"
	}
	return strings.Join(quoted, " ")
}
