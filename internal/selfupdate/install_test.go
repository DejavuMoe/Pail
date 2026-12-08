package selfupdate

import (
	"context"
	"crypto/rand"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"testing"

	"github.com/DejavuMoe/Pail/internal/updatefmt"
)

// A cancel that lands after the verified payload is on disk, on the last
// progress callback, stops the install before the commit boundary: nothing of
// the installation is replaced, on the full-package and the delta path alike.
func TestInstallCancellationBeforeCommit(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("macOS stages the bundle after exit; the commit check is shared")
	}
	noRetries(t)
	for _, withDelta := range []bool{false, true} {
		t.Run(map[bool]string{false: "archive", true: "delta"}[withDelta], func(t *testing.T) {
			r := newTestRelease(t)
			r.serve(t, SourceGitHub, false)
			base := r.sources[SourceGitHub].URL + "/"

			noise := make([]byte, 64<<10)
			rand.Read(noise)
			cli, app := string(noise[:32<<10]), string(noise[32<<10:])
			oldApp := map[string]string{"pail": cli, "pail-desktop": app, "gone.txt": "old"}
			newApp := map[string]string{"pail": cli[:100] + "new" + cli[103:], "pail-desktop": app, "added.txt": "new"}
			work := t.TempDir()
			oldRef, newDir := filepath.Join(work, "old"), filepath.Join(work, "new")
			writeApp(t, oldRef, oldApp)
			writeApp(t, newDir, newApp)
			var deltas []updatefmt.Delta
			if withDelta {
				deltas = append(deltas, r.delta(t, base, "0.6.4", "0.7.0", oldRef, newDir))
			}
			r.publish(t, base, "0.7.0", newDir, deltas...)

			target := filepath.Join(t.TempDir(), "pail")
			writeApp(t, target, oldApp)
			before := readApp(t, target)

			u := r.updater("0.6.4", SourceGitHub)
			up, err := u.check(context.Background())
			if err != nil || up == nil {
				t.Fatalf("check: %+v, %v", up, err)
			}
			if up.Delta != withDelta {
				t.Fatalf("Delta = %v", up.Delta)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			err = installUpdate(ctx, nil, up.open, up.manifest, u.publicKey(), u.Current, target, func(done, total int64) {
				if done == total {
					cancel() // the payload is complete and verified next
				}
			})
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want context.Canceled", err)
			}
			if got := readApp(t, target); !maps.Equal(got, before) {
				t.Errorf("the installation changed: %v, was %v", keys(got), keys(before))
			}
			if es, _ := os.ReadDir(filepath.Dir(target)); len(es) != 1 {
				t.Errorf("left next to the app: %v", es)
			}
		})
	}
}

// The helper script of a macOS update names every program it runs by absolute
// path: a program of the same name earlier in the PATH the app was started
// with must not run in its place.
func TestInstallAfterExitUsesAbsolutePaths(t *testing.T) {
	for _, bare := range regexp.MustCompile(`(?m)(?:^|[;&|(]|\bdo|\bthen|\belse)\s*(sleep|mv|rm|kill|open)\b`).FindAllStringSubmatch(installAfterExit, -1) {
		if bare[1] != "kill" { // a builtin of the shell
			t.Errorf("%q is run by a bare name", bare[1])
		}
	}
	if _, err := os.Stat("/bin/sh"); err != nil || runtime.GOOS == "windows" {
		t.Skip("no /bin/sh")
	}
	for _, p := range []string{"/bin/sleep", "/bin/mv", "/bin/rm"} {
		if _, err := os.Stat(p); err != nil {
			t.Skip(p + " is not here")
		}
	}
	root := t.TempDir()
	fake := filepath.Join(root, "fake")
	marker := filepath.Join(root, "marker")
	if err := os.Mkdir(fake, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"sleep", "mv", "rm"} {
		script := "#!/bin/sh\necho " + name + " >> " + marker + "\n"
		if err := os.WriteFile(filepath.Join(fake, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	target, bundle, work := filepath.Join(root, "App"), filepath.Join(root, "New"), filepath.Join(root, "work")
	for dir, file := range map[string]string{target: "old", bundle: "new", work: ""} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if file != "" {
			if err := os.WriteFile(filepath.Join(dir, file), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	cmd := exec.Command("/bin/sh", "-c", installAfterExit, "pail-update", "2147483646", target, bundle, work)
	cmd.Env = []string{"PATH=" + fake}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if got, _ := os.ReadFile(marker); len(got) != 0 {
		t.Errorf("programs from the PATH ran: %q", got)
	}
	if _, err := os.Stat(filepath.Join(target, "new")); err != nil {
		t.Errorf("the new bundle is not in place: %v", err)
	}
	if _, err := os.Stat(work); !os.IsNotExist(err) {
		t.Errorf("the work folder was left: %v", err)
	}
}
