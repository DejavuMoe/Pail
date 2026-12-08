// Package safepath maps untrusted S3 keys to local paths and publishes
// downloaded files without overwriting data the user did not approve.
package safepath

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"
)

// ErrExists is returned by Move when the target exists and overwrite is false.
var ErrExists = errors.New("safepath: target already exists")

// ErrUnsafe wraps every rejection made by Join.
var ErrUnsafe = errors.New("safepath: unsafe object key")

func unsafe(key, why string) error { return fmt.Errorf("%w %q: %s", ErrUnsafe, key, why) }

var windowsReserved = map[string]bool{"CON": true, "PRN": true, "AUX": true, "NUL": true, "CONIN$": true, "CONOUT$": true}

func init() {
	for i := 1; i <= 9; i++ {
		windowsReserved[fmt.Sprintf("COM%d", i)] = true
		windowsReserved[fmt.Sprintf("LPT%d", i)] = true
	}
	// Windows also reserves the superscript digits; filepath.IsLocal rejects them.
	for _, d := range []string{"¹", "²", "³"} {
		windowsReserved["COM"+d] = true
		windowsReserved["LPT"+d] = true
	}
}

// ValidKey reports why key cannot be mapped to a local path under the current
// OS, or nil. Keys use "/" separators; every segment must be a plain name.
// A trailing "/" (a folder marker) is not accepted: strip it first.
func ValidKey(key string) error { return validKey(key, runtime.GOOS == "windows") }

func validKey(key string, windows bool) error {
	switch {
	case key == "":
		return unsafe(key, "empty key")
	case strings.ContainsRune(key, 0):
		return unsafe(key, "contains NUL")
	case strings.HasPrefix(key, "/"):
		return unsafe(key, "absolute path or UNC prefix")
	case len(key) >= 2 && key[1] == ':' && (key[0]|0x20 >= 'a' && key[0]|0x20 <= 'z'):
		return unsafe(key, "drive prefix")
	}
	if windows && strings.Contains(key, `\`) {
		return unsafe(key, "backslash is a path separator")
	}
	for rest, more := key, true; more; {
		var seg string
		seg, rest, more = strings.Cut(rest, "/")
		switch seg {
		case "":
			return unsafe(key, "empty path segment")
		case ".", "..":
			return unsafe(key, "relative path segment")
		}
		if !windows {
			continue
		}
		for i := 0; i < len(seg); i++ {
			if c := seg[i]; c < 0x20 || strings.IndexByte(`<>:"|?*`, c) >= 0 {
				return unsafe(key, "character not allowed in Windows file names")
			}
		}
		if last := seg[len(seg)-1]; last == '.' || last == ' ' {
			return unsafe(key, "Windows file name ends with a dot or space")
		}
		base, _, _ := strings.Cut(seg, ".")
		if reservedName(base) {
			return unsafe(key, "reserved Windows device name")
		}
	}
	return nil
}

// reservedName reports whether the part of a file name before its first dot is
// a Windows device name, in any case and with trailing spaces ignored. An ASCII
// name is folded on the stack; any other goes through strings.ToUpper, which
// maps a few non-ASCII letters (dotless i) onto ASCII ones.
func reservedName(base string) bool {
	base = strings.TrimRight(base, " ")
	var buf [8]byte
	fits := len(base) <= len(buf)
	for i := 0; i < len(base); i++ {
		c := base[i]
		if c >= utf8.RuneSelf {
			return windowsReserved[strings.ToUpper(base)]
		}
		if fits {
			if 'a' <= c && c <= 'z' {
				c -= 'a' - 'A'
			}
			buf[i] = c
		}
	}
	return fits && windowsReserved[string(buf[:len(base)])]
}

// Join maps an S3 key to a path under root. It rejects keys that could escape
// root or that the local OS cannot store faithfully, and refuses to pass
// through an existing symlink, junction or other reparse point below root.
// The check is advisory against concurrent local modification (TOCTOU).
func Join(root, key string) (string, error) {
	if err := ValidKey(key); err != nil {
		return "", err
	}
	if root == "" {
		return "", errors.New("safepath: empty root")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	// The key is valid, so its segments are plain names and Clean leaves them be.
	full := filepath.Join(absRoot, filepath.FromSlash(key))
	if rel, err := filepath.Rel(absRoot, full); err != nil || !strings.HasPrefix(full, absRoot) || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", unsafe(key, "resolves outside the root")
	}
	// Each component below root, as a prefix of full.
	for pos := len(absRoot); pos < len(full); {
		if full[pos] == filepath.Separator {
			pos++
		}
		end := len(full)
		if j := strings.IndexByte(full[pos:], filepath.Separator); j >= 0 {
			end = pos + j
		}
		pos = end
		fi, err := os.Lstat(full[:end])
		if errors.Is(err, os.ErrNotExist) {
			break // nothing below a missing component can be a link
		}
		if err != nil {
			return "", err
		}
		if Link(fi) {
			return "", unsafe(key, "passes through a symbolic link, junction or reparse point")
		}
	}
	return full, nil
}

// Link reports whether fi, the Lstat of an existing entry, is something Join
// refuses to pass through or to end at: a symbolic link, a junction, an
// irregular file or any other reparse point.
func Link(fi fs.FileInfo) bool {
	return fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 || isReparsePoint(fi)
}

// LinkEntry is Link for an entry of a directory listing. Where the type of
// the entry does not say everything Link looks at (Windows), the entry's
// FileInfo is consulted, which a Windows listing carries.
func LinkEntry(e fs.DirEntry) bool {
	if e.Type()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return true
	}
	if !reparsePoints {
		return false
	}
	fi, err := e.Info()
	return err != nil || Link(fi)
}

// CreateTemp creates a hidden temporary file ".pail-*.tmp" in dir (created if
// missing) for a download in progress.
func CreateTemp(dir string) (*os.File, error) {
	// Every file of a folder but the first finds the directory in place, so it
	// is created only after an attempt failed, not checked before each file.
	if f, err := os.CreateTemp(dir, ".pail-*.tmp"); err == nil {
		return f, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return os.CreateTemp(dir, ".pail-*.tmp")
}

// Seal finishes the temporary file f while it is still open: it gives it the
// modification time mtime (best effort; the zero time keeps the file's own)
// and flushes it to disk, both through the handle that wrote it. The caller
// then closes f and calls Move.
func Seal(f *os.File, mtime time.Time) error {
	if !mtime.IsZero() {
		_ = setTimes(f, mtime)
	}
	return f.Sync()
}

// Move moves the finished temporary file tmp to final. The file is on disk
// already (Seal) and the caller has closed its handle (Windows cannot rename
// an open file). With overwrite the target is replaced; without it the move is
// atomic where the OS and file system allow and falls back to Lstat+rename on
// file systems that cannot (exFAT, SMB, FUSE). ErrExists is returned (wrapped)
// when the target exists and overwrite is false. tmp is left in place on error.
func Move(tmp, final string, overwrite bool) error {
	// A temporary file next to its target (every download) proves that the
	// directory exists.
	if dir := filepath.Dir(final); dir != filepath.Dir(tmp) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	var err error
	if overwrite {
		err = os.Rename(tmp, final)
	} else {
		err = publishNoReplace(tmp, final)
	}
	if err != nil {
		return err
	}
	SyncDir(filepath.Dir(final))
	return nil
}

// publishLstat is the non-atomic fallback: it narrows but does not close the
// window between the existence check and the rename.
func publishLstat(tmp, final string) error {
	if _, err := os.Lstat(final); err == nil {
		return fmt.Errorf("%w: %s", ErrExists, final)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.Rename(tmp, final)
}
