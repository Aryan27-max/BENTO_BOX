//go:build windows

package cli

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var procGetConsoleProcessList = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleProcessList")

// ownsConsole reports whether Bento is the only program attached to its
// console window. That is what double-clicking bento.exe gives it: Windows
// opens a console for Bento alone and closes it the moment Bento exits,
// report and all. Started from PowerShell or cmd, the shell is attached too.
func ownsConsole() bool {
	if procGetConsoleProcessList.Find() != nil {
		return false
	}
	ids := make([]uint32, 4)
	count, _, _ := procGetConsoleProcessList.Call(uintptr(unsafe.Pointer(&ids[0])), uintptr(len(ids)))
	return count == 1
}
