package main

import (
	"os"
	"syscall"
)

// attachConsole joins the console of the program that started this one (the
// pail launcher, or a shell): a program of the GUI subsystem starts without
// one. Standard streams that were not handed over become the console's;
// those that were, a file or a pipe, stay.
func attachConsole() {
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	kernel32.NewProc("AttachConsole").Call(uintptr(0xFFFFFFFF)) // ATTACH_PARENT_PROCESS
	setStdHandle := kernel32.NewProc("SetStdHandle")
	for _, s := range []struct {
		id         int
		name, path string
		f          **os.File
	}{
		{syscall.STD_INPUT_HANDLE, "CONIN$", "/dev/stdin", &os.Stdin},
		{syscall.STD_OUTPUT_HANDLE, "CONOUT$", "/dev/stdout", &os.Stdout},
		{syscall.STD_ERROR_HANDLE, "CONOUT$", "/dev/stderr", &os.Stderr},
	} {
		h, _ := syscall.GetStdHandle(s.id)
		if t, _ := syscall.GetFileType(h); h == 0 || h == syscall.InvalidHandle || t == syscall.FILE_TYPE_UNKNOWN {
			// Not handed over, and attaching gave none: open the console.
			f, err := os.OpenFile(s.name, os.O_RDWR, 0)
			if err != nil {
				continue
			}
			setStdHandle.Call(uintptr(uint32(s.id)), f.Fd())
			*s.f = f
		} else if uintptr(h) != (*s.f).Fd() {
			// Attaching set a handle that the os package has not seen.
			*s.f = os.NewFile(uintptr(h), s.path)
		}
	}
}
