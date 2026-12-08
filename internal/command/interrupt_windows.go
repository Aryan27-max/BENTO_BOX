//go:build windows

package command

import "os"

// interrupt stops a process. Windows cannot deliver an interrupt to another
// process's console from here, so the only option is to terminate it.
func interrupt(process *os.Process) error {
	if process == nil {
		return nil
	}
	return process.Kill()
}
