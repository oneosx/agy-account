//go:build linux || darwin

package main

import (
	"os"
	"syscall"
	"unsafe"
)

func terminalNeedsCarriageReturn(file *os.File) bool {
	var mode syscall.Termios
	_, _, err := syscall.Syscall(syscall.SYS_IOCTL, file.Fd(), terminalGetAttributes, uintptr(unsafe.Pointer(&mode)))
	const translatesNewline = syscall.OPOST | syscall.ONLCR
	return err == 0 && mode.Oflag&translatesNewline != translatesNewline
}
