package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/i18n"
)

// Languages: the messages live in locales/*.json and the typed functions in
// locales/catalog_gen.go (regenerate with `mygo generate` in this directory). They
// say their message in the language the app shows (mygo.App.Locale), so a
// view that calls them every frame follows a language change at once.
//
// The language choice is "" (follow the system, the default) or a tag of
// appLanguages. mygo saves its own copy of the choice; this app keeps one
// more in a small file so that Settings can tell "follow the system" from a
// choice that happens to match it, on every platform.

// appLanguages are the languages of the catalogs, source language first.
var appLanguages = []string{"en", "zh-Hans"}

const languageFile = "language"

// languageName is a language written in itself; "" is the follow-system choice.
func languageName(tag string) string {
	if tag == "" {
		return locales.LanguageFollowSystem()
	}
	return i18n.Autonym(tag)
}

// languageChoices are the options of the Language setting, "" first.
func languageChoices() []choice {
	out := []choice{{"", languageName("")}}
	for _, t := range appLanguages {
		out = append(out, choice{t, languageName(t)})
	}
	return out
}

func languagePath() string {
	dir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil || dir == "" {
		return ""
	}
	return filepath.Join(dir, languageFile)
}

// loadLanguageChoice reads the saved choice; MYGO_LOCALE (a dev override that
// mygo never saves) wins and shows as the choice for that run.
func loadLanguageChoice() string {
	if tag := strings.TrimSpace(os.Getenv("MYGO_LOCALE")); tag != "" {
		return i18n.Normalize(tag)
	}
	p := languagePath()
	if p == "" {
		return ""
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return validLanguage(strings.TrimSpace(string(data)))
}

// saveLanguageChoice keeps the choice; "" removes the file.
func saveLanguageChoice(tag string) error {
	p := languagePath()
	if p == "" || strings.TrimSpace(os.Getenv("MYGO_LOCALE")) != "" {
		return nil
	}
	if tag == "" {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(tag+"\n"), 0o644)
}

// validLanguage returns tag when it names one of the app's languages.
func validLanguage(tag string) string {
	for _, t := range appLanguages {
		if t == tag {
			return tag
		}
	}
	return ""
}

// setLanguage applies a choice at once (every label is said again on the next
// frame), and keeps it.
func (a *app) setLanguage(tag string) {
	if tag == a.lang {
		return
	}
	a.lang = tag
	if a.sf.langSig != nil {
		a.sf.langSig.Set(tag)
	}
	a.localeSet(tag)
	a.saveLanguage(tag)
}

// langWriter writes the language choices off the UI thread, one at a time, in
// the order they were made. Its goroutine goes on to the next choice by
// itself, without a turn of the UI thread between writes, so that a quit
// (flushWrites) can wait for the last one after the UI has stopped.
type langWriter struct {
	mu      sync.Mutex
	pending string        // the choice still to write
	dirty   bool          // pending was made after the write running now began
	idle    chan struct{} // closed when the writer has nothing left; nil while none runs
	err     error         // how the last write failed (nil: it did not), for the shutdown's report
}

// saveLanguage writes the choice off the UI thread, one write at a time: a
// choice made while one is being written waits and is written after it, so the
// last click is the one kept. A failure is told in a toast; the language stays
// as chosen for this run.
func (a *app) saveLanguage(tag string) {
	w := &a.langW
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.idle != nil {
		w.pending, w.dirty = tag, true
		return
	}
	w.idle = make(chan struct{})
	a.busyOps.Add(1)
	save := a.langSave
	go func() {
		for {
			err := save(tag)
			w.mu.Lock()
			w.err = err // a later choice written makes good an earlier failure
			next, more := w.pending, w.dirty
			w.dirty = false
			if !more {
				close(w.idle)
				w.idle = nil
			}
			w.mu.Unlock()
			if err != nil {
				a.post(func() { a.toast(locales.LanguageSaveFailed(humanError(err))) })
			}
			if !more {
				a.post(func() { a.busyOps.Add(-1) })
				return
			}
			tag = next
		}
	}()
}

// flushWrites waits, at most d, for the language and settings writes the user
// made to reach the disk: a quit must not drop a choice it accepted. It runs
// as the app shuts down, when the UI thread turns no more, so it waits on the
// writers themselves rather than on their follow-ups: each goes on to its next
// write by itself. Both writers share the d it may wait. It reports every
// write that failed and was not made good since, the language's and the
// settings', and each writer that did not finish in time: one writer's
// timeout never hides how the other's writes ended.
func (a *app) flushWrites(d time.Duration) error {
	deadline := time.NewTimer(d)
	defer deadline.Stop()
	expired := false
	// finished waits for done, nil when nothing is being written, until the
	// deadline; past it, it only looks.
	finished := func(done <-chan struct{}) bool {
		if done == nil {
			return true
		}
		if expired {
			select {
			case <-done:
				return true
			default:
				return false
			}
		}
		select {
		case <-done:
			return true
		case <-deadline.C:
			expired = true
			return false
		}
	}
	a.langW.mu.Lock()
	idle := a.langW.idle
	a.langW.mu.Unlock()
	var errs []error
	if !finished(idle) {
		errs = append(errs, errLanguageUnfinished)
	}
	if !finished(a.settingsTail) {
		errs = append(errs, errSettingsUnfinished)
	}
	a.langW.mu.Lock()
	langErr := a.langW.err
	a.langW.mu.Unlock()
	if langErr != nil {
		errs = append(errs, fmt.Errorf("saving the language: %w", langErr))
	}
	return errors.Join(append(errs, a.writer().failure())...)
}

var (
	errLanguageUnfinished = errors.New("the language was still being written")
	errSettingsUnfinished = errors.New("the settings were still being written")
)

// languageItems is the native menu's Language submenu: radio items, each
// language named in itself, "Follow system" first.
func (a *app) languageItems(redraw func()) []*mygo.MenuItem {
	var out []*mygo.MenuItem
	for _, ch := range languageChoices() {
		tag := ch.Value
		out = append(out, &mygo.MenuItem{
			Label: ch.Label, Type: mygo.MenuItemRadio, Checked: tag == a.lang,
			Click: func(*mygo.MenuItem, *mygo.Window) {
				a.runInUI(func() { a.setLanguage(tag) })
				redraw()
			},
		})
	}
	return out
}
