package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"strings"
	"testing"

	"github.com/DejavuMoe/Pail/internal/dist"
)

func buildTestDeb(t *testing.T, control string, desktop []byte) []byte {
	t.Helper()
	makeTarGz := func(write func(tw *tar.Writer)) []byte {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		write(tw)
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	ctl := makeTarGz(func(tw *tar.Writer) {
		_ = tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "./control", Mode: 0o644, Size: int64(len(control))})
		_, _ = tw.Write([]byte(control))
	})
	desktopEntry := "[Desktop Entry]\nExec=/opt/pail/pail-desktop %u\nMimeType=x-scheme-handler/pail;\n"
	data := makeTarGz(func(tw *tar.Writer) {
		for _, f := range []struct {
			name string
			body []byte
			mode int64
		}{
			{"./opt/pail/pail-desktop", desktop, 0o755},
			{"./opt/pail/pail", []byte(dist.CLIScript), 0o755},
			{"./opt/pail/LICENSE", []byte("MIT"), 0o644},
			{"./usr/share/applications/pail.desktop", []byte(desktopEntry), 0o644},
			{"./usr/share/icons/hicolor/256x256/apps/pail.png", []byte("png"), 0o644},
		} {
			_ = tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: f.name, Mode: f.mode, Size: int64(len(f.body))})
			_, _ = tw.Write(f.body)
		}
		for _, l := range []struct{ name, target string }{
			{"./usr/bin/pail", "/opt/pail/pail"},
			{"./usr/bin/pail-desktop", "/opt/pail/pail-desktop"},
		} {
			_ = tw.WriteHeader(&tar.Header{Typeflag: tar.TypeSymlink, Name: l.name, Linkname: l.target, Mode: 0o777})
		}
	})
	var deb bytes.Buffer
	deb.WriteString("!<arch>\n")
	for _, m := range []struct {
		name string
		body []byte
	}{{"debian-binary", []byte("2.0\n")}, {"control.tar.gz", ctl}, {"data.tar.gz", data}} {
		fmt.Fprintf(&deb, "%-16s%-12d%-6d%-6d%-8s%-10d`\n", m.name, 0, 0, 0, "100644", len(m.body))
		deb.Write(m.body)
		if len(m.body)%2 == 1 {
			deb.WriteByte('\n')
		}
	}
	return deb.Bytes()
}

func TestVerifyDebDependencies(t *testing.T) {
	desktop := []byte("desktop-bin")
	files := map[string]archiveFile{"pail-desktop": {sum: sha256.Sum256(desktop)}}

	good := "Package: pail\nVersion: 1.0.0\nArchitecture: amd64\nDepends: libgtk-4-1 (>= 4.14)\nRecommends: ca-certificates\n"
	if err := verifyDeb(buildTestDeb(t, good, desktop), "1.0.0", "amd64", files); err != nil {
		t.Fatalf("valid GTK 4 deb rejected: %v", err)
	}

	for name, ctl := range map[string]string{
		"gtk3":         "Package: pail\nVersion: 1.0.0\nArchitecture: amd64\nDepends: libgtk-3-0t64 | libgtk-3-0\nRecommends: ca-certificates\n",
		"appindicator": "Package: pail\nVersion: 1.0.0\nArchitecture: amd64\nDepends: libgtk-4-1 (>= 4.14)\nRecommends: libayatana-appindicator3-1, ca-certificates\n",
		"no-ca-certs":  "Package: pail\nVersion: 1.0.0\nArchitecture: amd64\nDepends: libgtk-4-1 (>= 4.14)\n",
	} {
		if err := verifyDeb(buildTestDeb(t, ctl, desktop), "1.0.0", "amd64", files); err == nil {
			t.Errorf("%s: invalid deb accepted", name)
		}
	}
}

func buildTestRpm(storeStrings ...string) []byte {
	var buf bytes.Buffer
	// 96-byte RPM lead.
	lead := make([]byte, 96)
	copy(lead, []byte{0xed, 0xab, 0xee, 0xdb})
	buf.Write(lead)
	// Minimal signature header (0 index entries, 3-byte store padded to 8 bytes).
	buf.Write([]byte{0x8e, 0xad, 0xe8, 0x01, 0x00, 0x00, 0x00, 0x00})
	_ = binary.Write(&buf, binary.BigEndian, uint32(0))
	_ = binary.Write(&buf, binary.BigEndian, uint32(3))
	buf.Write([]byte{'s', 'i', 'g', 0, 0, 0, 0, 0})
	// Main header with NUL-terminated strings in store.
	var store bytes.Buffer
	for _, s := range storeStrings {
		store.WriteString(s)
		store.WriteByte(0)
	}
	buf.Write([]byte{0x8e, 0xad, 0xe8, 0x01, 0x00, 0x00, 0x00, 0x00})
	_ = binary.Write(&buf, binary.BigEndian, uint32(0))
	_ = binary.Write(&buf, binary.BigEndian, uint32(store.Len()))
	buf.Write(store.Bytes())
	// Pad payload to >= 1 MiB.
	if buf.Len() < 1<<20 {
		buf.Write(make([]byte, (1<<20)-buf.Len()))
	}
	return buf.Bytes()
}

func TestVerifyRpmDependencies(t *testing.T) {
	good := buildTestRpm("libgtk-4.so.1()(64bit)", "(gtk4 >= 4.14 or libgtk-4-1 >= 4.14)", "ca-certificates")
	if err := verifyRpm(good); err != nil {
		t.Fatalf("valid GTK 4 rpm rejected: %v", err)
	}
	cases := map[string][]string{
		"gtk3":           {"libgtk-3.so.0()(64bit)", "ca-certificates"},
		"missing-rich":   {"libgtk-4.so.1()(64bit)", "ca-certificates"},
		"appindicator":   {"libgtk-4.so.1()(64bit)", "(gtk4 >= 4.14 or libgtk-4-1 >= 4.14)", "libayatana-appindicator3.so.1()(64bit)", "ca-certificates"},
		"missing-cacert": {"libgtk-4.so.1()(64bit)", "(gtk4 >= 4.14 or libgtk-4-1 >= 4.14)"},
	}
	for name, deps := range cases {
		if err := verifyRpm(buildTestRpm(deps...)); err == nil {
			t.Errorf("%s: invalid rpm accepted", name)
		}
	}
	if err := verifyRpm([]byte("too small")); err == nil || !strings.Contains(err.Error(), "not an RPM") {
		t.Errorf("tiny buffer: %v", err)
	}
}
