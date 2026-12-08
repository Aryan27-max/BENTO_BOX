package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/Aryan27-max/bento-box/internal/command"
)

func sudoCalls(runner *command.Mock) []command.Spec {
	var calls []command.Spec
	for _, call := range runner.Calls {
		if call.Name == "sudo" {
			calls = append(calls, call)
		}
	}
	return calls
}

func TestSudoAlreadyAuthorisedAsksNothing(t *testing.T) {
	runner := command.NewMock().AddPath("sudo", "/usr/bin/sudo").RespondOK("sudo -n true", "")
	var output bytes.Buffer

	stop, ok := privilegeSession(context.Background(), runner, true, &output, Style{})
	defer stop()
	if !ok {
		t.Fatal("cached credentials (or NOPASSWD) must be accepted")
	}
	for _, call := range sudoCalls(runner) {
		if call.Interactive {
			t.Errorf("asked for a password that was not needed: %s", call)
		}
	}
	if output.Len() != 0 {
		t.Errorf("nothing needs saying, got %q", output.String())
	}
}

// TestSudoAsksForThePasswordOnceInTheOpen: `sudo -v` runs attached to the
// terminal, because every install after it uses `sudo -n`, which cannot ask.
func TestSudoAsksForThePasswordOnceInTheOpen(t *testing.T) {
	runner := command.NewMock().AddPath("sudo", "/usr/bin/sudo").
		RespondFail("sudo -n true", 1, "sudo: a password is required").
		RespondOK("sudo -v", "")
	var output bytes.Buffer

	stop, ok := privilegeSession(context.Background(), runner, true, &output, Style{})
	defer stop()
	if !ok {
		t.Fatalf("authorised sudo was reported as failed: %q", output.String())
	}
	var prompts int
	for _, call := range sudoCalls(runner) {
		if call.String() == "sudo -v" {
			prompts++
			if !call.Interactive {
				t.Error("sudo -v must be attached to the terminal to ask for the password")
			}
		}
	}
	if prompts != 1 {
		t.Errorf("sudo -v ran %d times, want exactly once", prompts)
	}
}

func TestSudoRefusedIsReportedAndTheRunContinues(t *testing.T) {
	runner := command.NewMock().AddPath("sudo", "/usr/bin/sudo").
		RespondFail("sudo -n true", 1, "sudo: a password is required").
		RespondFail("sudo -v", 1, "sudo: 3 incorrect password attempts")
	var output bytes.Buffer

	stop, ok := privilegeSession(context.Background(), runner, true, &output, Style{})
	defer stop()
	if ok || !strings.Contains(output.String(), "did not authorise") {
		t.Errorf("ok = %v, output %q; want a warning that privileged steps will fail", ok, output.String())
	}
}

// TestSudoWithoutATerminalExplainsWhatToDo: with no terminal there is nowhere
// to ask, so Bento says how to authorise up front instead of hanging.
func TestSudoWithoutATerminalExplainsWhatToDo(t *testing.T) {
	runner := command.NewMock().AddPath("sudo", "/usr/bin/sudo").
		RespondFail("sudo -n true", 1, "sudo: a password is required")
	var output bytes.Buffer

	stop, ok := privilegeSession(context.Background(), runner, false, &output, Style{})
	defer stop()
	if ok || !strings.Contains(output.String(), "sudo -v") {
		t.Errorf("ok = %v, output %q; want guidance to run sudo -v first", ok, output.String())
	}
	for _, call := range sudoCalls(runner) {
		if call.Interactive {
			t.Errorf("tried to prompt without a terminal: %s", call)
		}
	}
}

func TestNoSudoIsReported(t *testing.T) {
	var output bytes.Buffer
	stop, ok := privilegeSession(context.Background(), command.NewMock(), true, &output, Style{})
	defer stop()
	if ok || !strings.Contains(output.String(), "sudo is not installed") {
		t.Errorf("ok = %v, output %q; want a warning that sudo is missing", ok, output.String())
	}
}
