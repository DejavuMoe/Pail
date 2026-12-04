//go:build windows

// Command pail-launcher is pail.exe of the Windows releases. The command line
// tool is part of pail-desktop.exe, a program of the GUI subsystem: it has no
// console, and shells do not wait for it to end. This console program starts
// it as the command line tool with its own arguments, standard streams and
// console, waits, and exits with its exit code.
package main

import (
	"syscall"
	"unsafe"
)

const desktop = "pail-desktop.exe"

var (
	kernel32              = syscall.NewLazyDLL("kernel32.dll")
	getModuleFileName     = kernel32.NewProc("GetModuleFileNameW")
	setConsoleCtrlHandler = kernel32.NewProc("SetConsoleCtrlHandler")
)

func main() {
	// The desktop program next to this one.
	path := make([]uint16, 32768)
	n, _, _ := getModuleFileName.Call(0, uintptr(unsafe.Pointer(&path[0])), uintptr(len(path)))
	dir := path[:n]
	for len(dir) > 0 && dir[len(dir)-1] != '/' && dir[len(dir)-1] != 0x5c {
		dir = dir[:len(dir)-1]
	}
	name, _ := syscall.UTF16FromString(desktop)
	app := append(append([]uint16{}, dir...), name...)

	syscall.Setenv("PAIL_CLI", "1") // cliEnv of cmd/pail-desktop
	// The command line as it was typed, so that every argument arrives as it is.
	cmdline := syscall.GetCommandLine()
	si := syscall.StartupInfo{Flags: syscall.STARTF_USESTDHANDLES}
	si.Cb = uint32(unsafe.Sizeof(si))
	si.StdInput, _ = syscall.GetStdHandle(syscall.STD_INPUT_HANDLE)
	si.StdOutput, _ = syscall.GetStdHandle(syscall.STD_OUTPUT_HANDLE)
	si.StdErr, _ = syscall.GetStdHandle(syscall.STD_ERROR_HANDLE)
	var pi syscall.ProcessInformation
	if err := syscall.CreateProcess(&app[0], cmdline, nil, nil, true, 0, nil, nil, &si, &pi); err != nil {
		msg := []byte("pail: cannot start " + desktop + ", which belongs next to pail.exe: " + err.Error() + "\r\n")
		var written uint32
		syscall.WriteFile(si.StdErr, msg, &written, nil)
		syscall.ExitProcess(1)
	}
	// Ctrl-C is the tool's to handle; this program only waits for it. Set
	// after the tool started, which would inherit it.
	setConsoleCtrlHandler.Call(0, 1)
	syscall.WaitForSingleObject(pi.Process, syscall.INFINITE)
	var code uint32 = 1
	syscall.GetExitCodeProcess(pi.Process, &code)
	syscall.ExitProcess(code)
}
