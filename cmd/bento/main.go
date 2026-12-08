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

	os.Exit(cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}
