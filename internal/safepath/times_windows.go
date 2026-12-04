//go:build windows

package safepath

import (
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// setTimes sets the access and modification time of f through its handle:
// by path, Windows opens and closes the file once more, which costs as much
// as creating it.
func setTimes(f *os.File, t time.Time) error {
	rc, err := f.SyscallConn()
	if err != nil {
		return err
	}
	ft := windows.NsecToFiletime(t.UnixNano())
	var serr error
	if err := rc.Control(func(fd uintptr) {
		serr = windows.SetFileTime(windows.Handle(fd), nil, &ft, &ft)
	}); err != nil {
		return err
	}
	return serr
}
