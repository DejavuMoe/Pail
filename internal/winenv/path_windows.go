package winenv

import (
	"errors"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows/registry"
)

// UserKey is the registry key, under HKEY_CURRENT_USER, of the environment
// variables of the user.
const UserKey = "Environment"

// AddToPath puts dir at the end of the Path under key (UserKey) unless it is
// there, and tells the running programs, so that terminals opened from then
// on find it.
func AddToPath(key, dir string) error { return edit(key, dir, addEntry) }

// RemoveFromPath takes dir off the Path under key.
func RemoveFromPath(key, dir string) error { return edit(key, dir, removeEntry) }

func edit(key, dir string, change func(path, dir string) (string, bool)) error {
	if dir == "" {
		return errors.New("no folder")
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, key, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	// The value as it is written, variables such as %USERPROFILE% unexpanded,
	// and of the type it has: one that is expanded stays so.
	path, typ, err := k.GetStringValue("Path")
	if errors.Is(err, registry.ErrNotExist) {
		path, typ, err = "", registry.EXPAND_SZ, nil
	}
	if err != nil {
		return err
	}
	next, changed := change(path, dir)
	if !changed {
		return nil
	}
	if typ == registry.SZ {
		err = k.SetStringValue("Path", next)
	} else {
		err = k.SetExpandStringValue("Path", next)
	}
	if err != nil {
		return err
	}
	if key == UserKey {
		announce()
	}
	return nil
}

// announce tells the top-level windows that the environment changed
// (WM_SETTINGCHANGE), which Explorer passes on to the programs it starts. A
// window that does not answer is given up on after a second.
func announce() {
	const (
		hwndBroadcast   = 0xffff
		wmSettingChange = 0x001A
		smtoAbortIfHung = 0x0002
	)
	what, _ := syscall.UTF16PtrFromString("Environment")
	var result uintptr
	syscall.NewLazyDLL("user32.dll").NewProc("SendMessageTimeoutW").Call(
		hwndBroadcast, wmSettingChange, 0, uintptr(unsafe.Pointer(what)), smtoAbortIfHung, 1000, uintptr(unsafe.Pointer(&result)))
}
