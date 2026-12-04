package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/DejavuMoe/Pail/internal/dist"
)

// The Linux packages for the system's package manager: a Debian package,
// written here, and an RPM package, made with rpmbuild. Both install Pail in
// /opt/pail for every user, with the commands pail and pail-desktop in
// /usr/bin, the entry of the application menu and the icon, and the package
// manager removes all of it again. A copy in /opt is not the user's to
// write, so it does not update itself: a newer package does. The archive with
// install.sh is the install that updates itself.

const (
	pkgDir         = "/opt/pail"
	pkgSummary     = "S3 storage manager"
	pkgDescription = "Pail is a desktop app and a command-line tool for Amazon S3 and\nS3-compatible object storage."
	pkgHomepage    = "https://pail.download"
	pkgMaintainer  = "Dejavu Moe <DejavuMoe@users.noreply.github.com>"
)

// pkgDesktopEntry is the entry of the application menu of a package.
const pkgDesktopEntry = "[Desktop Entry]\nType=Application\nName=Pail\nComment=" + pkgSummary +
	"\nExec=" + pkgDir + "/pail-desktop %u\nIcon=pail\nCategories=Network;Utility;\nMimeType=x-scheme-handler/pail;\nTerminal=false\n"

// pkgFile is a file a package installs: the contents of src, a file of the
// built target, or data.
type pkgFile struct {
	path string // where it is installed
	src  string
	data []byte
	mode int64
}

// pkgLink is a symbolic link a package installs.
type pkgLink struct{ path, target string }

// pkgContents is what the packages of a target install.
func pkgContents() ([]pkgFile, []pkgLink) {
	return []pkgFile{
		{path: pkgDir + "/pail-desktop", src: "pail-desktop", mode: 0o755},
		{path: pkgDir + "/pail", data: []byte(dist.CLIScript), mode: 0o755},
		{path: pkgDir + "/LICENSE", src: "LICENSE", mode: 0o644},
		{path: "/usr/share/applications/pail.desktop", data: []byte(pkgDesktopEntry), mode: 0o644},
		{path: "/usr/share/icons/hicolor/256x256/apps/pail.png", src: "pail.png", mode: 0o644},
	}, []pkgLink{
		{"/usr/bin/pail", pkgDir + "/pail"},
		{"/usr/bin/pail-desktop", pkgDir + "/pail-desktop"},
	}
}

// packageVersion writes a version for the package managers, which read a
// hyphen as the start of the package's revision: a pre-release follows a
// tilde, which sorts it before its release (0.8.0~rc.1).
func packageVersion(version string) string {
	return strings.Replace(version, "-", "~", 1)
}

func debName(version, arch string) string { return "Pail-v" + version + "-linux-" + arch + ".deb" }
func rpmName(version, arch string) string { return "Pail-v" + version + "-linux-" + arch + ".rpm" }

// writeDeb writes the Debian package of a Linux target built in dir.
func writeDeb(dir, out, version, arch string) (string, error) {
	files, links := pkgContents()
	now := time.Now()
	data, dataGz := newTarGz()
	made := map[string]bool{}
	mkdirs := func(p string) {
		parts := strings.Split(strings.Trim(filepath.ToSlash(filepath.Dir(p)), "/"), "/")
		for i := range parts {
			d := "./" + strings.Join(parts[:i+1], "/") + "/"
			if !made[d] {
				made[d] = true
				data.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: d, Mode: 0o755, ModTime: now, Uname: "root", Gname: "root"})
			}
		}
	}
	var size int64
	for _, f := range files {
		body := f.data
		if f.src != "" {
			b, err := os.ReadFile(filepath.Join(dir, f.src))
			if err != nil {
				return "", err
			}
			body = b
		}
		mkdirs(f.path)
		if err := data.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "." + f.path, Mode: f.mode, Size: int64(len(body)), ModTime: now, Uname: "root", Gname: "root"}); err != nil {
			return "", err
		}
		if _, err := data.Write(body); err != nil {
			return "", err
		}
		size += int64(len(body))
	}
	for _, l := range links {
		mkdirs(l.path)
		if err := data.WriteHeader(&tar.Header{Typeflag: tar.TypeSymlink, Name: "." + l.path, Linkname: l.target, Mode: 0o777, ModTime: now, Uname: "root", Gname: "root"}); err != nil {
			return "", err
		}
	}
	dataBytes, err := dataGz()
	if err != nil {
		return "", err
	}

	control := fmt.Sprintf(`Package: pail
Version: %s
Architecture: %s
Maintainer: %s
Installed-Size: %d
Depends: libgtk-3-0t64 | libgtk-3-0
Recommends: libayatana-appindicator3-1, ca-certificates
Section: net
Priority: optional
Homepage: %s
Description: %s
 %s
`, packageVersion(version), arch, pkgMaintainer, (size+1023)/1024, pkgHomepage, pkgSummary, strings.ReplaceAll(pkgDescription, "\n", "\n "))
	ctl, ctlGz := newTarGz()
	ctl.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: "./", Mode: 0o755, ModTime: now, Uname: "root", Gname: "root"})
	if err := ctl.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "./control", Mode: 0o644, Size: int64(len(control)), ModTime: now, Uname: "root", Gname: "root"}); err != nil {
		return "", err
	}
	ctl.Write([]byte(control))
	ctlBytes, err := ctlGz()
	if err != nil {
		return "", err
	}

	// A Debian package is an ar archive of three members.
	var deb bytes.Buffer
	deb.WriteString("!<arch>\n")
	for _, m := range []struct {
		name string
		body []byte
	}{{"debian-binary", []byte("2.0\n")}, {"control.tar.gz", ctlBytes}, {"data.tar.gz", dataBytes}} {
		fmt.Fprintf(&deb, "%-16s%-12d%-6d%-6d%-8s%-10d`\n", m.name, now.Unix(), 0, 0, "100644", len(m.body))
		deb.Write(m.body)
		if len(m.body)%2 == 1 {
			deb.WriteByte('\n')
		}
	}
	name := debName(version, arch)
	return name, os.WriteFile(filepath.Join(out, name), deb.Bytes(), 0o644)
}

// newTarGz returns a tar writer and the function that ends the archive and
// returns it, compressed.
func newTarGz() (*tar.Writer, func() ([]byte, error)) {
	var b bytes.Buffer
	gz, _ := gzip.NewWriterLevel(&b, gzip.BestCompression)
	tw := tar.NewWriter(gz)
	return tw, func() ([]byte, error) {
		if err := tw.Close(); err != nil {
			return nil, err
		}
		if err := gz.Close(); err != nil {
			return nil, err
		}
		return b.Bytes(), nil
	}
}

// rpmArch maps GOARCH to the architectures of RPM.
var rpmArch = map[string]string{"amd64": "x86_64", "arm64": "aarch64"}

// findRpmbuild returns rpmbuild: PAIL_RPMBUILD, else the one on the PATH,
// else "" (no RPM package is made).
func findRpmbuild() string {
	if p := os.Getenv("PAIL_RPMBUILD"); p != "" {
		return p
	}
	if p, err := exec.LookPath("rpmbuild"); err == nil {
		return p
	}
	return ""
}

// rpmSpec is the spec file of the RPM package: it installs the files staged
// in src, named by their base names, and makes the links.
func rpmSpec(version, arch, src string) string {
	files, links := pkgContents()
	var install, list strings.Builder
	for _, f := range files {
		fmt.Fprintf(&install, "install -D -m %o %s %%{buildroot}%s\n", f.mode, filepath.ToSlash(filepath.Join(src, filepath.Base(f.path))), f.path)
		fmt.Fprintf(&list, "%s\n", f.path)
	}
	for _, l := range links {
		fmt.Fprintf(&install, "mkdir -p %%{buildroot}%s\nln -s %s %%{buildroot}%s\n", filepath.ToSlash(filepath.Dir(l.path)), l.target, l.path)
		fmt.Fprintf(&list, "%s\n", l.path)
	}
	return `Name: pail
Version: ` + packageVersion(version) + `
Release: 1
Summary: ` + pkgSummary + `
License: MIT
URL: ` + pkgHomepage + `
AutoReqProv: no
Requires: libgtk-3.so.0()(64bit)
Recommends: libayatana-appindicator3.so.1()(64bit)
Recommends: ca-certificates

%description
` + pkgDescription + `

%install
rm -rf %{buildroot}
` + install.String() + `
%files
%dir ` + pkgDir + `
` + list.String()
}

// buildRpm makes the RPM package of a Linux target built in dir.
func buildRpm(rpmbuild, stage, dir, out, version, arch string) (string, error) {
	top := filepath.Join(stage, "rpm-"+arch)
	src := filepath.Join(top, "files")
	if err := os.MkdirAll(src, 0o755); err != nil {
		return "", err
	}
	files, _ := pkgContents()
	for _, f := range files {
		body := f.data
		if f.src != "" {
			b, err := os.ReadFile(filepath.Join(dir, f.src))
			if err != nil {
				return "", err
			}
			body = b
		}
		if err := os.WriteFile(filepath.Join(src, filepath.Base(f.path)), body, 0o644); err != nil {
			return "", err
		}
	}
	spec := filepath.Join(top, "pail.spec")
	if err := os.WriteFile(spec, []byte(rpmSpec(version, arch, src)), 0o644); err != nil {
		return "", err
	}
	// The programs are packaged as they were built: not stripped, compiled or
	// scanned again. gzip is the payload every RPM reads.
	cmd := exec.Command(rpmbuild, "-bb", "--quiet", "--target", rpmArch[arch],
		"--define", "_topdir "+filepath.ToSlash(top),
		"--define", "_rpmdir "+filepath.ToSlash(filepath.Join(top, "out")),
		"--define", "_rpmfilename pail.rpm",
		"--define", "_binary_payload w9.gzdio",
		"--define", "_build_id_links none",
		"--define", "debug_package %{nil}",
		"--define", "__os_install_post %{nil}",
		spec)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("rpmbuild: %w", err)
	}
	name := rpmName(version, arch)
	b, err := os.ReadFile(filepath.Join(top, "out", "pail.rpm"))
	if err != nil {
		return "", err
	}
	return name, os.WriteFile(filepath.Join(out, name), b, 0o644)
}

// cliArchiveName is the archive of the command line tool alone.
func cliArchiveName(version, arch string) string {
	return "Pail-v" + version + "-linux-" + arch + "-cli.tar.gz"
}

// dmgName is the disk image of a macOS target, which the release workflow
// makes on a Mac from the archive of the target.
func dmgName(version, arch string) string { return "Pail-v" + version + "-darwin-" + arch + ".dmg" }
