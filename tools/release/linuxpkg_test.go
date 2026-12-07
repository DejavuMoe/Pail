package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestLinuxPkgGTK4Dependencies(t *testing.T) {
	t.Run("deb", func(t *testing.T) {
		dir, out := t.TempDir(), t.TempDir()
		writeFixture(t, filepath.Join(dir, "pail-desktop"), "desktop")
		writeFixture(t, filepath.Join(dir, "LICENSE"), "MIT")
		writeFixture(t, filepath.Join(dir, "pail.png"), "png")

		name, err := writeDeb(dir, out, "1.0.0", "amd64")
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(out, name))
		if err != nil {
			t.Fatal(err)
		}
		control := readDebControl(t, data)
		for _, want := range []string{
			"Package: pail",
			"Version: 1.0.0",
			"Architecture: amd64",
			"Depends: libgtk-4-1 (>= 4.14)",
			"Recommends: ca-certificates",
		} {
			if !strings.Contains("\n"+control, "\n"+want+"\n") {
				t.Errorf("deb control lacks %q:\n%s", want, control)
			}
		}
		for _, bad := range []string{"libgtk-3", "appindicator"} {
			if strings.Contains(control, bad) {
				t.Errorf("deb control still references %q:\n%s", bad, control)
			}
		}
	})

	t.Run("rpm", func(t *testing.T) {
		spec := rpmSpec("1.0.0", "amd64", "/tmp/src")
		for _, want := range []string{
			"Requires: libgtk-4.so.1()(64bit)",
			"Requires: (gtk4 >= 4.14 or libgtk-4-1 >= 4.14)",
			"Recommends: ca-certificates",
		} {
			if !strings.Contains("\n"+spec, "\n"+want+"\n") {
				t.Errorf("rpm spec lacks %q:\n%s", want, spec)
			}
		}
		for _, bad := range []string{"libgtk-3", "appindicator"} {
			if strings.Contains(spec, bad) {
				t.Errorf("rpm spec still references %q:\n%s", bad, spec)
			}
		}
	})
}

func readDebControl(t *testing.T, data []byte) string {
	t.Helper()
	const magic = "!<arch>\n"
	if !bytes.HasPrefix(data, []byte(magic)) {
		t.Fatal("not an ar archive")
	}
	for p := len(magic); p < len(data); {
		name := strings.TrimRight(string(data[p:p+16]), " /")
		size, err := strconv.Atoi(strings.TrimSpace(string(data[p+48 : p+58])))
		if err != nil {
			t.Fatal(err)
		}
		body := data[p+60 : p+60+size]
		p += 60 + size + size%2
		if name != "control.tar.gz" {
			continue
		}
		gz, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer gz.Close()
		tr := tar.NewReader(gz)
		for {
			h, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			if h.Name == "./control" {
				b, err := io.ReadAll(tr)
				if err != nil {
					t.Fatal(err)
				}
				return string(b)
			}
		}
	}
	t.Fatal("control file not found in deb")
	return ""
}
