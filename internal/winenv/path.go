// Package winenv puts a folder on the PATH of the Windows user and takes it
// off again, for the installer and its uninstaller: the pail command is
// found from any terminal while Pail is installed.
package winenv

import "strings"

// same reports whether two PATH entries name the same folder: Windows
// compares paths without regard to case, and a trailing backslash or
// quotes change nothing.
func same(a, b string) bool {
	clean := func(s string) string {
		s = strings.Trim(strings.TrimSpace(s), `"`)
		for len(s) > 3 && (strings.HasSuffix(s, `\`) || strings.HasSuffix(s, "/")) {
			s = s[:len(s)-1]
		}
		return strings.ReplaceAll(s, "/", `\`)
	}
	return strings.EqualFold(clean(a), clean(b))
}

// addEntry returns path with dir as its last entry, and whether that changed
// it: a path that has dir stays as it is.
func addEntry(path, dir string) (string, bool) {
	for _, e := range strings.Split(path, ";") {
		if same(e, dir) {
			return path, false
		}
	}
	if strings.TrimSpace(path) == "" {
		return dir, true
	}
	return strings.TrimRight(path, ";") + ";" + dir, true
}

// removeEntry returns path without the entries that name dir, and whether
// there were any. The other entries stay as they were written.
func removeEntry(path, dir string) (string, bool) {
	entries := strings.Split(path, ";")
	kept := entries[:0]
	for _, e := range entries {
		if !same(e, dir) {
			kept = append(kept, e)
		}
	}
	if len(kept) == len(entries) {
		return path, false
	}
	return strings.Join(kept, ";"), true
}
