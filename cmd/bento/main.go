// Command bento turns a fresh machine into a developer machine.
//
// Bento is written in Go, but Go is a build-time dependency only. The released
// binaries are self-contained: a user downloads one file, runs it, and needs
// no runtime, interpreter or toolchain of any kind installed first.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"

	"github.com/Aryan27-max/bento-box/internal/cli"
)

func main() {
	// Double-clicked in a Linux file manager, Bento has no terminal: it opens
	// one, runs itself there, and this copy is done.
	if cli.OpenInTerminal(os.Args[1:]) {
		return
	}

	// The first Ctrl+C stops Bento in an orderly way: the command that is
	// running is asked to stop and given a grace period to clean up (so a
	// package manager is not killed while writing its database), nothing new
	// is started, and the report still records what happened. A second
	// Ctrl+C restores the default behaviour and quits immediately.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	go func() {
		<-ctx.Done()
		stop()
		fmt.Fprintln(os.Stderr, "\nInterrupted. Stopping after the current step; press Ctrl+C again to quit immediately.")
	}()

	code := cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr)

	// Started by double-clicking bento.exe, Bento has a console window of
	// its own, which Windows closes the moment Bento exits; so is the window
	// OpenInTerminal opens on Linux. Keep it open until the report has been
	// read; Ctrl+C now simply quits. (Calling stop would cancel ctx and
	// announce an interruption that never came.)
	signal.Reset(os.Interrupt)
	cli.HoldWindow(os.Stdin, os.Stdout)
	os.Exit(code)
}
