//go:build !windows

package command

import "os"

// interrupt asks a process to stop the way a terminal would, giving it the
// chance to clean up. exec kills it outright if it has not exited by the end
// of GracePeriod.
func interrupt(process *os.Process) error {
	if process == nil {
		return nil
	}
	return process.Signal(os.Interrupt)
}
