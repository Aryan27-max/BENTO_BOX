package cli

import (
	"errors"
	"reflect"
	"testing"
)

func envOf(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

// installed pretends that exactly the named programs are on PATH, in /usr/bin.
func installed(names ...string) func(string) (string, error) {
	return func(name string) (string, error) {
		for _, n := range names {
			if n == name {
				return "/usr/bin/" + name, nil
			}
		}
		return "", errors.New("not found")
	}
}

func TestDoubleClickOnALinuxDesktopOpensATerminal(t *testing.T) {
	for _, display := range []string{"DISPLAY", "WAYLAND_DISPLAY"} {
		started := launch{input: inputNone, getenv: envOf(map[string]string{display: ":0"})}
		if !started.startedByFileManager() {
			t.Errorf("with %s set, a double-click should open a terminal", display)
		}
	}
}

func TestBentoStartedOnPurposeStaysWhereItIs(t *testing.T) {
	desktop := envOf(map[string]string{"DISPLAY": ":0"})
	cases := map[string]launch{
		"with arguments":         {args: []string{"--version"}, input: inputNone, getenv: desktop},
		"from a terminal":        {input: inputTerminal, getenv: desktop},
		"fed by a pipe":          {input: inputFed, getenv: desktop},
		"writing to a terminal":  {input: inputNone, outputTerminal: true, getenv: desktop},
		"without a desktop":      {input: inputNone, getenv: envOf(nil)},
		"in the window it opens": {input: inputNone, reopened: true, getenv: desktop},
	}
	for name, started := range cases {
		if started.startedByFileManager() {
			t.Errorf("%s: Bento should not open a terminal", name)
		}
	}
}

var bentoInTerminal = []string{"/usr/bin/env", reopenedEnv + "=1", "/home/sam/Downloads/bento"}

func TestTheDesktopsOwnTerminalComesBeforeOthers(t *testing.T) {
	got := terminalCommands(bentoInTerminal,
		envOf(map[string]string{"XDG_CURRENT_DESKTOP": "KDE"}),
		installed("xterm", "x-terminal-emulator", "konsole"))
	want := [][]string{
		{"/usr/bin/konsole", "-e", "/usr/bin/env", reopenedEnv + "=1", "/home/sam/Downloads/bento"},
		{"/usr/bin/x-terminal-emulator", "-e", "/usr/bin/env", reopenedEnv + "=1", "/home/sam/Downloads/bento"},
		{"/usr/bin/xterm", "-e", "/usr/bin/env", reopenedEnv + "=1", "/home/sam/Downloads/bento"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestUbuntusGnomeUsesAGnomeTerminal(t *testing.T) {
	got := terminalCommands(bentoInTerminal,
		envOf(map[string]string{"XDG_CURRENT_DESKTOP": "ubuntu:GNOME"}),
		installed("xterm", "gnome-terminal"))
	if len(got) != 2 || got[0][0] != "/usr/bin/gnome-terminal" || got[0][1] != "--" {
		t.Errorf("got %q, want gnome-terminal -- first", got)
	}
}

func TestTheUsersTerminalComesFirst(t *testing.T) {
	got := terminalCommands(bentoInTerminal,
		envOf(map[string]string{"TERMINAL": "/usr/local/bin/kitty", "XDG_CURRENT_DESKTOP": "GNOME"}),
		installed("gnome-terminal", "kitty", "xdg-terminal-exec"))
	var order []string
	for _, command := range got {
		order = append(order, command[0])
	}
	want := []string{"/usr/bin/kitty", "/usr/bin/xdg-terminal-exec", "/usr/bin/gnome-terminal"}
	if !reflect.DeepEqual(order, want) {
		t.Errorf("order = %q, want %q", order, want)
	}
}

func TestAnUnknownTerminalSettingIsIgnored(t *testing.T) {
	got := terminalCommands(bentoInTerminal,
		envOf(map[string]string{"TERMINAL": "my-own-terminal"}),
		installed("my-own-terminal", "xterm"))
	if len(got) != 1 || got[0][0] != "/usr/bin/xterm" {
		t.Errorf("got %q, want only xterm", got)
	}
}

func TestNoTerminalInstalledGivesNothingToTry(t *testing.T) {
	if got := terminalCommands(bentoInTerminal, envOf(nil), installed()); len(got) != 0 {
		t.Errorf("got %q, want nothing", got)
	}
}

func TestTerminalsThatTakeOneStringGetItQuoted(t *testing.T) {
	command := []string{"/usr/bin/env", reopenedEnv + "=1", "/home/sam/My Downloads/sam's/bento"}
	got := terminalCommands(command, envOf(nil), installed("lxterminal"))
	want := [][]string{{"/usr/bin/lxterminal", "-e",
		`'/usr/bin/env' '` + reopenedEnv + `=1' '/home/sam/My Downloads/sam'\''s/bento'`}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestEveryDesktopTerminalIsOneBentoKnows(t *testing.T) {
	for desktop, names := range desktopTerminals {
		for _, name := range names {
			if _, known := findEmulator(name); !known {
				t.Errorf("%s names %s, which is not in terminalEmulators", desktop, name)
			}
		}
	}
}
