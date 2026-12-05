package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func stage(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{"pail-desktop": "bin", "README.md": "doc", "Pail.app/Contents/MacOS/pail-desktop": "bin"} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

var wantModes = map[string]fs.FileMode{
	"pkg/":             0o755,
	"pkg/pail-desktop": 0o755,
	"pkg/README.md":    0o644,
	"pkg/Pail.app/":    0o755,
	"pkg/Pail.app/Contents/MacOS/pail-desktop": 0o755,
}

func TestTarGzCarriesUnixModes(t *testing.T) {
	out := filepath.Join(t.TempDir(), "a.tar.gz")
	if err := pack(stage(t), out, "pkg", []string{"pail-desktop"}, nil); err != nil {
		t.Fatal(err)
	}
	f, _ := os.Open(out)
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]fs.FileMode{}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		got[h.Name] = fs.FileMode(h.Mode).Perm()
	}
	for name, mode := range wantModes {
		if got[name] != mode {
			t.Errorf("%s: mode %v, want %v (all: %v)", name, got[name], mode, got)
		}
	}
}

func TestZipCarriesUnixModes(t *testing.T) {
	out := filepath.Join(t.TempDir(), "a.zip")
	if err := pack(stage(t), out, "pkg", []string{"pail-desktop"}, nil); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.OpenReader(out)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	got := map[string]fs.FileMode{}
	for _, f := range zr.File {
		got[f.Name] = f.Mode().Perm()
	}
	for name, mode := range wantModes {
		if got[name] != mode {
			t.Errorf("%s: mode %v, want %v", name, got[name], mode)
		}
	}
}

// Update archives hold the app at their root, and on macOS only the bundle.
func TestEntriesWithoutPrefix(t *testing.T) {
	out := filepath.Join(t.TempDir(), "u.tar.gz")
	if err := pack(stage(t), out, "", []string{"pail-desktop"}, []string{"Pail.app"}); err != nil {
		t.Fatal(err)
	}
	f, _ := os.Open(out)
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		names = append(names, h.Name)
		if h.Name == "Pail.app/Contents/MacOS/pail-desktop" && fs.FileMode(h.Mode).Perm() != 0o755 {
			t.Errorf("%s: mode %o", h.Name, h.Mode)
		}
	}
	want := []string{"Pail.app/", "Pail.app/Contents/", "Pail.app/Contents/MacOS/", "Pail.app/Contents/MacOS/pail-desktop"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Errorf("entries = %q, want %q", names, want)
	}
	if err := pack(stage(t), out, "", nil, []string{"missing"}); err == nil {
		t.Error("packed a missing entry")
	}
}

// compressible is text that deflate shrinks by a level-dependent amount.
func compressible() []byte {
	var b strings.Builder
	for i := range 4000 {
		fmt.Fprintf(&b, "entry %d: the quick brown fox %d jumps over the lazy dog %d\n", i, i*7%101, i*13%257)
	}
	return []byte(b.String())
}

// stageBig is a staging directory whose files have fixed times, so that
// archives of it can be compared byte for byte.
func stageBig(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	when := time.Date(2026, 1, 2, 3, 4, 6, 0, time.UTC)
	for _, name := range []string{"a.bin", "sub/b.bin"} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, compressible(), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, when, when); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{"sub", "."} {
		if err := os.Chtimes(filepath.Join(dir, d), when, when); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// Archives use the strongest deflate level, and the same input gives the same
// bytes: releases are checksummed and signed.
func TestArchivesUseLevel9Deterministically(t *testing.T) {
	dir := stageBig(t)
	body := compressible()
	var level6 bytes.Buffer
	zw, _ := flate.NewWriter(&level6, flate.DefaultCompression)
	zw.Write(body)
	zw.Close()
	var level9 bytes.Buffer
	zw, _ = flate.NewWriter(&level9, 9)
	zw.Write(body)
	zw.Close()
	if level9.Len() >= level6.Len() {
		t.Fatalf("fixture does not distinguish levels: level 9 %d bytes, default %d", level9.Len(), level6.Len())
	}

	packed := map[string][]byte{}
	for _, name := range []string{"a.zip", "a.tar.gz"} {
		sums := [][]byte{mustPack(t, dir, name), mustPack(t, dir, name)}
		packed[name] = sums[0]
		if !bytes.Equal(sums[0], sums[1]) {
			t.Errorf("%s: two packs of the same files differ", name)
		}
		// Two streams at level 9, and 1 KiB for headers: at the default level the archives are over this.
		if limit := 2*level9.Len() + 1024; len(sums[0]) > limit {
			t.Errorf("%s is %d bytes, over %d: not compressed at level 9", name, len(sums[0]), limit)
		}
	}

	// The level-9 streams carry the same files for an ordinary reader.
	zr, err := zip.NewReader(bytes.NewReader(packed["a.zip"]), int64(len(packed["a.zip"])))
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if f.Method != zip.Deflate {
			t.Errorf("%s: method %d, want deflate", f.Name, f.Method)
		}
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(r)
		r.Close()
		if err != nil || !bytes.Equal(got, body) {
			t.Errorf("%s: contents differ after extraction: %v", f.Name, err)
		}
		seen++
	}
	if seen != 2 {
		t.Errorf("zip holds %d files, want 2", seen)
	}
	gz, err := gzip.NewReader(bytes.NewReader(packed["a.tar.gz"]))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	seen = 0
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		got, _ := io.ReadAll(tr)
		if !bytes.Equal(got, body) {
			t.Errorf("%s: contents differ after extraction", h.Name)
		}
		seen++
	}
	if seen != 2 {
		t.Errorf("tarball holds %d files, want 2", seen)
	}
}

func mustPack(t *testing.T, dir, name string) []byte {
	t.Helper()
	out := filepath.Join(t.TempDir(), name)
	if err := pack(dir, out, "pkg", nil, nil); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
