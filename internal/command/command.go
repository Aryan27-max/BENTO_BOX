// Package command provides the single abstraction through which Bento executes
// external programs. Nothing else in the codebase is allowed to call os/exec
// directly: routing every invocation through a Runner keeps execution
// traceable, loggable, timeout-bounded and — most importantly — mockable in
// unit tests so that `go test ./...` never touches the real system.
package command

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

// DefaultTimeout bounds any command that does not specify its own timeout.
// Package-manager installs are slow, so this is generous rather than tight.
const DefaultTimeout = 30 * time.Minute

// Spec describes a single external command invocation.
type Spec struct {
	// Name is the executable to run (resolved via PATH unless absolute).
	Name string
	// Args are passed to the executable verbatim; they are never shell-expanded
	// because Bento does not run commands through a shell.
	Args []string
	// Dir is the working directory. Empty means "inherit".
	Dir string
	// Env holds additional KEY=VALUE pairs layered on top of the parent
	// environment. It does not replace the parent environment.
	Env []string
	// Stdin, when non-empty, is written to the process's standard input.
	Stdin string
	// Timeout overrides DefaultTimeout when non-zero.
	Timeout time.Duration
	// Stream, when non-nil, receives combined output as it is produced. The
	// captured Result still contains the full output.
	Stream io.Writer
	// AllowFailure marks a command whose non-zero exit is an expected outcome
	// (probes, "is it installed?" checks) rather than an error condition. It is
	// advisory metadata for the logger; Run reports the exit code either way.
	AllowFailure bool
	// Interactive connects the command to Bento's own terminal instead of
	// capturing its output, for the rare command that must talk to the user
	// directly — `sudo -v` asking for a password is the reason this exists.
	// Nothing is captured, so Result.Stdout and Result.Stderr stay empty.
	Interactive bool
}

// GracePeriod is how long a cancelled command is given to exit after being
// asked to stop, before it is killed outright. A package manager interrupted
// mid-transaction needs a moment to release its lock and leave its database
// consistent; killing it instantly is how a machine ends up with a half
// configured package.
const GracePeriod = 15 * time.Second

// String renders the invocation for logs. Arguments are shown space-separated;
// this is a display form, not something that can be pasted into a shell safely.
func (s Spec) String() string {
	if len(s.Args) == 0 {
		return s.Name
	}
	return s.Name + " " + strings.Join(s.Args, " ")
}

// Result captures everything observed about a finished command.
type Result struct {
	Command  string
	Stdout   string
	Stderr   string
	ExitCode int
	Duration time.Duration
	// TimedOut reports that the command was killed because it exceeded its
	// timeout rather than exiting on its own.
	TimedOut bool
}

// Success reports whether the command exited cleanly.
func (r Result) Success() bool { return r.ExitCode == 0 && !r.TimedOut }

// Output returns stdout with surrounding whitespace removed, falling back to
// stderr when stdout is empty. Many tools (notably `java -version`) report
// their version on stderr.
func (r Result) Output() string {
	if out := strings.TrimSpace(r.Stdout); out != "" {
		return out
	}
	return strings.TrimSpace(r.Stderr)
}

// ErrNotFound is returned by LookPath when an executable is not on PATH.
var ErrNotFound = errors.New("executable not found")

// Runner executes commands and resolves executables. Production code uses
// SystemRunner; tests use Mock.
type Runner interface {
	// Run executes the spec. A non-zero exit code is reported in the Result and
	// is not an error: only failure to start, context cancellation and timeouts
	// produce a non-nil error.
	Run(ctx context.Context, spec Spec) (Result, error)
	// LookPath resolves an executable name to an absolute path, returning a
	// wrapped ErrNotFound when it is not available.
	LookPath(name string) (string, error)
}

// SystemRunner is the real Runner, backed by os/exec.
type SystemRunner struct {
	// Observer, when non-nil, is invoked after every command with the spec and
	// its result. The logger uses this to record an audit trail.
	Observer func(Spec, Result)
	// GracePeriod overrides the package-level GracePeriod when non-zero.
	GracePeriod time.Duration
}

// NewSystemRunner returns a Runner that executes commands on this machine.
func NewSystemRunner() *SystemRunner { return &SystemRunner{} }

// Run implements Runner.
func (r *SystemRunner) Run(ctx context.Context, spec Spec) (Result, error) {
	timeout := spec.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, spec.Name, spec.Args...)
	cmd.Dir = spec.Dir
	if len(spec.Env) > 0 {
		// exec keeps the last value of a duplicated key (case-insensitively on
		// Windows), so a PATH supplied here overrides the inherited one.
		cmd.Env = append(os.Environ(), spec.Env...)
	}
	if spec.Stdin != "" {
		cmd.Stdin = strings.NewReader(spec.Stdin)
	}
	// Cancellation asks the process to stop before forcing it, so that a
	// package manager is not killed in the middle of writing its database.
	cmd.Cancel = func() error { return interrupt(cmd.Process) }
	cmd.WaitDelay = GracePeriod
	if r.GracePeriod > 0 {
		cmd.WaitDelay = r.GracePeriod
	}

	var stdout, stderr bytes.Buffer
	switch {
	case spec.Interactive:
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stderr
		cmd.Stderr = os.Stderr
	case spec.Stream != nil:
		cmd.Stdout = io.MultiWriter(&stdout, spec.Stream)
		cmd.Stderr = io.MultiWriter(&stderr, spec.Stream)
	default:
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
	}

	start := time.Now()
	err := cmd.Run()
	result := Result{
		Command:  spec.String(),
		Stdout:   stdout.String(),
		Stderr:   stderr.String(),
		Duration: time.Since(start),
	}

	if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil && ctx.Err() == nil {
		// The program exited, but something it started in the background is
		// still holding its output open (a daemon, typically). Its own exit
		// status is the answer; waiting for the background process would
		// hang Bento indefinitely.
		err = nil
		if code := cmd.ProcessState.ExitCode(); code != 0 {
			result.ExitCode = code
		}
	}

	switch {
	case err == nil:
		// ExitCode may already be set by the wait-delay case above.
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		result.TimedOut = true
		result.ExitCode = -1
		err = fmt.Errorf("command %q timed out after %s", spec.String(), timeout)
	case errors.Is(ctx.Err(), context.Canceled):
		result.ExitCode = -1
		err = fmt.Errorf("command %q canceled: %w", spec.String(), ctx.Err())
	default:
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			// A non-zero exit is data, not an error: callers decide what it means.
			result.ExitCode = exitErr.ExitCode()
			err = nil
		} else {
			result.ExitCode = -1
			err = fmt.Errorf("failed to start %q: %w", spec.String(), err)
		}
	}

	if r.Observer != nil {
		r.Observer(spec, result)
	}
	return result, err
}

// LookPath implements Runner.
func (r *SystemRunner) LookPath(name string) (string, error) {
	path, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("%q: %w", name, ErrNotFound)
	}
	return path, nil
}

// Available reports whether an executable can be resolved on PATH. It is the
// cheapest possible presence check and never runs the program.
func Available(r Runner, name string) bool {
	_, err := r.LookPath(name)
	return err == nil
}
