// Command release builds and verifies Pail archives using only the Go toolchain.
//
//	go run ./tools/release -version 0.2.0
package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/DejavuMoe/Pail/internal/buildstamp"
	"github.com/DejavuMoe/Pail/internal/dist"
	"github.com/DejavuMoe/Pail/internal/selfupdate"
	"github.com/DejavuMoe/Pail/internal/updatefmt"
)

const allTargets = "windows/amd64,windows/arm64,linux/amd64,linux/arm64,darwin/amd64,darwin/arm64"

var versionRE = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(-(0|[1-9]\d*|\d*[A-Za-z-][0-9A-Za-z-]*)(\.(0|[1-9]\d*|\d*[A-Za-z-][0-9A-Za-z-]*))*)?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`)

func main() {
	version := flag.String("version", "", "required SemVer without v")
	targetList := flag.String("targets", allTargets, "comma-separated OS/architecture targets")
	outDir := flag.String("out-dir", "", "output parent directory (default: <repo>/build/release)")
	cliOnly := flag.Bool("cli-only", false, "build CLI-only local archives; not a complete release")
	installers := flag.Bool("require-installers", false, "fail when the Windows installers (NSIS) or the RPM packages (rpmbuild) cannot be made")
	flag.Parse()
	if err := release(*version, *targetList, *outDir, *cliOnly, *installers); err != nil {
		fmt.Fprintln(os.Stderr, "release:", err)
		os.Exit(1)
	}
}

func targets(list string) ([]string, error) {
	var result []string
	for _, s := range strings.Split(list, ",") {
		s = strings.TrimSpace(s)
		if !slices.Contains(strings.Split(allTargets, ","), s) || slices.Contains(result, s) {
			return nil, fmt.Errorf("unsupported or duplicate target %q", s)
		}
		result = append(result, s)
	}
	return result, nil
}

func findRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err == nil && strings.HasPrefix(string(b), "module github.com/DejavuMoe/Pail\n") {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("run inside the Pail repository")
		}
		dir = parent
	}
}

func release(version, targetList, outDir string, cliOnly, requireInstallers bool) error {
	if !versionRE.MatchString(version) {
		return fmt.Errorf("invalid -version %q: expected SemVer without v", version)
	}
	ts, err := targets(targetList)
	if err != nil {
		return err
	}
	root, err := findRoot()
	if err != nil {
		return err
	}
	if outDir == "" {
		outDir = filepath.Join(root, "build", "release")
	}
	outDir, err = filepath.Abs(outDir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	// Build in an owned temporary directory; failures leave the previous release intact.
	stage, err := os.MkdirTemp(outDir, ".pail-build-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	out := filepath.Join(stage, "archives")
	if err := os.Mkdir(out, 0o755); err != nil {
		return err
	}
	packer := filepath.Join(stage, "pack")
	if runtime.GOOS == "windows" {
		packer += ".exe"
	}
	if err := goRun(root, runtime.GOOS, runtime.GOARCH, "build", "-o", packer, "./tools/pack"); err != nil {
		return err
	}
	if !cliOnly && slices.ContainsFunc(ts, func(t string) bool { return strings.HasPrefix(t, "windows/") }) {
		restore, err := versionSyso(root, stage, version)
		if err != nil {
			return err
		}
		defer restore()
	}
	// The Windows installers need NSIS; without it a local build makes none.
	makensis := findMakensis()
	if !cliOnly && makensis == "" && slices.ContainsFunc(ts, func(t string) bool { return strings.HasPrefix(t, "windows/") }) {
		if requireInstallers {
			return errors.New("makensis (NSIS) is not installed: no Windows installer can be made")
		}
		fmt.Println("makensis (NSIS) is not installed: making no Windows installer")
	}
	rpmbuild := findRpmbuild()
	if !cliOnly && rpmbuild == "" && slices.ContainsFunc(ts, func(t string) bool { return strings.HasPrefix(t, "linux/") }) {
		if requireInstallers {
			return errors.New("rpmbuild is not installed: no RPM package can be made")
		}
		fmt.Println("rpmbuild is not installed: making no RPM package")
	}
	// The targets are built at the same time: each has its own folders under
	// stage, and the archives are told apart by name. The Windows resources are
	// written once, above, before any build reads them. What is written, below,
	// is in the order of the targets.
	b := &builder{root: root, stage: stage, out: out, packer: packer, makensis: makensis, rpmbuild: rpmbuild, version: version, cliOnly: cliOnly}
	built := make([][]string, len(ts))
	errs := make([]error, len(ts))
	slots := make(chan struct{}, max(1, min(len(ts), runtime.GOMAXPROCS(0))))
	var wg sync.WaitGroup
	for i, target := range ts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			built[i], errs[i] = b.target(target)
		}()
	}
	wg.Wait()
	var sums strings.Builder
	for i := range ts {
		if errs[i] != nil {
			return errs[i]
		}
		for _, name := range built[i] {
			sum, err := fileSum(filepath.Join(out, name))
			if err != nil {
				return err
			}
			fmt.Fprintf(&sums, "%x  %s\n", sum, name)
			fmt.Println("built", name)
		}
	}
	if err := os.WriteFile(filepath.Join(out, "SHA256SUMS"), []byte(sums.String()), 0o644); err != nil {
		return err
	}
	if !cliOnly {
		// The size budget catches a build that has grown before it is published.
		budget := filepath.Join(root, "tools", "verify-release", "budget.json")
		verifyArgs := []string{"run", "./tools/verify-release", "-dir", out, "-version", version, "-targets", strings.Join(ts, ","), "-budget", budget}
		if requireInstallers {
			verifyArgs = append(verifyArgs, "-require-installers")
		}
		if err := goRun(root, runtime.GOOS, runtime.GOARCH, verifyArgs...); err != nil {
			return err
		}
	} else {
		fmt.Println("CLI-only local build: not verified as a complete release")
	}
	if err := publish(outDir, version, out); err != nil {
		return err
	}
	fmt.Println("output directory:", filepath.Join(outDir, version))
	return nil
}

// builder builds the targets of a release into stage.
type builder struct {
	root, stage, out, packer string
	makensis, rpmbuild       string
	version                  string
	cliOnly                  bool
}

// target builds a target into its folder under b.stage, packs it into b.out,
// and returns the names of the files it wrote there. It may run at the same
// time as other targets: it touches only files named for its OS and
// architecture.
func (b *builder) target(target string) ([]string, error) {
	root, stage, out, packer, makensis, rpmbuild, version, cliOnly := b.root, b.stage, b.out, b.packer, b.makensis, b.rpmbuild, b.version, b.cliOnly
	osName, arch, _ := strings.Cut(target, "/")
	base := "Pail-v" + version + "-" + osName + "-" + arch
	dir := filepath.Join(stage, base)
	if err := os.Mkdir(dir, 0o755); err != nil {
		return nil, err
	}
	var executables []string
	for _, app := range []string{"pail-desktop", "pail"} {
		if cliOnly && app == "pail-desktop" {
			continue
		}
		name := executable(app, osName)
		executables = append(executables, name)
		// The command line tool is part of the desktop program. pail starts
		// it: a script, and on Windows a console program, as shells neither
		// give a program of the GUI subsystem a console nor wait for it.
		if app == "pail" && !cliOnly {
			if osName != "windows" {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(dist.CLIScript), 0o755); err != nil {
					return nil, err
				}
				continue
			}
			if err := goRun(root, osName, arch, "build", "-trimpath", "-ldflags", "-s -w", "-o", filepath.Join(dir, name), "./cmd/pail-launcher"); err != nil {
				return nil, fmt.Errorf("%s pail-launcher: %w", target, err)
			}
			continue
		}
		args := []string{"build", "-trimpath"}
		ld := "-s -w " + buildstamp.LDFlag(version)
		if app == "pail-desktop" {
			// A production build: no developer tools (mygo.IsDev is false).
			ld += " " + mygoProduction
			if osName == "windows" {
				ld += " -H windowsgui"
			}
			args = append(args, "-tags", desktopTags)
		}
		args = append(args, "-ldflags", ld, "-o", filepath.Join(dir, name), "./cmd/"+app)
		if err := goRun(root, osName, arch, args...); err != nil {
			return nil, fmt.Errorf("%s %s: %w", target, app, err)
		}
	}
	if err := copyFile(filepath.Join(root, "LICENSE"), filepath.Join(dir, "LICENSE")); err != nil {
		return nil, err
	}
	if !cliOnly {
		if err := launchAssets(root, dir, version, osName, arch); err != nil {
			return nil, err
		}
	}
	if osName == "linux" && !cliOnly {
		executables = append(executables, "install.sh")
	}
	// What this version installs, from which an update knows what to
	// remove; app bundles are replaced whole.
	if osName != "darwin" {
		if err := writeFileList(dir); err != nil {
			return nil, err
		}
	}
	archive := base + ".zip"
	if osName == "linux" {
		archive = base + ".tar.gz"
	}
	file := filepath.Join(out, archive)
	if err := runPacker(packer, "-C", dir, "-o", file, "-prefix", archiveRoot, "-exec", strings.Join(executables, ",")); err != nil {
		return nil, fmt.Errorf("pack %s: %w", target, err)
	}
	if !cliOnly {
		// The update archive: the app at its root, signed in the release
		// workflow (tools/updates).
		update := []string{"-C", dir, "-o", filepath.Join(out, updateArchive(version, osName, arch)), "-exec", strings.Join(executables, ",")}
		if osName == "darwin" {
			update = append(update, "-entries", "Pail.app")
		}
		if err := runPacker(packer, update...); err != nil {
			return nil, fmt.Errorf("pack the update of %s: %w", target, err)
		}
	}
	built := []string{archive}
	if osName == "windows" && !cliOnly && makensis != "" {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		var files []string
		for _, e := range entries {
			files = append(files, e.Name())
		}
		name, err := buildInstaller(makensis, root, stage, dir, out, version, arch, files)
		if err != nil {
			return nil, fmt.Errorf("installer of %s: %w", target, err)
		}
		built = append(built, name)
	}
	if osName == "linux" && !cliOnly {
		// The command line tool alone, a static program for servers and
		// containers, where the desktop program and its libraries are not.
		cliDir := filepath.Join(stage, base+"-cli")
		if err := os.Mkdir(cliDir, 0o755); err != nil {
			return nil, err
		}
		if err := goRun(root, osName, arch, "build", "-trimpath", "-ldflags", "-s -w "+buildstamp.LDFlag(version), "-o", filepath.Join(cliDir, "pail"), "./cmd/pail"); err != nil {
			return nil, fmt.Errorf("%s pail: %w", target, err)
		}
		if err := copyFile(filepath.Join(root, "LICENSE"), filepath.Join(cliDir, "LICENSE")); err != nil {
			return nil, err
		}
		cli := cliArchiveName(version, arch)
		if err := runPacker(packer, "-C", cliDir, "-o", filepath.Join(out, cli), "-exec", "pail"); err != nil {
			return nil, fmt.Errorf("pack the command line tool of %s: %w", target, err)
		}
		deb, err := writeDeb(dir, out, version, arch)
		if err != nil {
			return nil, fmt.Errorf("the Debian package of %s: %w", target, err)
		}
		built = append(built, cli, deb)
		if rpmbuild != "" {
			rpm, err := buildRpm(rpmbuild, stage, dir, out, version, arch)
			if err != nil {
				return nil, fmt.Errorf("the RPM package of %s: %w", target, err)
			}
			built = append(built, rpm)
		}
	}
	return built, nil
}

// fileSum is the SHA-256 of a file.
func fileSum(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	hash := sha256.New()
	_, err = io.Copy(hash, f)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return hash.Sum(nil), err
}

func goRun(root, osName, arch string, args ...string) error {
	cmd := exec.Command("go", args...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GOOS="+osName, "GOARCH="+arch, "CGO_ENABLED=0")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

// Build settings of the desktop app: mygo's production mode, without its
// inspector and library downloader, as `mygo build` makes it, and without
// WebView2 on Windows (mygo_nowebview): Pail draws all of its interface
// itself and opens no web page, so the code that loads and drives a web view
// is some 360 KB it never runs.
const (
	mygoProduction = "-X github.com/egoist/mygo.production=1"
	desktopTags    = "mygo_noinspector,mygo_nodownload,mygo_nowebview"
)

// archiveRoot is the folder the user archives extract to. It has no version:
// updates replace its contents, so a version in its name would go stale.
const archiveRoot = "Pail"

// executable is the file name of a program; it stays the same across
// versions, as updates replace the files in place.
func executable(app, osName string) string {
	if osName == "windows" {
		return app + ".exe"
	}
	return app
}

// updateArchive is the name of the update archive of a target, as
// internal/selfupdate.ArchiveName.
func updateArchive(version, osName, arch string) string {
	return selfupdate.ArchiveName(version, osName+"-"+arch)
}

func runPacker(packer string, args ...string) error {
	cmd := exec.Command(packer, args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

// writeFileList writes the updatefmt.FileList of dir, naming its entries.
func writeFileList(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return updatefmt.WriteFileList(dir, names)
}

func copyFile(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, b, 0o644)
}

// renameInRoot is os.Root.Rename; tests replace it to inject failures.
var renameInRoot = func(r *os.Root, oldname, newname string) error { return r.Rename(oldname, newname) }

// publish only replaces a directory containing this version's known release files.
func publish(parent, version, source string) error {
	if !versionRE.MatchString(version) {
		return fmt.Errorf("unsafe release directory %q", version)
	}
	r, err := os.OpenRoot(parent)
	if err != nil {
		return err
	}
	defer r.Close()
	rel, err := filepath.Rel(parent, source)
	if err != nil {
		return err
	}
	if !filepath.IsLocal(rel) || rel == version || strings.HasPrefix(rel, version+string(filepath.Separator)) {
		return errors.New("release source must be a separate staging directory inside output parent")
	}
	srcInfo, err := r.Lstat(rel)
	if err != nil {
		return err
	}
	if !srcInfo.IsDir() || srcInfo.Mode()&os.ModeSymlink != 0 {
		return errors.New("release source must be a directory, not a link")
	}
	info, err := r.Lstat(version)
	if err == nil {
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return errors.New("refusing to replace linked or non-directory release output")
		}
		entries, err := os.ReadDir(filepath.Join(parent, version))
		if err != nil {
			return err
		}
		allowed := map[string]bool{"SHA256SUMS": true}
		for _, target := range strings.Split(allTargets, ",") {
			ext := ".zip"
			if strings.HasPrefix(target, "linux/") {
				ext = ".tar.gz"
			}
			allowed["Pail-v"+version+"-"+strings.ReplaceAll(target, "/", "-")+ext] = true
			osName, arch, _ := strings.Cut(target, "/")
			allowed[updateArchive(version, osName, arch)] = true
			switch osName {
			case "windows":
				allowed[installerName(version, arch)] = true
			case "linux":
				allowed[cliArchiveName(version, arch)] = true
				allowed[debName(version, arch)] = true
				allowed[rpmName(version, arch)] = true
			case "darwin":
				allowed[dmgName(version, arch)] = true
			}
		}
		for _, e := range entries {
			if !e.Type().IsRegular() || !allowed[e.Name()] {
				return fmt.Errorf("refusing to replace unexpected output %s", e.Name())
			}
		}
		// A CLI-only or partial build must not swap out a more complete release.
		built, err := os.ReadDir(filepath.Join(parent, rel))
		if err != nil {
			return err
		}
		produced := map[string]bool{}
		for _, e := range built {
			produced[e.Name()] = true
		}
		for _, e := range entries {
			if !produced[e.Name()] {
				return fmt.Errorf("refusing to replace release %s: the new build does not produce %s (a CLI-only or partial build cannot replace a complete release)", version, e.Name())
			}
		}
		for _, e := range entries {
			// Only the archives are compared, entry by entry.
			if e.Name() == "SHA256SUMS" || !strings.HasSuffix(e.Name(), ".zip") && !strings.HasSuffix(e.Name(), ".tar.gz") {
				continue
			}
			oldFiles, err := archiveFiles(r, filepath.Join(version, e.Name()))
			if err != nil {
				return err
			}
			newFiles, err := archiveFiles(r, filepath.Join(rel, e.Name()))
			if err != nil {
				return err
			}
			for name := range oldFiles {
				if !newFiles[name] {
					return fmt.Errorf("refusing to replace %s: the new archive does not contain %s", e.Name(), name)
				}
			}
		}
		// Move the old release aside, install the new one, then delete the old
		// one; if installing fails, put the old release back.
		backup, err := os.MkdirTemp(parent, ".pail-old-")
		if err != nil {
			return err
		}
		backupRel := filepath.Base(backup)
		kept := filepath.Join(backupRel, version)
		if err := renameInRoot(r, version, kept); err != nil {
			r.RemoveAll(backupRel) // still empty
			return err
		}
		if err := renameInRoot(r, rel, version); err != nil {
			if restoreErr := renameInRoot(r, kept, version); restoreErr != nil {
				// Keep the backup: it holds the only copy of the previous release.
				return fmt.Errorf("%w; restoring the previous release from %s also failed: %v", err, backup, restoreErr)
			}
			r.RemoveAll(backupRel)
			return err
		}
		if err := r.RemoveAll(backupRel); err != nil {
			fmt.Fprintf(os.Stderr, "release: could not delete the previous release moved to %s: %v\n", backup, err)
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return renameInRoot(r, rel, version)
}

func archiveFiles(root *os.Root, name string) (map[string]bool, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	files := map[string]bool{}
	if strings.HasSuffix(name, ".zip") {
		info, err := f.Stat()
		if err != nil {
			return nil, err
		}
		zr, err := zip.NewReader(f, info.Size())
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", name, err)
		}
		for _, entry := range zr.File {
			if entry.Mode().IsRegular() {
				files[entry.Name] = true
			}
		}
		return files, nil
	}
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return files, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", name, err)
		}
		if h.FileInfo().Mode().IsRegular() {
			files[h.Name] = true
		}
	}
}

// versionSyso writes the Windows resources of the desktop app with version in
// their version block, so that the release's .exe reports it, and returns a
// function that puts the committed files back.
func versionSyso(root, stage, version string) (func(), error) {
	files, err := filepath.Glob(filepath.Join(root, "cmd", "pail-desktop", "rsrc_windows_*.syso"))
	if err != nil {
		return nil, err
	}
	saved := map[string][]byte{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		saved[f] = b
	}
	restore := func() {
		for f, b := range saved {
			_ = os.WriteFile(f, b, 0o644)
		}
	}
	core, _, _ := strings.Cut(version, "-") // 1.2.3-rc.1: the resource takes 1.2.3
	core, _, _ = strings.Cut(core, "+")
	icons := filepath.Join(stage, "icons")
	if err := goRun(root, runtime.GOOS, runtime.GOARCH, "run", "./tools/genicons", "-version", core, "-out", icons, "-syso", filepath.Join(root, "cmd", "pail-desktop")); err != nil {
		restore()
		return nil, fmt.Errorf("windows version resource: %w", err)
	}
	return restore, nil
}
