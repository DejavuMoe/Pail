package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strconv"
	"strings"

	"github.com/DejavuMoe/Pail/internal/dist"
)

// extra is a file of a target next to its archive: an installer, a package,
// the command line tool alone or a disk image.
type extra struct {
	name     string
	required bool
	check    func(data []byte) error
}

// extras lists the extra files of a target. files are the files of its user
// archive. A build without NSIS makes no Windows installer and one without
// rpmbuild no RPM package, and the disk images are made on a Mac, after the
// archives: the flags say whether they have to be there.
func extras(version, osName, arch string, files map[string]archiveFile, requireInstallers, requireDmg bool) []extra {
	base := "Pail-v" + version + "-" + osName + "-" + arch
	switch osName {
	case "windows":
		return []extra{{base + "-setup.exe", requireInstallers, func(data []byte) error {
			if len(data) < 1<<20 || !bytes.HasPrefix(data, []byte("MZ")) || !bytes.Contains(data, []byte("NullsoftInst")) {
				return errors.New("not an installer")
			}
			return nil
		}}}
	case "linux":
		return []extra{
			{base + "-cli.tar.gz", true, func(data []byte) error { return verifyCLIArchive(data, version, arch) }},
			{base + ".deb", true, func(data []byte) error { return verifyDeb(data, version, arch, files) }},
			{base + ".rpm", requireInstallers, verifyRpm},
		}
	case "darwin":
		return []extra{{base + ".dmg", requireDmg, func(data []byte) error {
			// A disk image ends with a 512-byte trailer that starts with "koly".
			if len(data) < 1<<20 || !bytes.HasPrefix(data[len(data)-512:], []byte("koly")) {
				return errors.New("not a disk image")
			}
			return nil
		}}}
	}
	return nil
}

// verifyCLIArchive checks the archive of the command line tool alone: the
// static program pail of the version, and the license.
func verifyCLIArchive(data []byte, version, arch string) error {
	seen := map[string]bool{}
	err := walkArchive(data, true, func(name string, mode fs.FileMode, r io.Reader) error {
		if mode.IsDir() {
			return nil
		}
		body, err := io.ReadAll(io.LimitReader(r, 256<<20))
		if err != nil {
			return err
		}
		if !mode.IsRegular() || seen[name] {
			return fmt.Errorf("invalid or duplicate entry %q", name)
		}
		seen[name] = true
		switch name {
		case "LICENSE":
			if mode.Perm() != 0o644 {
				return fmt.Errorf("%s: mode is %o", name, mode.Perm())
			}
		case "pail":
			if mode.Perm() != 0o755 {
				return fmt.Errorf("%s: mode is %o", name, mode.Perm())
			}
			info, err := buildinfo.Read(bytes.NewReader(body))
			if err != nil {
				return err
			}
			if err := checkBuildInfo(info, body, name, false, version, "linux", arch); err != nil {
				return err
			}
			// A static program: it names no interpreter to load libraries.
			if bytes.Contains(body, []byte("/lib64/ld-linux")) || bytes.Contains(body, []byte("/lib/ld-linux")) {
				return errors.New("pail is not a static program")
			}
		default:
			return fmt.Errorf("unexpected file %q", name)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if !seen["pail"] || !seen["LICENSE"] {
		return errors.New("missing pail or LICENSE")
	}
	return nil
}

// arMembers reads the members of an ar archive, which a Debian package is.
func arMembers(data []byte) (map[string][]byte, error) {
	const magic = "!<arch>\n"
	if !bytes.HasPrefix(data, []byte(magic)) {
		return nil, errors.New("not an ar archive")
	}
	members := map[string][]byte{}
	for p := len(magic); p < len(data); {
		if len(data)-p < 60 || string(data[p+58:p+60]) != "`\n" {
			return nil, errors.New("invalid ar header")
		}
		name := strings.TrimRight(string(data[p:p+16]), " /")
		size, err := strconv.Atoi(strings.TrimSpace(string(data[p+48 : p+58])))
		if err != nil || size < 0 || p+60+size > len(data) {
			return nil, errors.New("invalid ar member size")
		}
		members[name] = data[p+60 : p+60+size]
		p += 60 + size + size%2
	}
	return members, nil
}

// verifyDeb checks the Debian package of a target: its control fields, and
// that it installs the desktop program of the archive in /opt/pail with the
// commands, the menu entry and the icon.
func verifyDeb(data []byte, version, arch string, files map[string]archiveFile) error {
	members, err := arMembers(data)
	if err != nil {
		return err
	}
	if string(members["debian-binary"]) != "2.0\n" {
		return errors.New("not a Debian package of format 2.0")
	}
	control := ""
	if err := walkTarGz(members["control.tar.gz"], func(h *tar.Header, body []byte) error {
		if h.Name == "./control" {
			control = string(body)
		}
		return nil
	}); err != nil {
		return fmt.Errorf("control: %w", err)
	}
	for _, line := range []string{
		"Package: pail",
		"Version: " + strings.Replace(version, "-", "~", 1),
		"Architecture: " + arch,
		"Depends: libgtk-4-1 (>= 4.14)",
		"Recommends: ca-certificates",
	} {
		if !strings.Contains("\n"+control, "\n"+line+"\n") {
			return fmt.Errorf("control lacks %q", line)
		}
	}
	if strings.Contains(control, "appindicator") {
		return errors.New("control still references appindicator")
	}
	want := map[string]bool{
		"./opt/pail/pail-desktop": false, "./opt/pail/pail": false, "./opt/pail/LICENSE": false,
		"./usr/bin/pail": false, "./usr/bin/pail-desktop": false,
		"./usr/share/applications/pail.desktop":           false,
		"./usr/share/icons/hicolor/256x256/apps/pail.png": false,
	}
	err = walkTarGz(members["data.tar.gz"], func(h *tar.Header, body []byte) error {
		if h.Typeflag == tar.TypeDir {
			return nil
		}
		if _, ok := want[h.Name]; !ok {
			return fmt.Errorf("unexpected file %q", h.Name)
		}
		want[h.Name] = true
		if h.Uid != 0 || h.Gid != 0 {
			return fmt.Errorf("%s: not owned by root", h.Name)
		}
		switch h.Name {
		case "./usr/bin/pail", "./usr/bin/pail-desktop":
			if h.Typeflag != tar.TypeSymlink || h.Linkname != "/opt/pail/"+strings.TrimPrefix(h.Name, "./usr/bin/") {
				return fmt.Errorf("%s: not a link to the program in /opt/pail", h.Name)
			}
			return nil
		}
		if h.Typeflag != tar.TypeReg {
			return fmt.Errorf("%s: not a regular file", h.Name)
		}
		executable := h.Name == "./opt/pail/pail-desktop" || h.Name == "./opt/pail/pail"
		if mode := fs.FileMode(h.Mode).Perm(); executable && mode != 0o755 || !executable && mode != 0o644 {
			return fmt.Errorf("%s: mode is %o", h.Name, mode)
		}
		switch h.Name {
		case "./opt/pail/pail-desktop":
			if sha256.Sum256(body) != files["pail-desktop"].sum {
				return errors.New("pail-desktop differs from the archive's")
			}
		case "./opt/pail/pail":
			if string(body) != dist.CLIScript {
				return errors.New("pail is not the script that starts the desktop program")
			}
		case "./usr/share/applications/pail.desktop":
			if !desktopEntryRunsApp(string(body), "/opt/pail/pail-desktop") {
				return errors.New("desktop entry names the wrong executable")
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("data: %w", err)
	}
	for name, present := range want {
		if !present {
			return fmt.Errorf("missing %s", name)
		}
	}
	return nil
}

// verifyRpm checks the RPM package header and dependencies.
func verifyRpm(data []byte) error {
	if len(data) < 1<<20 || !bytes.HasPrefix(data, []byte{0xed, 0xab, 0xee, 0xdb}) {
		return errors.New("not an RPM package")
	}
	hdr, err := rpmMainHeaderStore(data)
	if err != nil {
		return err
	}
	for _, want := range []string{
		"libgtk-4.so.1()(64bit)",
		"(gtk4 >= 4.14 or libgtk-4-1 >= 4.14)",
		"ca-certificates",
	} {
		if !bytes.Contains(hdr, append([]byte(want), 0)) {
			return fmt.Errorf("RPM header lacks %q", want)
		}
	}
	for _, forbidden := range []string{"libgtk-3", "appindicator"} {
		if bytes.Contains(hdr, []byte(forbidden)) {
			return fmt.Errorf("RPM header still references %q", forbidden)
		}
	}
	return nil
}

// rpmMainHeaderStore slices the uncompressed data store of an RPM package's
// main header (after the 96-byte lead and the 8-byte-aligned signature header).
func rpmMainHeaderStore(data []byte) ([]byte, error) {
	rpmHeaderMagic := []byte{0x8e, 0xad, 0xe8, 0x01, 0x00, 0x00, 0x00, 0x00}
	parseSection := func(off uint64, aligned bool) (store []byte, next uint64, err error) {
		if off+16 > uint64(len(data)) || !bytes.Equal(data[off:off+8], rpmHeaderMagic) {
			return nil, 0, errors.New("invalid RPM header")
		}
		nindex := uint64(binary.BigEndian.Uint32(data[off+8 : off+12]))
		hsize := uint64(binary.BigEndian.Uint32(data[off+12 : off+16]))
		storeStart := off + 16 + nindex*16
		storeEnd := storeStart + hsize
		if storeStart < off || storeEnd < storeStart || storeEnd > uint64(len(data)) {
			return nil, 0, errors.New("truncated RPM header")
		}
		next = storeEnd
		if aligned {
			if rem := hsize % 8; rem != 0 {
				next += 8 - rem
			}
		}
		return data[storeStart:storeEnd], next, nil
	}
	_, mainOff, err := parseSection(96, true)
	if err != nil {
		return nil, err
	}
	store, _, err := parseSection(mainOff, false)
	return store, err
}

// walkTarGz calls f with each entry of a .tar.gz and its contents.
func walkTarGz(data []byte, f func(h *tar.Header, body []byte) error) error {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		body, err := io.ReadAll(io.LimitReader(tr, 256<<20))
		if err != nil {
			return err
		}
		if err := f(h, body); err != nil {
			return err
		}
	}
}
