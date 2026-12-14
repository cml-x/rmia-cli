package main

import (
	"os"

	"golang.org/x/sys/windows"
)

// showsColors turns on the escape sequences of the console, which an older Windows console
// leaves off; without them, the banner is drawn without colors.
func showsColors(f *os.File) bool {
	handle := windows.Handle(f.Fd())
	var mode uint32
	if windows.GetConsoleMode(handle, &mode) != nil {
		return false
	}
	return windows.SetConsoleMode(handle, mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING) == nil
}
