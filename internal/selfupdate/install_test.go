package selfupdate

import (
	"context"
	"crypto/rand"
	"errors"
	"maps"
	"os"
	"path/filepath"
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
