package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
)

// On macOS the app is dragged to Applications, and nothing puts its command
// line tool on the PATH. Settings offers to: it links /usr/local/bin/pail to
// the pail inside the application, which is where a shell looks and what the
// install guide told users to do by hand. The Windows installer and the Linux
// packages and install.sh add the command themselves.

// cmdLinkPath is where the pail command is linked on macOS.
const cmdLinkPath = "/usr/local/bin/pail"

// errTranslocated says the app runs from the read-only copy macOS makes of an
// app that is still where it was downloaded: a link to it would not last.
var errTranslocated = errors.New("translocated")

// cmdLinkOffered reports whether Settings offers to install the command.
func cmdLinkOffered() bool { return runtime.GOOS == "darwin" }

// cmdLinkTarget returns the pail next to the running desktop program.
func cmdLinkTarget() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	if strings.Contains(exe, "/AppTranslocation/") {
		return "", errTranslocated
	}
	target := filepath.Join(filepath.Dir(exe), "pail")
	if _, err := os.Stat(target); err != nil {
		return "", err
	}
	return target, nil
}

// cmdLinked reports whether link is a symbolic link to target.
func cmdLinked(link, target string) bool {
	got, err := os.Readlink(link)
	return err == nil && got == target
}

// linkCommand makes link a symbolic link to target, in place of a link that
// is there. A file that is not a link is somebody's program: it is left.
func linkCommand(link, target string) error {
	if cmdLinked(link, target) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		return err
	}
	if st, err := os.Lstat(link); err == nil {
		if st.Mode()&os.ModeSymlink == 0 {
			return errors.New(link + " is not a link")
		}
		if err := os.Remove(link); err != nil {
			return err
		}
	}
	return os.Symlink(target, link)
}

// linkCommandAsAdmin makes the link with the rights of an administrator,
// which macOS asks the user for: /usr/local/bin is often root's.
func linkCommandAsAdmin(link, target string) error {
	out, err := exec.Command("/usr/bin/osascript",
		"-e", "on run argv",
		"-e", `do shell script "/bin/mkdir -p " & quoted form of (item 1 of argv) & " && /bin/ln -sfn " & quoted form of (item 2 of argv) & " " & quoted form of (item 3 of argv) with administrator privileges`,
		"-e", "end run",
		"--", filepath.Dir(link), target, link).CombinedOutput()
	if err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return errors.New(msg)
		}
		return err
	}
	return nil
}

// installCommand links the pail command, and says how it went.
func (a *app) installCommand() {
	a.bg(func() func() {
		target, err := cmdLinkTarget()
		if err == nil {
			if err = linkCommand(cmdLinkPath, target); err != nil && errors.Is(err, os.ErrPermission) {
				err = linkCommandAsAdmin(cmdLinkPath, target)
			}
		}
		linked := err == nil && cmdLinked(cmdLinkPath, target)
		return func() {
			a.sf.update(func(s *settingsState) { s.cmdLinked = linked })
			a.cmdLinks.Set(a.cmdLinks.Peek() + 1) // a look begun before this is dropped
			switch {
			case errors.Is(err, errTranslocated):
				a.toast(locales.SettingsCommandMoveFirst())
			case err != nil:
				a.toast(locales.SettingsCommandFail(err.Error()))
			default:
				a.toast(locales.SettingsCommandDone(cmdLinkPath))
			}
		}
	})
}

// watchCommandLink looks, off the UI thread, whether the pail command is
// linked to this app, as the Settings row that says so is built and again
// after each install, and has the row follow the answer. The look goes with
// the row; one that ends past its deadline, or that an install overtook
// (cmdLinks), is not taken.
func (a *app) watchCommandLink() {
	r := viewAsync(a, 5*time.Second, a.cmdLinks.Get, func(ctx context.Context, _ int) (bool, error) {
		target, err := cmdLinkTarget()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return false, ctxErr
		}
		linked := err == nil && cmdLinked(cmdLinkPath, target)
		return linked, ctx.Err()
	})
	onAnswer(r, func(linked bool, err error) {
		if err == nil {
			a.sf.update(func(s *settingsState) { s.cmdLinked = linked })
		}
	})
}
