package winenv

import (
	"fmt"
	"os"
	"testing"

	"golang.org/x/sys/windows/registry"
)

func TestSyncAppVersion(t *testing.T) {
	key := fmt.Sprintf(`Software\PailTest\app-%d`, os.Getpid())
	if SyncAppVersion(key, `C:\Apps\Pail`, "1.2.3") {
		t.Fatal("changed an entry that is not there")
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, key, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		k.Close()
		registry.DeleteKey(registry.CURRENT_USER, key)
		registry.DeleteKey(registry.CURRENT_USER, `Software\PailTest`)
	}()
	k.SetStringValue("InstallLocation", `C:\Apps\Pail`)
	k.SetStringValue("DisplayVersion", "1.2.2")

	if SyncAppVersion(key, `D:\Elsewhere`, "1.2.3") {
		t.Fatal("changed the entry of another copy")
	}
	if !SyncAppVersion(key, `c:\apps\pail\`, "1.2.3") {
		t.Fatal("did not change the entry")
	}
	if v, _, _ := k.GetStringValue("DisplayVersion"); v != "1.2.3" {
		t.Fatalf("DisplayVersion is %q", v)
	}
	if SyncAppVersion(key, `C:\Apps\Pail`, "1.2.3") {
		t.Fatal("changed an entry that is right")
	}
}
