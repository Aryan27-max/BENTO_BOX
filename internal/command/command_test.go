package command

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"
)

func requireUnix(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX shell")
	}
}

func TestRunReportsExitCodesAsData(t *testing.T) {
	requireUnix(t)
	result, err := NewSystemRunner().Run(context.Background(), Spec{Name: "sh", Args: []string{"-c", "echo out; echo err >&2; exit 3"}})
	if err != nil {
		t.Fatalf("a non-zero exit is not an error: %v", err)
	}
	if result.ExitCode != 3 || strings.TrimSpace(result.Stdout) != "out" || strings.TrimSpace(result.Stderr) != "err" {
		t.Errorf("result = %+v", result)
	}
}

func TestRunReportsAMissingProgram(t *testing.T) {
	_, err := NewSystemRunner().Run(context.Background(), Spec{Name: "bento-no-such-program"})
	if err == nil {
		t.Fatal("a program that cannot start must be an error")
	}
}

// TestBackgroundChildDoesNotHangTheRun: a tool that starts a daemon which
// inherits its output pipe used to block Bento until the daemon exited.
func TestBackgroundChildDoesNotHangTheRun(t *testing.T) {
	requireUnix(t)
	runner := &SystemRunner{GracePeriod: 200 * time.Millisecond}

	started := time.Now()
	result, err := runner.Run(context.Background(), Spec{Name: "sh", Args: []string{"-c", "sleep 30 & echo started"}})
	if err != nil {
		t.Fatalf("the command itself succeeded: %v", err)
	}
	if !result.Success() || !strings.Contains(result.Stdout, "started") {
		t.Errorf("result = %+v", result)
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Errorf("Run waited %s for a background process", elapsed)
	}
}

// TestCancellationAsksBeforeKilling: a cancelled command first receives an
// interrupt it can clean up after, the way a package manager needs to.
func TestCancellationAsksBeforeKilling(t *testing.T) {
	requireUnix(t)
	runner := &SystemRunner{GracePeriod: 5 * time.Second}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(300*time.Millisecond, cancel)

	started := time.Now()
	result, err := runner.Run(ctx, Spec{Name: "sh", Args: []string{"-c", `trap 'echo cleaned up; exit 130' INT; while :; do sleep 0.05; done`}})
	if err == nil {
		t.Fatal("a cancelled command must report the cancellation")
	}
	if !strings.Contains(result.Stdout, "cleaned up") {
		t.Errorf("the command never got the chance to clean up: %+v", result)
	}
	if elapsed := time.Since(started); elapsed > 4*time.Second {
		t.Errorf("an interrupted command took %s to stop; it should not need the kill", elapsed)
	}
}

func TestTimeoutIsReported(t *testing.T) {
	requireUnix(t)
	runner := &SystemRunner{GracePeriod: 200 * time.Millisecond}
	result, err := runner.Run(context.Background(), Spec{Name: "sleep", Args: []string{"30"}, Timeout: 200 * time.Millisecond})
	if err == nil || !result.TimedOut {
		t.Errorf("result = %+v, err = %v; want a timeout", result, err)
	}
}
