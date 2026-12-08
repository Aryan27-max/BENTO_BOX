package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestHeldWindowWaitsForEnter(t *testing.T) {
	var out bytes.Buffer
	holdWindow(true, strings.NewReader("\n"), &out)
	if !strings.Contains(out.String(), "Press Enter to close this window.") {
		t.Errorf("output = %q, want the prompt", out.String())
	}
}

func TestWindowIsNotHeldInATerminalTheUserOpened(t *testing.T) {
	var out bytes.Buffer
	holdWindow(false, strings.NewReader(""), &out)
	if out.Len() != 0 {
		t.Errorf("output = %q, want nothing", out.String())
	}
}
