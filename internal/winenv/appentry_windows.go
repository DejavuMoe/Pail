package winenv

import (
	"strings"

	"golang.org/x/sys/windows/registry"
)

// AppKey is the registry key, under HKEY_CURRENT_USER, of the entry the
// installer makes for Pail in Settings > Apps.
const AppKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\Pail`

// SyncAppVersion writes version to the entry under key (AppKey) when the entry
// is of the copy installed in dir and names another version: Pail updates
// itself without the installer, which wrote the version there. It reports
// whether it changed the entry.
func SyncAppVersion(key, dir, version string) bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, key, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return false // not installed with the installer
	}
	defer k.Close()
	where, _, err := k.GetStringValue("InstallLocation")
	if err != nil || !strings.EqualFold(strings.TrimRight(where, `\`), strings.TrimRight(dir, `\`)) {
		return false
	}
	if shown, _, err := k.GetStringValue("DisplayVersion"); err == nil && shown == version {
		return false
	}
	return k.SetStringValue("DisplayVersion", version) == nil
}
