package app

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A folder download costs one GET per object besides the listing: the listing
// supplies size and ETag, so nothing is looked up again. Its transfers start
// while the listing is still under way (the scan hands files over page by page
// and waits when 64 of them are queued), and no temporary file is left.
func TestFolderDownloadRequestsAndOverlap(t *testing.T) {
	const objects = 150
	e := newTrEnv(t)
	old := bkPageSize
	bkPageSize = 10
	t.Cleanup(func() { bkPageSize = old })
	for i := 0; i < objects; i++ {
		e.srv.PutObject("b", fmt.Sprintf("tree/d%02d/f%03d.bin", i/25, i), []byte(strings.Repeat("x", i+1)), "", nil)
	}
	e.srv.ResetRequests()
	dest := t.TempDir()
	tasks := e.download(DownloadRequest{Source: e.loc("b", ""), Keys: []string{"tree/"}, DestDir: dest})
	for _, tk := range tasks {
		if tk.Status != StatusSucceeded {
			t.Fatalf("task %q: %s %s", tk.Title, tk.Status, tk.Err)
		}
	}
	lists, gets, firstGet, lastList := 0, 0, -1, -1
	for i, r := range e.srv.Requests() {
		switch {
		case r.Method == http.MethodGet && r.Path == "/b":
			lists++
			lastList = i
		case r.Method == http.MethodGet && strings.HasPrefix(r.Path, "/b/tree/"):
			gets++
			if firstGet < 0 {
				firstGet = i
			}
		default:
			t.Errorf("unexpected request %s %s?%s", r.Method, r.Path, r.RawQuery)
		}
	}
	if lists != objects/10 || gets != objects {
		t.Fatalf("%d listing requests and %d GETs for %d objects, want %d and %d", lists, gets, objects, objects/10, objects)
	}
	if firstGet > lastList {
		t.Fatalf("the first transfer (request %d) started after the listing had ended (request %d)", firstGet, lastList)
	}
	if got := trTree(t, dest); len(got) != objects { // trTree fails on a leftover temporary file
		t.Fatalf("%d files downloaded, want %d", len(got), objects)
	}
	for _, i := range []int{0, 77, objects - 1} {
		st, err := os.Stat(filepath.Join(dest, "tree", fmt.Sprintf("d%02d", i/25), fmt.Sprintf("f%03d.bin", i)))
		if err != nil || st.Size() != int64(i+1) {
			t.Fatalf("file %d: %v, %v", i, st, err)
		}
	}
}
