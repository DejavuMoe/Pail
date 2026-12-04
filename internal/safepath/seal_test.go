package safepath

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCreateTempInExistingDirectory(t *testing.T) {
	dir := t.TempDir()
	a, err := CreateTemp(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := CreateTemp(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if a.Name() == b.Name() || filepath.Dir(a.Name()) != dir || filepath.Dir(b.Name()) != dir {
		t.Fatalf("temporary files %s and %s", a.Name(), b.Name())
	}
}

// A path below a regular file reports the directory that cannot be made, as
// it did when the directory was created before every temporary file.
func TestCreateTempBelowFile(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(blocker, "sub")
	want := os.MkdirAll(dir, 0o755)
	f, err := CreateTemp(dir)
	if err == nil {
		f.Close()
		t.Fatal("temporary file created below a regular file")
	}
	if want == nil || err.Error() != want.Error() {
		t.Fatalf("error %q, want that of MkdirAll: %v", err, want)
	}
}

// Seal stamps and flushes through the open handle; the time must survive the
// close and the move, whatever was written through that handle before.
func TestSealThenMove(t *testing.T) {
	dir := t.TempDir()
	mtime := time.Date(2021, 5, 4, 3, 2, 2, 0, time.UTC) // even second: FAT keeps it too
	for _, overwrite := range []bool{false, true} {
		f, err := CreateTemp(dir)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteAt([]byte("tail"), 4); err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteAt([]byte("head"), 0); err != nil {
			t.Fatal(err)
		}
		if err := Seal(f, mtime); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(dir, map[bool]string{false: "new.bin", true: "replaced.bin"}[overwrite])
		if overwrite {
			if err := os.WriteFile(target, []byte("old content"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := Move(f.Name(), target, overwrite); err != nil {
			t.Fatal(err)
		}
		st, err := os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		if read(t, target) != "headtail" || !st.ModTime().Equal(mtime) {
			t.Fatalf("overwrite=%v: content %q, mtime %v (want %v)", overwrite, read(t, target), st.ModTime(), mtime)
		}
		if _, err := os.Stat(f.Name()); !os.IsNotExist(err) {
			t.Fatal("temp file left behind")
		}
	}
}

func TestSealZeroTimeKeepsFileTime(t *testing.T) {
	f, err := CreateTemp(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString("x"); err != nil {
		t.Fatal(err)
	}
	if err := Seal(f, time.Time{}); err != nil {
		t.Fatal(err)
	}
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Since(st.ModTime()); d < -time.Minute || d > time.Minute {
		t.Fatalf("mtime %v is not the time of writing", st.ModTime())
	}
}

func TestMoveSemantics(t *testing.T) {
	dir := t.TempDir()
	t.Run("exists without overwrite", func(t *testing.T) {
		target := filepath.Join(dir, "keep.txt")
		if err := os.WriteFile(target, []byte("original"), 0o644); err != nil {
			t.Fatal(err)
		}
		tmp := writeTemp(t, dir, "new")
		if err := Move(tmp, target, false); !errors.Is(err, ErrExists) {
			t.Fatalf("want ErrExists, got %v", err)
		}
		if read(t, target) != "original" {
			t.Fatal("existing file was modified")
		}
		if _, err := os.Stat(tmp); err != nil {
			t.Fatal("temp file must be kept on ErrExists so the caller can retry or clean up")
		}
	})
	t.Run("target in another directory", func(t *testing.T) {
		target := filepath.Join(dir, "made", "on", "demand", "f.txt")
		if err := Move(writeTemp(t, dir, "data"), target, false); err != nil {
			t.Fatal(err)
		}
		if read(t, target) != "data" {
			t.Fatal("content lost")
		}
	})
	t.Run("missing temp", func(t *testing.T) {
		if err := Move(filepath.Join(dir, "nope.tmp"), filepath.Join(dir, "x"), true); err == nil {
			t.Fatal("missing temp file accepted")
		}
	})
}
