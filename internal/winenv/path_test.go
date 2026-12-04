package winenv

import "testing"

func TestAddEntry(t *testing.T) {
	dir := `C:\Users\u\AppData\Local\Programs\Pail`
	for _, c := range []struct {
		path, want string
		changed    bool
	}{
		{``, dir, true},
		{`C:\a;C:\b`, `C:\a;C:\b;` + dir, true},
		{`C:\a;C:\b;`, `C:\a;C:\b;` + dir, true},
		{`%USERPROFILE%\bin;C:\a`, `%USERPROFILE%\bin;C:\a;` + dir, true},
		{`C:\a;` + dir, `C:\a;` + dir, false},
		{`C:\a;c:\users\U\appdata\local\programs\pail\;C:\b`, `C:\a;c:\users\U\appdata\local\programs\pail\;C:\b`, false},
		{`"` + dir + `"`, `"` + dir + `"`, false},
	} {
		got, changed := addEntry(c.path, dir)
		if got != c.want || changed != c.changed {
			t.Errorf("addEntry(%q) = %q, %v; want %q, %v", c.path, got, changed, c.want, c.changed)
		}
	}
}

func TestRemoveEntry(t *testing.T) {
	dir := `C:\Users\u\AppData\Local\Programs\Pail`
	for _, c := range []struct {
		path, want string
		changed    bool
	}{
		{``, ``, false},
		{`C:\a;C:\b`, `C:\a;C:\b`, false},
		{dir, ``, true},
		{`C:\a;` + dir, `C:\a`, true},
		{`C:\a;` + dir + `\;%X%\b`, `C:\a;%X%\b`, true},
		{dir + `;C:\a;` + dir, `C:\a`, true},
		// A folder whose name only starts the same stays.
		{`C:\a;` + dir + `2`, `C:\a;` + dir + `2`, false},
	} {
		got, changed := removeEntry(c.path, dir)
		if got != c.want || changed != c.changed {
			t.Errorf("removeEntry(%q) = %q, %v; want %q, %v", c.path, got, changed, c.want, c.changed)
		}
	}
}
