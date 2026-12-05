package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestReleaseInputs(t *testing.T) {
	for _, version := range []string{"", "../0.2.0", "v0.2.0", "01.2.0", "0.2.0-01", "0.2.0;echo bad"} {
		if err := release(version, allTargets, t.TempDir(), false, false); err == nil {
			t.Fatalf("accepted invalid version %q", version)
		}
	}
	for _, version := range []string{"0.2.0", "1.2.3-rc.1", "1.2.3+build.7"} {
		if !versionRE.MatchString(version) {
			t.Fatalf("rejected version %q", version)
		}
	}
	for _, list := range []string{"", "linux/386", "windows/amd64,", "linux/amd64,linux/amd64", "../windows/amd64"} {
		if _, err := targets(list); err == nil {
			t.Fatalf("accepted targets %q", list)
		}
	}
	if ts, err := targets(" windows/amd64, linux/arm64 "); err != nil || strings.Join(ts, ",") != "windows/amd64,linux/arm64" {
		t.Fatalf("trim targets: %v %v", ts, err)
	}
}

func writeFixture(t *testing.T, name, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPublishProtectsUnrelatedFiles(t *testing.T) {
	for _, name := range []string{"notes.txt", "Pail-v0.1.0-windows-amd64.zip"} {
		parent := t.TempDir()
		file := filepath.Join(parent, "0.2.0", name)
		writeFixture(t, file, "keep")
		source := filepath.Join(parent, "stage", "archives")
		writeFixture(t, filepath.Join(source, "SHA256SUMS"), "new")
		if err := publish(parent, "0.2.0", source); err == nil {
			t.Fatalf("replaced unrelated file %s", name)
		}
		if b, err := os.ReadFile(file); err != nil || string(b) != "keep" {
			t.Fatalf("original file changed: %q %v", b, err)
		}
	}
}

func TestPublishRejectsLinksAndOutsideSource(t *testing.T) {
	parent, outside := t.TempDir(), t.TempDir()
	writeFixture(t, filepath.Join(parent, "0.2.0", "SHA256SUMS"), "old")
	if err := publish(parent, "0.2.0", outside); err == nil {
		t.Fatal("accepted source outside output parent")
	}
	if b, err := os.ReadFile(filepath.Join(parent, "0.2.0", "SHA256SUMS")); err != nil || string(b) != "old" {
		t.Fatal("invalid source destroyed original output")
	}
	writeFixture(t, filepath.Join(outside, "keep"), "keep")
	if err := os.Symlink(outside, filepath.Join(parent, "0.3.0")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	source := filepath.Join(parent, "stage", "archives")
	writeFixture(t, filepath.Join(source, "SHA256SUMS"), "new")
	if err := publish(parent, "0.3.0", source); err == nil {
		t.Fatal("replaced linked output")
	}
	if _, err := os.Stat(filepath.Join(outside, "keep")); err != nil {
		t.Fatal("linked directory was modified")
	}
}

func TestPublishReplacesOnlyCompletedRelease(t *testing.T) {
	parent := t.TempDir()
	writeFixture(t, filepath.Join(parent, "0.2.0", "SHA256SUMS"), "old")
	source := filepath.Join(parent, "stage", "archives")
	writeFixture(t, filepath.Join(source, "SHA256SUMS"), "new")
	if err := publish(parent, "0.2.0", filepath.Join(parent, "missing")); err == nil {
		t.Fatal("accepted missing staging output")
	}
	if b, _ := os.ReadFile(filepath.Join(parent, "0.2.0", "SHA256SUMS")); string(b) != "old" {
		t.Fatal("missing staging output destroyed previous release")
	}
	if err := publish(parent, "0.2.0", source); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(parent, "0.2.0", "SHA256SUMS")); string(b) != "new" {
		t.Fatal("new release was not installed")
	}
}

// A -cli-only or subset run must not swap out a complete release of the same
// version: the directory would silently lose the archives the new run lacks.
func TestPublishRefusesToDropFilesOfExistingRelease(t *testing.T) {
	parent := t.TempDir()
	old := filepath.Join(parent, "0.2.0")
	writeFixture(t, filepath.Join(old, "SHA256SUMS"), "old sums")
	writeFixture(t, filepath.Join(old, "Pail-v0.2.0-windows-amd64.zip"), "old windows")
	writeFixture(t, filepath.Join(old, "Pail-v0.2.0-linux-amd64.tar.gz"), "old linux")
	source := filepath.Join(parent, "stage", "archives")
	writeFixture(t, filepath.Join(source, "SHA256SUMS"), "new sums")
	writeFixture(t, filepath.Join(source, "Pail-v0.2.0-windows-amd64.zip"), "new windows")
	err := publish(parent, "0.2.0", source)
	if err == nil || !strings.Contains(err.Error(), "Pail-v0.2.0-linux-amd64.tar.gz") {
		t.Fatalf("replaced a complete release with a subset: %v", err)
	}
	for name, want := range map[string]string{"SHA256SUMS": "old sums", "Pail-v0.2.0-windows-amd64.zip": "old windows", "Pail-v0.2.0-linux-amd64.tar.gz": "old linux"} {
		if b, err := os.ReadFile(filepath.Join(old, name)); err != nil || string(b) != want {
			t.Fatalf("%s changed: %q %v", name, b, err)
		}
	}
}

// If the new release cannot be moved into place, the previous one must still
// be there, and no backup may be left behind.
func TestPublishKeepsPreviousReleaseWhenInstallFails(t *testing.T) {
	parent := t.TempDir()
	writeFixture(t, filepath.Join(parent, "0.2.0", "SHA256SUMS"), "old")
	source := filepath.Join(parent, "stage", "archives")
	writeFixture(t, filepath.Join(source, "SHA256SUMS"), "new")
	real := renameInRoot
	t.Cleanup(func() { renameInRoot = real })
	renameInRoot = func(r *os.Root, oldname, newname string) error {
		if oldname == "stage/archives" || oldname == filepath.Join("stage", "archives") {
			return errors.New("injected failure")
		}
		return real(r, oldname, newname)
	}
	if err := publish(parent, "0.2.0", source); err == nil {
		t.Fatal("publish ignored the failed install")
	}
	if b, err := os.ReadFile(filepath.Join(parent, "0.2.0", "SHA256SUMS")); err != nil || string(b) != "old" {
		t.Fatalf("previous release lost: %q %v", b, err)
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "0.2.0" && e.Name() != "stage" {
			t.Errorf("leftover %s", e.Name())
		}
	}
}

func TestPublishLeavesNoBackupOnSuccess(t *testing.T) {
	parent := t.TempDir()
	writeFixture(t, filepath.Join(parent, "0.2.0", "SHA256SUMS"), "old")
	source := filepath.Join(parent, "stage", "archives")
	writeFixture(t, filepath.Join(source, "SHA256SUMS"), "new")
	if err := publish(parent, "0.2.0", source); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "0.2.0" && e.Name() != "stage" {
			t.Errorf("leftover %s", e.Name())
		}
	}
}
func TestLaunchAssets(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, filepath.Join(root, "assets", "brand", "generated", "pail.icns"), "icns")
	writeFixture(t, filepath.Join(root, "assets", "brand", "generated", "pail-256.png"), "png")
	for _, osName := range []string{"linux", "darwin"} {
		t.Run(osName, func(t *testing.T) {
			dir := t.TempDir()
			const version = "0.2.0-rc.1+test"
			exe := executable("pail-desktop", osName)
			writeFixture(t, filepath.Join(dir, executable("pail", osName)), "cli")
			writeFixture(t, filepath.Join(dir, exe), "executable")
			if err := launchAssets(root, dir, version, osName, "arm64"); err != nil {
				t.Fatal(err)
			}
			if osName == "linux" {
				b, err := os.ReadFile(filepath.Join(dir, "pail.desktop"))
				if err != nil || !strings.Contains(string(b), "\nExec="+exe+" %u\n") || !strings.Contains(string(b), "\nMimeType=x-scheme-handler/pail;\n") {
					t.Fatalf("broken desktop entry: %q %v", b, err)
				}
				if b, err := os.ReadFile(filepath.Join(dir, "install.sh")); err != nil || string(b) != installScript {
					t.Fatalf("no install script: %v", err)
				}
			} else {
				if b, err := os.ReadFile(filepath.Join(dir, "Pail.app", "Contents", "MacOS", "pail")); err != nil || string(b) != "cli" {
					t.Fatalf("the command line program is not in the bundle: %q %v", b, err)
				}
				b, err := os.ReadFile(filepath.Join(dir, "Pail.app", "Contents", "Info.plist"))
				if err != nil || !strings.Contains(string(b), "<key>CFBundleExecutable</key><string>"+exe+"</string>") ||
					!strings.Contains(string(b), "<key>CFBundleVersion</key><string>0.2.0</string>") ||
					!strings.Contains(string(b), "<key>CFBundleURLSchemes</key><array><string>pail</string></array>") {
					t.Fatalf("broken app bundle plist: %q %v", b, err)
				}
				if b, err := os.ReadFile(filepath.Join(dir, "Pail.app", "Contents", "MacOS", exe)); err != nil || string(b) != "executable" {
					t.Fatalf("lost bundle executable: %q %v", b, err)
				}
			}
		})
	}
}

// install.sh copies what .mygo-files lists into ~/.local/share/pail, links
// the programs into ~/.local/bin and registers the menu entry; run again from
// there, it only registers.
func TestInstallScript(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("install.sh is for Linux")
	}
	home := t.TempDir()
	src := filepath.Join(t.TempDir(), "Pail")
	for name, body := range map[string]string{"pail": "cli", "pail-desktop": "app", "pail.png": "png", "LICENSE": "license", "install.sh": installScript, "pail.desktop": "entry"} {
		writeFixture(t, filepath.Join(src, name), body)
	}
	for _, name := range []string{"pail", "pail-desktop", "install.sh"} {
		if err := os.Chmod(filepath.Join(src, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeFileList(src); err != nil {
		t.Fatal(err)
	}
	run := func(script string) {
		t.Helper()
		cmd := exec.Command("/bin/sh", script)
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", script, err, out)
		}
	}
	run(filepath.Join(src, "install.sh"))
	dest := filepath.Join(home, ".local", "share", "pail")
	for name, body := range map[string]string{"pail": "cli", "pail-desktop": "app", "pail.png": "png", "install.sh": installScript} {
		if b, err := os.ReadFile(filepath.Join(dest, name)); err != nil || string(b) != body {
			t.Errorf("%s: %.20q, %v", name, b, err)
		}
	}
	if info, err := os.Stat(filepath.Join(dest, "pail")); err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("pail not executable: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, ".mygo-files")); err != nil {
		t.Error("no file list:", err)
	}
	for _, name := range []string{"pail", "pail-desktop"} {
		if link, err := os.Readlink(filepath.Join(home, ".local", "bin", name)); err != nil || link != filepath.Join(dest, name) {
			t.Errorf("%s links to %q, %v", name, link, err)
		}
	}
	entry, err := os.ReadFile(filepath.Join(home, ".local", "share", "applications", "pail.desktop"))
	if err != nil || !strings.Contains(string(entry), "\nExec=\""+filepath.Join(dest, "pail-desktop")+"\" %u\n") || !strings.Contains(string(entry), "\nIcon="+filepath.Join(dest, "pail.png")+"\n") ||
		!strings.Contains(string(entry), "\nMimeType=x-scheme-handler/pail;\n") {
		t.Errorf("menu entry: %s %v", entry, err)
	}
	run(filepath.Join(dest, "install.sh"))
}

// The targets are built at the same time; what the release lists is in the
// order of -targets, and each archive holds its own target's program.
func TestTargetsBuiltTogetherAreListedInOrder(t *testing.T) {
	if testing.Short() {
		t.Skip("builds programs")
	}
	list := "windows/arm64,linux/amd64,darwin/arm64,linux/arm64"
	out := t.TempDir()
	if err := release("9.8.7", list, out, true, false); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(out, "9.8.7", "SHA256SUMS"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		_, name, _ := strings.Cut(line, "  ")
		names = append(names, name)
	}
	want := []string{"Pail-v9.8.7-windows-arm64.zip", "Pail-v9.8.7-linux-amd64.tar.gz", "Pail-v9.8.7-darwin-arm64.zip", "Pail-v9.8.7-linux-arm64.tar.gz"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Errorf("SHA256SUMS lists %q, want %q", names, want)
	}
	for _, name := range want {
		if _, err := os.Stat(filepath.Join(out, "9.8.7", name)); err != nil {
			t.Error(err)
		}
	}
}
