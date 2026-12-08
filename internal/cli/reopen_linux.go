//go:build linux

package cli

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// OpenInTerminal handles Bento being double-clicked in a Linux file manager.
// File managers run programs without a terminal, so Bento opens a terminal
// window, runs itself in it, and reports true: this copy has nothing left to
// do. In any other case it reports false and Bento runs where it is.
func OpenInTerminal(args []string) bool {
	reopened := os.Getenv(reopenedEnv) == "1"
	// Not for the programs Bento runs.
	_ = os.Unsetenv(reopenedEnv)
	reopenedInTerminal = reopened
	if reopened && IsTerminal(os.Stdout) {
		// Name the window, which would otherwise be titled /usr/bin/env.
		fmt.Fprint(os.Stdout, "\x1b]0;Bento Box\x07")
	}

	started := launch{
		args:           args,
		input:          inputKindOf(os.Stdin),
		outputTerminal: IsTerminal(os.Stdout) || IsTerminal(os.Stderr),
		reopened:       reopened,
		getenv:         os.Getenv,
	}
	if !started.startedByFileManager() {
		return false
	}

	executable, err := os.Executable()
	if err != nil {
		return false
	}
	env, err := exec.LookPath("env")
	if err != nil {
		env = "/usr/bin/env"
	}
	command := []string{env, reopenedEnv + "=1", executable}
	for _, terminal := range terminalCommands(command, os.Getenv, exec.LookPath) {
		if startTerminal(terminal) {
			return true
		}
	}

	message := fmt.Sprintf("Bento needs a terminal, and none could be opened. Open one and run:\n  %s", executable)
	fmt.Fprintln(os.Stderr, "bento: "+message)
	if notify, err := exec.LookPath("notify-send"); err == nil {
		_ = exec.Command(notify, "--app-name=Bento Box", "Bento Box", message).Run()
	}
	return true
}

// inputKindOf says where f, standard input, comes from.
func inputKindOf(f *os.File) inputKind {
	if IsTerminal(f) {
		return inputTerminal
	}
	info, err := f.Stat()
	if err != nil {
		return inputNone
	}
	if info.Mode()&os.ModeCharDevice != 0 {
		return inputNone // /dev/null
	}
	return inputFed
}

// startTerminal starts a terminal window, detached from this process, and
// reports whether it came up. A terminal that is missing a display or a
// service exits with an error at once; one that works keeps running or, like
// gnome-terminal, hands the window to its server and exits cleanly.
func startTerminal(argv []string) bool {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return false
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case err := <-exited:
		return err == nil
	case <-time.After(2 * time.Second):
		return true
	}
}
