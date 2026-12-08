package cli

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/Aryan27-max/bento-box/internal/command"
)

// sudoKeepAlive is how often Bento refreshes sudo's cached credentials while
// it works. sudo's default timeout is five minutes (fifteen on some systems),
// and a cargo build of Foundry takes far longer than that; without a refresh
// every privileged step after the first few minutes would fail.
const sudoKeepAlive = 60 * time.Second

// privilegeSession makes sure privileged installs can actually run.
//
// Package installs go through `sudo -n`, which fails immediately instead of
// prompting: a password prompt hidden behind captured output would look like
// a hang. So Bento asks for the password exactly once, up front and in the
// open, with `sudo -v`, and then keeps the credentials fresh in the
// background for the rest of the run. The returned function stops the
// refresher.
func privilegeSession(ctx context.Context, runner command.Runner, interactive bool, output io.Writer, style Style) (stop func(), ok bool) {
	stop = func() {}

	if !command.Available(runner, "sudo") {
		fmt.Fprintf(output, "%s %s\n\n", style.Yellow(symbolWarn),
			"Some installations need root privileges, but sudo is not installed. Those steps will fail; re-run Bento as root to perform them.")
		return stop, false
	}

	// Already authorised: a cached timestamp or a NOPASSWD rule.
	if probe, err := runner.Run(ctx, command.Spec{Name: "sudo", Args: []string{"-n", "true"}, AllowFailure: true}); err == nil && probe.Success() {
		return keepSudoAlive(ctx, runner), true
	}

	if !interactive {
		fmt.Fprintf(output, "%s %s\n\n", style.Yellow(symbolWarn),
			"Some installations need sudo, which needs a password, and there is no terminal to ask for it on. Run `sudo -v` immediately before Bento, or run Bento as root; until then those steps will fail.")
		return stop, false
	}

	fmt.Fprintf(output, "%s\n", style.Dim("Authorising sudo for this run."))
	result, err := runner.Run(ctx, command.Spec{Name: "sudo", Args: []string{"-v"}, Interactive: true, AllowFailure: true})
	if err != nil || !result.Success() {
		fmt.Fprintf(output, "%s %s\n\n", style.Yellow(symbolWarn),
			"sudo did not authorise Bento. Installations that need root privileges will be reported as failed; everything else will still run.")
		return stop, false
	}
	fmt.Fprintln(output)
	return keepSudoAlive(ctx, runner), true
}

func keepSudoAlive(ctx context.Context, runner command.Runner) func() {
	ctx, cancel := context.WithCancel(ctx)
	go func() {
		ticker := time.NewTicker(sudoKeepAlive)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_, _ = runner.Run(ctx, command.Spec{Name: "sudo", Args: []string{"-n", "-v"}, AllowFailure: true})
			}
		}
	}()
	return cancel
}
