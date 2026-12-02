//go:build windows

package client

import (
	"os"

	"golang.org/x/sys/windows"
)

// enableANSI turns on escape-sequence handling in the Windows console so the
// progress display can move the cursor.
func enableANSI() {
	stdout := windows.Handle(os.Stdout.Fd())
	var mode uint32
	if err := windows.GetConsoleMode(stdout, &mode); err != nil {
		return
	}
	_ = windows.SetConsoleMode(stdout, mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING)
}
