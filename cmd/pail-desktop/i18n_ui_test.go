package main

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestLanguageSwitchChangesTextsWithoutRestart(t *testing.T) {
	h := newHarness(t, "light")
	h.mustHave("Upload", "New folder", "Settings")
	h.a.setLanguage("zh-Hans")
	h.settle()
	h.mustHave("上传", "新建文件夹", "设置", "存储桶")
	h.mustNotHave("Upload", "New folder", "BUCKETS")
	if h.a.lang != "zh-Hans" {
		t.Fatalf("lang = %q", h.a.lang)
	}
	// Back to following the system, which in a test is English.
	h.a.setLanguage("")
	h.settle()
	h.mustHave("Upload", "New folder")
	h.mustNotHave("上传")
}

func TestLanguageFromTheMoreMenu(t *testing.T) {
	h := newHarness(t, "light")
	h.mustClick("More")
	h.tt.Frame()
	if err := h.chooseMenu("Language", "简体中文"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if h.a.lang != "zh-Hans" {
		t.Fatalf("lang = %q after choosing 简体中文", h.a.lang)
	}
	h.mustHave("上传")
	// The menu says its own words in the new language; the follow-system item
	// and each language in itself.
	h.mustClick("更多")
	h.tt.Frame()
	if err := h.chooseMenu("语言", "跟随系统"); err != nil {
		t.Fatal(err)
	}
	h.settle()
	if h.a.lang != "" {
		t.Fatalf("lang = %q after Follow system", h.a.lang)
	}
	h.mustHave("Upload")
}

func TestLanguageChoiceIsSavedAndRestored(t *testing.T) {
	h := newHarness(t, "light")
	var saved []string
	h.a.langSave = func(tag string) error { saved = append(saved, tag); return nil }
	h.a.setLanguage("zh-Hans")
	h.a.setLanguage("zh-Hans") // no change, nothing saved
	h.a.setLanguage("")
	h.settle() // the writes happen off the UI thread, one at a time, in the order of the clicks
	if len(saved) != 2 || saved[0] != "zh-Hans" || saved[1] != "" {
		t.Fatalf("saved %q, want [zh-Hans \"\"]", saved)
	}
	if validLanguage("fr") != "" || validLanguage("zh-Hans") != "zh-Hans" || validLanguage("") != "" {
		t.Fatal("validLanguage accepts what the app does not ship")
	}
}

func TestHelpIconsShowTheirTipOnHoverAndOnKeyboardFocus(t *testing.T) {
	for _, loc := range []string{"en", "zh-Hans"} {
		t.Run(loc, func(t *testing.T) {
			h := newHarness(t, "light")
			h.setLocale(loc)
			h.openAdvancedAccountForm()
			icons := h.helpIcons()
			if len(icons) < 6 {
				t.Fatalf("the account dialog has %d help icons: %q", len(icons), icons)
			}
			for _, s := range icons {
				if len(s) > 400 {
					t.Errorf("a help text is too long for a tooltip (%d bytes): %.60q", len(s), s)
				}
			}
			// Hover.
			h.hover(icons[1])
			if !h.tipShown(icons[1]) {
				t.Errorf("hovering the icon did not show %q", icons[1])
			}
			h.tt.MoveTo(ui.Point{X: 2, Y: 2})
			h.tt.Advance(200 * time.Millisecond)
			h.tt.Frame()
			// Keyboard focus: Tab until an icon has the focus, its tip shows.
			shown := false
			for i := 0; i < 80 && !shown; i++ {
				h.tt.Key(0, ui.KeyTab)
				h.tt.Frame()
				for _, s := range icons {
					if h.tt.Focused(s) && h.tipShown(s) {
						shown = true
					}
				}
			}
			if !shown {
				t.Error("Tab never reached a help icon with its tooltip showing")
			}
		})
	}
}

// A language change says the texts again where they show: MyGo reruns the
// bindings, memos and effects that said a message. A view's body that read the
// language itself (a message changed or kept before it showed, or inLanguage)
// makes the whole view anew instead, 548 nodes on the main view. The budget is
// what the switch makes now: 31 nodes, 29 of them the inspector's, whose body
// is keyed on the language (inspector.go).
func TestLanguageSwitchRebuildsOnlyWhatSaysTheLanguage(t *testing.T) {
	const budget = 31
	h := newHarness(t, "light")
	h.tt.Frame()
	before := h.tt.Stats()
	h.a.setLanguage("zh-Hans")
	h.settle()
	after := h.tt.Stats()
	made := after.Made - before.Made
	t.Logf("switching the language made %d nodes (budget %d)", made, budget)
	if made > budget {
		t.Fatalf("switching the language made %d nodes, want <= %d", made, budget)
	}
	h.mustHave("上传")
}
