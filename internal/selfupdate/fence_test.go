package selfupdate

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/DejavuMoe/Pail/internal/updatefmt"
)

// A quit that comes while the files of the installation are being swapped,
// between the rename that moves an entry aside and the one that puts the new
// entry in its place, waits for the swap: Close returns once the installation
// is whole again, the update in place or, when placing fails, the old version
// put back. A swap that has not begun is refused and changes nothing.
func TestFenceHoldsTheQuitUntilTheSwapEnds(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("macOS replaces the app bundle after exit")
	}
	noRetries(t)
	for _, placing := range []string{"placed", "put back"} {
		t.Run(placing, func(t *testing.T) {
			r := newTestRelease(t)
			r.serve(t, SourceGitHub, false)
			base := r.sources[SourceGitHub].URL + "/"
			oldApp := map[string]string{"pail": "old cli", "pail-desktop": "old app"}
			newApp := map[string]string{"pail": "new cli", "pail-desktop": "new app"}
			newDir := filepath.Join(t.TempDir(), "new")
			writeApp(t, newDir, newApp)
			r.publish(t, base, "0.7.0", newDir)
			target := filepath.Join(t.TempDir(), "pail")
			writeApp(t, target, oldApp)
			before := readApp(t, target)

			u := r.updater("0.6.4", SourceGitHub)
			up, err := u.check(context.Background())
			if err != nil || up == nil {
				t.Fatalf("check: %+v, %v", up, err)
			}

			// The first entry placed is held after its old one went aside.
			held, release := make(chan struct{}), make(chan struct{})
			first := true
			renameFile = func(from, to string) error {
				if first && filepath.Dir(to) == target && filepath.Base(filepath.Dir(from)) == "app" {
					first = false
					close(held)
					<-release
					if placing == "put back" {
						return errors.New("the disk went away")
					}
				}
				return os.Rename(from, to)
			}
			t.Cleanup(func() { renameFile = os.Rename })

			fence := &Fence{}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			installed := make(chan error, 1)
			go func() {
				installed <- installUpdate(ctx, fence, up.open, up.manifest, u.publicKey(), u.Current, target, nil)
			}()
			<-held
			if _, err := os.Stat(filepath.Join(target, "pail")); !os.IsNotExist(err) {
				t.Fatalf("not between the two renames: pail is in place (%v)", err)
			}

			// A normal quit: the app's work is canceled, then the exit waits
			// at the fence. What the installation holds as Close returns is
			// what the process would leave behind.
			cancel()
			quit := make(chan map[string]string, 1)
			go func() {
				fence.Close()
				quit <- readApp(t, target)
			}()
			select {
			case got := <-quit:
				t.Fatalf("Close returned in the middle of the swap, leaving %v", keys(got))
			case <-time.After(50 * time.Millisecond):
			}
			close(release)
			got := <-quit
			delete(got, updatefmt.FileList)
			want := maps.Clone(newApp)
			if placing == "put back" {
				want = maps.Clone(before)
				delete(want, updatefmt.FileList)
			}
			if !maps.Equal(got, want) {
				t.Errorf("as Close returned the installation held %v, want %v", got, want)
			}
			err = <-installed
			if placing == "placed" && err != nil || placing == "put back" && err == nil {
				t.Errorf("install = %v", err)
			}

			// After the quit no swap begins.
			after := readApp(t, target)
			err = installUpdate(context.Background(), fence, up.open, up.manifest, u.publicKey(), u.Current, target, nil)
			if !errors.Is(err, ErrExiting) {
				t.Errorf("an install after the quit = %v, want ErrExiting", err)
			}
			if got := readApp(t, target); !maps.Equal(got, after) {
				t.Errorf("an install refused at the fence changed the installation: %v", keys(got))
			}
		})
	}
}
