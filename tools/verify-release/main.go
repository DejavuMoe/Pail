// Command verify-release checks the complete release before it is published.
package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"debug/buildinfo"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/DejavuMoe/Pail/internal/buildstamp"
	"github.com/DejavuMoe/Pail/internal/dist"
	"github.com/DejavuMoe/Pail/internal/selfupdate"
	"github.com/DejavuMoe/Pail/internal/updatefmt"
)

func main() {
	dir := flag.String("dir", "", "release directory")
	version := flag.String("version", "", "semantic version without v")
	targets := flag.String("targets", "windows/amd64,windows/arm64,linux/amd64,linux/arm64,darwin/amd64,darwin/arm64", "comma-separated targets")
	installers := flag.Bool("require-installers", false, "fail when a Windows target has no installer or a Linux target no RPM package")
	dmg := flag.Bool("require-dmg", false, "fail when a macOS target has no disk image")
	budgetFile := flag.String("budget", "", "size budget file (tools/verify-release/budget.json): fail when a target weighs more than it allows")
	flag.Parse()
	var bud *budget
	if *budgetFile != "" {
		var err error
		if bud, err = loadBudget(*budgetFile); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	if err := verify(*dir, *version, strings.Split(*targets, ","), *installers, *dmg, bud); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("Verified release archives, checksums, binary targets and executable permissions")
}

// verify checks the release in dir. With a budget, it also checks that no target
// weighs more than the budget allows.
func verify(dir, version string, targets []string, requireInstallers, requireDmg bool, bud *budget) error {
	installers := 0
	if dir == "" || version == "" {
		return fmt.Errorf("-dir and -version are required")
	}
	sums, err := os.ReadFile(filepath.Join(dir, "SHA256SUMS"))
	if err != nil {
		return err
	}
	sumLines := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(sums), "\r\n", "\n")), "\n")
	expected := map[string]bool{"SHA256SUMS": true}
	for _, target := range targets {
		osName, arch, ok := strings.Cut(target, "/")
		if !ok || !slices.Contains([]string{"windows", "linux", "darwin"}, osName) || !slices.Contains([]string{"amd64", "arm64"}, arch) {
			return fmt.Errorf("unsupported target %q", target)
		}
		base := "Pail-v" + version + "-" + osName + "-" + arch
		ext := ".zip"
		if osName == "linux" {
			ext = ".tar.gz"
		}
		name := base + ext
		if expected[name] {
			return fmt.Errorf("duplicate target %q", target)
		}
		expected[name] = true
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		line := fmt.Sprintf("%x  %s", sha256.Sum256(data), name)
		if !slices.Contains(sumLines, line) {
			return fmt.Errorf("%s: checksum missing or incorrect", name)
		}
		files, err := verifyArchive(data, archiveRoot, version, osName, arch)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		measured := sizes{archive: int64(len(data)), desktop: files[desktopRel(osName)].size}
		update := selfupdate.ArchiveName(version, osName+"-"+arch)
		expected[update] = true
		data, err = os.ReadFile(filepath.Join(dir, update))
		if err != nil {
			return err
		}
		measured.update = int64(len(data))
		if err := verifyUpdateArchive(data, files, osName); err != nil {
			return fmt.Errorf("%s: %w", update, err)
		}
		if bud != nil {
			if err := bud.check(target, measured); err != nil {
				return err
			}
		}
		for _, x := range extras(version, osName, arch, files, requireInstallers, requireDmg) {
			data, err := os.ReadFile(filepath.Join(dir, x.name))
			if os.IsNotExist(err) && !x.required {
				continue
			}
			if err != nil {
				return err
			}
			expected[x.name] = true
			installers++
			if !slices.Contains(sumLines, fmt.Sprintf("%x  %s", sha256.Sum256(data), x.name)) {
				return fmt.Errorf("%s: checksum missing or incorrect", x.name)
			}
			if err := x.check(data); err != nil {
				return fmt.Errorf("%s: %w", x.name, err)
			}
		}
	}
	if len(sumLines) != len(targets)+installers {
		return fmt.Errorf("unexpected checksum entries")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !expected[e.Name()] || !e.Type().IsRegular() {
			return fmt.Errorf("unexpected release output %s", e.Name())
		}
	}
	return nil
}

// desktopEntryRunsApp reports whether a Linux desktop entry starts the
// desktop app and registers it for pail:// links: its Exec line is the
// executable followed by the %u that hands it the link, and it declares the
// pail scheme handler.
func desktopEntryRunsApp(entry, desktop string) bool {
	return strings.Contains(entry, "\nExec="+desktop+" %u\n") && strings.Contains(entry, "\nMimeType=x-scheme-handler/pail;\n")
}

// checkBuildInfo verifies the build information embedded in a release binary.
func checkBuildInfo(info *debug.BuildInfo, body []byte, rel string, desktop bool, version, osName, arch string) error {
	settings := map[string]string{}
	for _, s := range info.Settings {
		settings[s.Key] = s.Value
	}
	pkg := "github.com/DejavuMoe/Pail/cmd/pail"
	if desktop {
		pkg += "-desktop"
	}
	if settings["GOOS"] != osName || settings["GOARCH"] != arch || settings["CGO_ENABLED"] != "0" || info.Path != pkg {
		return fmt.Errorf("%s: incorrect platform, cgo or executable package", rel)
	}
	// The desktop app is a production build of mygo: without its inspector,
	// library downloader, or embedded web view.
	if desktop {
		tags := strings.Split(settings["-tags"], ",")
		for _, want := range []string{"mygo_noinspector", "mygo_nodownload", "mygo_nowebview"} {
			if !slices.Contains(tags, want) {
				return fmt.Errorf("%s: not built with the tag %s", rel, want)
			}
		}
	}
	ldflags, recorded := settings["-ldflags"]
	if recorded || settings["-trimpath"] != "true" {
		declared := ""
		fields := strings.Fields(ldflags)
		for i, f := range fields {
			if f == "-X" && i+1 < len(fields) {
				if value, ok := strings.CutPrefix(fields[i+1], buildstamp.Var+"="); ok {
					declared, _ = buildstamp.Parse(value)
				}
			}
		}
		if declared != version {
			return fmt.Errorf("%s: the build does not stamp version %s in its -ldflags", rel, version)
		}
	}
	actual, err := binaryVersion(body, osName, arch)
	if err != nil {
		return fmt.Errorf("%s: read version: %w", rel, err)
	}
	if actual != version {
		return fmt.Errorf("%s: version is %q, want %q", rel, actual, version)
	}
	return nil
}

// checkLauncher verifies the build information of pail.exe, which starts the
// desktop program as the command line tool.
func checkLauncher(info *debug.BuildInfo, rel, osName, arch string) error {
	settings := map[string]string{}
	for _, s := range info.Settings {
		settings[s.Key] = s.Value
	}
	if settings["GOOS"] != osName || settings["GOARCH"] != arch || settings["CGO_ENABLED"] != "0" || info.Path != dist.LauncherPackage {
		return fmt.Errorf("%s: incorrect platform, cgo or executable package", rel)
	}
	return nil
}

// archiveRoot is the folder the user archives extract to (tools/release).
const archiveRoot = "Pail"

// archiveFile is a regular file of an archive.
type archiveFile struct {
	mode fs.FileMode
	sum  [32]byte
	size int64
}

// verifyArchive checks a user archive, whose entries are all under base, and
// returns its files, keyed by their path under base.
func verifyArchive(data []byte, base, version, osName, arch string) (map[string]archiveFile, error) {
	exe := ""
	if osName == "windows" {
		exe = ".exe"
	}
	cli := "pail" + exe
	desktop := "pail-desktop" + exe
	cliPath, desktopPath := cli, desktop
	required := map[string]bool{"LICENSE": false}
	if osName == "darwin" {
		cliPath = "Pail.app/Contents/MacOS/" + cli
		desktopPath = "Pail.app/Contents/MacOS/" + desktop
		required["Pail.app/Contents/Info.plist"] = false
		required["Pail.app/Contents/Resources/pail.icns"] = false
	} else {
		required[updatefmt.FileList] = false
	}
	if osName == "linux" {
		required["pail.desktop"], required["pail.png"], required["install.sh"] = false, false, false
	}
	required[cliPath], required[desktopPath] = false, false
	files := map[string]archiveFile{}
	seen := map[string]bool{}
	check := func(name string, mode fs.FileMode, r io.Reader) error {
		if !strings.HasPrefix(name, base+"/") || strings.Contains(name, "\\") || strings.Contains(name, "/../") || seen[name] {
			return fmt.Errorf("invalid or duplicate path %q", name)
		}
		seen[name] = true
		if mode.IsDir() {
			return nil
		}
		if !mode.IsRegular() {
			return fmt.Errorf("non-regular file %q", name)
		}
		rel := strings.TrimPrefix(name, base+"/")
		if _, ok := required[rel]; !ok {
			return fmt.Errorf("unexpected file %q", rel)
		}
		body, err := io.ReadAll(io.LimitReader(r, 256<<20))
		if err != nil || len(body) == 0 || len(body) == 256<<20 {
			return fmt.Errorf("invalid file contents %q: %v", rel, err)
		}
		required[rel] = true
		files[rel] = archiveFile{mode.Perm(), sha256.Sum256(body), int64(len(body))}
		executable := rel == cliPath || rel == desktopPath || rel == "install.sh"
		if want := fs.FileMode(0o644); executable && mode.Perm() != 0o755 || !executable && mode.Perm() != want {
			return fmt.Errorf("%s: mode is %o", rel, mode.Perm())
		}
		switch {
		case rel == desktopPath:
			info, err := buildinfo.Read(bytes.NewReader(body))
			if err != nil {
				return err
			}
			if err := checkBuildInfo(info, body, rel, true, version, osName, arch); err != nil {
				return err
			}
		case rel == cliPath && osName == "windows":
			// The command line tool is part of the desktop program; pail.exe
			// starts it.
			info, err := buildinfo.Read(bytes.NewReader(body))
			if err != nil {
				return err
			}
			if err := checkLauncher(info, rel, osName, arch); err != nil {
				return err
			}
		case rel == cliPath:
			if string(body) != dist.CLIScript {
				return fmt.Errorf("%s: not the script that starts the desktop program as the command line tool", rel)
			}
		}
		if rel == "pail.desktop" && !desktopEntryRunsApp(string(body), desktop) {
			return fmt.Errorf("desktop entry names the wrong executable")
		}
		if rel == "Pail.app/Contents/Info.plist" && !strings.Contains(string(body), "<key>CFBundleExecutable</key><string>"+desktop+"</string>") {
			return fmt.Errorf("app bundle names the wrong executable")
		}
		return nil
	}
	if err := walkArchive(data, osName == "linux", check); err != nil {
		return nil, err
	}
	for name, present := range required {
		if !present {
			return nil, fmt.Errorf("missing %s", name)
		}
	}
	// The list of what the version installs names its top-level entries.
	if osName != "darwin" {
		var top []string
		for name := range files {
			t, _, _ := strings.Cut(name, "/")
			if t != updatefmt.FileList && !slices.Contains(top, t) {
				top = append(top, t)
			}
		}
		slices.Sort(top)
		list, err := archiveText(data, osName == "linux", base+"/"+updatefmt.FileList)
		if err != nil {
			return nil, err
		}
		if got := updatefmt.ParseFileList([]byte(list)); !slices.Equal(got, top) {
			return nil, fmt.Errorf("%s names %q, want %q", updatefmt.FileList, got, top)
		}
	}
	return files, nil
}

// verifyUpdateArchive checks that the update archive of a target holds the
// files of its user archive at its root (the app bundle only on macOS), with
// the same contents and modes.
func verifyUpdateArchive(data []byte, user map[string]archiveFile, osName string) error {
	want := map[string]archiveFile{}
	for name, f := range user {
		if osName != "darwin" || strings.HasPrefix(name, "Pail.app/") {
			want[name] = f
		}
	}
	got := map[string]archiveFile{}
	err := walkArchive(data, true, func(name string, mode fs.FileMode, r io.Reader) error {
		if !fs.ValidPath(strings.TrimSuffix(name, "/")) || strings.Contains(name, "\\") {
			return fmt.Errorf("invalid path %q", name)
		}
		if mode.IsDir() {
			return nil
		}
		if !mode.IsRegular() {
			return fmt.Errorf("non-regular file %q", name)
		}
		if _, dup := got[name]; dup {
			return fmt.Errorf("duplicate path %q", name)
		}
		body, err := io.ReadAll(io.LimitReader(r, 256<<20))
		if err != nil {
			return err
		}
		got[name] = archiveFile{mode.Perm(), sha256.Sum256(body), int64(len(body))}
		return nil
	})
	if err != nil {
		return err
	}
	for name, f := range want {
		g, ok := got[name]
		switch {
		case !ok:
			return fmt.Errorf("missing %s", name)
		case g != f:
			return fmt.Errorf("%s differs from the user archive's", name)
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			return fmt.Errorf("unexpected file %q", name)
		}
	}
	return nil
}

// walkArchive calls f with each entry of a .tar.gz or .zip archive.
func walkArchive(data []byte, tarball bool, f func(name string, mode fs.FileMode, r io.Reader) error) error {
	if tarball {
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
			if err := f(h.Name, h.FileInfo().Mode(), tr); err != nil {
				return err
			}
		}
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	for _, zf := range zr.File {
		r, err := zf.Open()
		if err != nil {
			return err
		}
		err = f(zf.Name, zf.Mode(), r)
		r.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// archiveText returns the content of the file name of an archive.
func archiveText(data []byte, tarball bool, name string) (string, error) {
	var text string
	found := false
	err := walkArchive(data, tarball, func(n string, _ fs.FileMode, r io.Reader) error {
		if n != name {
			return nil
		}
		b, err := io.ReadAll(io.LimitReader(r, 1<<20))
		text, found = string(b), true
		return err
	})
	if err == nil && !found {
		err = fmt.Errorf("missing %s", name)
	}
	return text, err
}
