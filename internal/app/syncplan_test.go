package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSyLocalScanPlain(t *testing.T) {
	file := &syLocal{Rel: "a/b/c.txt"}
	sc := &syLocalScan{}
	if !sc.plain("a/b/c.txt", file) {
		t.Error("a file the walk listed under this name needs no look at the disk")
	}
	if sc.plain("a/b/new.txt", nil) {
		t.Error("a path the walk did not list must be examined")
	}
	if sc.plain("A/b/c.txt", file) {
		t.Error("another spelling of the name must be examined: only the file system knows what it names")
	}
	if sc.plain("a/b/c.txt", &syLocal{Rel: "a/b/c.txt", link: true}) {
		t.Error("a reparse point must be examined")
	}
	for _, dir := range []string{"a", "a/b"} {
		sc := &syLocalScan{linkDirs: map[string]bool{dir: true}}
		if sc.plain("a/b/c.txt", file) {
			t.Errorf("a file below the reparse point %q must be examined", dir)
		}
	}
	if sc := (&syLocalScan{linkDirs: map[string]bool{"a/bb": true, "x": true}}); !sc.plain("a/b/c.txt", file) {
		t.Error("reparse points elsewhere do not concern this file")
	}
}

func TestSyDedupeSkips(t *testing.T) {
	in := []SyncAction{
		{Op: "skip", Path: "a", Reason: "first"}, {Op: "skip", Path: "a", Reason: "second"}, {Op: "skip", Path: "a", Reason: "third"},
		{Op: "delete", Path: "b"}, {Op: "skip", Path: "b", Reason: "kept"},
		{Op: "skip", Path: "c", Reason: "only"}, {Op: "upload", Path: "c"}, {Op: "upload", Path: "d"}, {Op: "upload", Path: "d"},
	}
	var got []string
	for _, a := range syDedupeSkips(in) {
		got = append(got, a.Op+" "+a.Path+" "+a.Reason)
	}
	want := "skip a first|delete b |skip b kept|skip c only|upload c |upload d |upload d "
	if strings.Join(got, "|") != want {
		t.Fatalf("got  %s\nwant %s", strings.Join(got, "|"), want)
	}
	if out := syDedupeSkips(nil); len(out) != 0 {
		t.Fatalf("nil became %v", out)
	}
}

// A path is skipped once, with the reason given first, wherever its repeats
// were added: the planner drops only immediate repeats itself.
func TestSyncPreviewReportsEachSkipOnce(t *testing.T) {
	e := syNewEnv(t)
	for _, k := range []string{"cache/a.bin", "cache/b.bin", "docs/x.txt", "cache2/c.bin", "docs/y.txt", "cache/z.bin"} {
		e.srv.PutObject("b", "sync/"+k, []byte("x"), "", nil)
	}
	job := e.job("download", "mirror", "size")
	job.Excludes = []string{"cache/", "cache2/"}
	pv := e.preview(job)
	seen := map[string]int{}
	for _, a := range pv.Actions {
		seen[a.Op+" "+a.Path]++
	}
	want := map[string]int{"skip cache/": 1, "skip cache2/": 1, "download docs/x.txt": 1, "download docs/y.txt": 1}
	if fmt.Sprint(seen) != fmt.Sprint(want) {
		t.Fatalf("actions %v, want %v", seen, want)
	}
	syCounts(t, pv, 0, 2, 0, 2)

	// Upload: the scan skips the excluded local folder, then another path, and
	// the mirror pass meets the folder again through the objects below it.
	e.write("cache/local.bin", "x", syBase)
	e.write("zzz.tmp", "x", syBase)
	job = e.job("upload", "mirror", "size")
	job.Excludes = []string{"cache/", "*.tmp", "docs/"}
	pv = e.preview(job)
	seen = map[string]int{}
	for _, a := range pv.Actions {
		seen[a.Op+" "+a.Path+" "+a.Reason]++
	}
	want = map[string]int{"skip cache/ excluded": 1, "skip zzz.tmp excluded": 1, "skip docs/ excluded": 1, "delete cache2/c.bin not in the source": 1}
	if fmt.Sprint(seen) != fmt.Sprint(want) {
		t.Fatalf("actions %v, want %v", seen, want)
	}
}

// The download plan takes the scan's word only for files the scan listed: an
// object below a linked folder, or one that is new, is still checked on disk.
func TestSyncPreviewDownloadChecksPathsTheScanDidNotList(t *testing.T) {
	e := syNewEnv(t)
	e.write("real/same.txt", "12345", syBase)
	outside := t.TempDir()
	trWrite(t, filepath.Join(outside, "g.txt"), []byte("12345"))
	if err := os.Symlink(outside, filepath.Join(e.dir, "linked")); err != nil {
		t.Skipf("cannot create a symbolic link: %v", err)
	}
	for _, k := range []string{"real/same.txt", "real/new.txt", "linked/g.txt", "fresh/dir/n.txt"} {
		e.srv.PutObject("b", "sync/"+k, []byte("12345"), "", nil)
	}
	plan := syPlan(e.preview(e.job("download", "new_changed", "size")))
	for path, want := range map[string]string{
		"real/same.txt":   "skip:unchanged",
		"real/new.txt":    "download:new",
		"fresh/dir/n.txt": "download:new",
		"linked":          "skip:symbolic link (not followed)",
	} {
		if plan[path] != want {
			t.Errorf("%s: %q, want %q", path, plan[path], want)
		}
	}
	if got := plan["linked/g.txt"]; !strings.HasPrefix(got, "skip:cannot be stored locally") || !strings.Contains(got, "symbolic link") {
		t.Errorf("linked/g.txt: %q, want a refusal to write through the link", got)
	}
}

// A regular file marked link=true by syScanLocal (for example a Windows Data
// Deduplication reparse point) is rejected by RunSync via safepath.Join.
// planUpload must skip and protect it rather than emit an upload action that
// aborts the entire sync run.
func TestPlanUploadSkipsAndProtectsReparsePointFiles(t *testing.T) {
	e := syNewEnv(t)
	e.write("plain.txt", "ok", syBase)
	e.write("dedup.bin", "dedup", syBase)

	job := e.job("upload", "mirror", "size")
	p := &syPlanner{
		s:   e.s,
		job: job,
		ex:  newSyExcluder(nil),
		local: &syLocalScan{
			files: []syLocal{
				{Rel: "dedup.bin", Size: 5, link: true},
				{Rel: "plain.txt", Size: 2},
			},
			protected: map[string]bool{},
		},
		rem: []syRemote{
			{Rel: "dedup.bin", Key: "sync/dedup.bin", Size: 5},
		},
	}

	items, err := p.planUpload()
	if err != nil {
		t.Fatalf("planUpload: %v", err)
	}
	if len(items) != 1 || items[0].rel != "plain.txt" {
		t.Fatalf("upload items = %+v, want only plain.txt (dedup.bin must be skipped)", items)
	}
	var sawSkip bool
	for _, a := range p.acts {
		if a.Op == "delete" && a.Path == "dedup.bin" {
			t.Fatalf("mirror mode scheduled delete for skipped reparse point: %+v", a)
		}
		if a.Op == "skip" && a.Path == "dedup.bin" {
			sawSkip = true
		}
	}
	if !sawSkip {
		t.Fatalf("expected skip action for dedup.bin, got %+v", p.acts)
	}
}

// The scan and safepath.Join agree about every file of a plain tree, so the
// plan of a tree that is in place asks the disk nothing more.
func TestSyScanLocalMarksNoPlainFileAsLink(t *testing.T) {
	e := syNewEnv(t)
	e.write("a.txt", "1", syBase)
	e.write("d/e/f.txt", "22", syBase)
	sc, err := syScanLocal(testCtx(t), e.dir, newSyExcluder(nil))
	if err != nil {
		t.Fatal(err)
	}
	if len(sc.files) != 2 || len(sc.linkDirs) != 0 {
		t.Fatalf("files %+v, link directories %v", sc.files, sc.linkDirs)
	}
	for i := range sc.files {
		l := &sc.files[i]
		if !sc.plain(l.Rel, l) {
			t.Errorf("%s is not taken as plain", l.Rel)
		}
		if got, want := l.path(e.dir), filepath.Join(e.dir, filepath.FromSlash(l.Rel)); got != want {
			t.Errorf("path %q, want %q", got, want)
		}
		if _, err := os.Stat(l.path(e.dir)); err != nil {
			t.Error(err)
		}
	}
}
