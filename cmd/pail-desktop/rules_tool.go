package main

import (
	"encoding/json"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	"github.com/DejavuMoe/Pail/internal/rules"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Upload rules tool: an ordered list of rules on the left, the editor of the
// chosen rule on the right, and a strip that evaluates the draft list against
// a bucket and key. Edits stay in a draft until Save.
//
// The draft is one store: its items are the rules as forms, and each row of
// the list is a ForStore row that follows its item alone. The editor of the
// chosen rule is made once per choice; its boxes keep their text in signals of
// their own and tell the draft as they change.

type ruleKV struct{ k, v string }

// ruleForm holds the text of a rule's fields. It is turned into a rule
// (rule) whenever the draft is looked at.
type ruleForm struct {
	name, bucket, key string
	headers, meta     []ruleKV
	class             string // "", a name of s3Classes, or customClass
	otherClass        string // the class typed for customClass
	enc, kms, keyRef  string // enc: "", AES256, aws:kms, SSE-C
	comp, level       string // comp: "", gzip, zip, zipaes
	pwRef             string
}

// ruleItem is a rule of the draft; id is its identity as the rules around it
// are added, moved and deleted.
type ruleItem struct {
	id       int
	form     ruleForm
	disabled bool
}

type rulesTool struct {
	saved  []rules.UploadRule // what the service holds, as the form turns it
	items  []ruleItem         // the draft
	nextID int
	sel    int // id of the chosen item, 0 for none
	saving bool
	err    string
}

// rulesState is the tool's store and the strip's boxes.
type rulesState struct {
	st                  *ui.Store[rulesTool]
	testBucket, testKey *ui.Signal[string]
}

var headerNames = []string{"Cache-Control", "Content-Disposition", "Content-Encoding", "Content-Language", "Content-Type", "Expires"}

var headerChoices = func() []choice {
	var out []choice
	for _, h := range headerNames {
		out = append(out, choice{h, h})
	}
	return out
}()

func storageClassChoices() []choice {
	out := append([]choice{{"", locales.RulesDefault()}}, classChoices(s3Classes...)...)
	return append(out, choice{customClass, locales.RewriteOther()})
}

// storageClass is the class the rule sets: a listed one, or the typed one in
// capitals (S3-compatible services name their own classes).
func (f *ruleForm) storageClass() string {
	if f.class == customClass {
		return strings.ToUpper(strings.TrimSpace(f.otherClass))
	}
	return f.class
}

func encChoices() []choice {
	return []choice{{"", locales.CommonNone()}, {"AES256", "AES256"}, {"aws:kms", "aws:kms"}, {"SSE-C", "SSE-C"}}
}

func compChoices() []choice {
	return []choice{{"", locales.CommonNone()}, {"gzip", "GZIP"}, {"zip", "ZIP"}, {"zipaes", "AES-256 ZIP"}}
}

func levelChoices() []choice {
	out := []choice{{"-1", locales.RulesDefault()}, {"-2", locales.RulesLevelHuffman()}, {"0", locales.RulesLevelStore()}}
	for i := 1; i <= 9; i++ {
		out = append(out, choice{strconv.Itoa(i), strconv.Itoa(i)})
	}
	return out
}

// ---- model ------------------------------------------------------------------------------------

func cloneRuleList(in []rules.UploadRule) []rules.UploadRule {
	b, _ := json.Marshal(in)
	var out []rules.UploadRule
	_ = json.Unmarshal(b, &out)
	return out
}

func rulesJSON(in []rules.UploadRule) string {
	b, _ := json.Marshal(in)
	if string(b) == "null" {
		return "[]"
	}
	return string(b)
}

// normRules is list as the editor turns it: what the draft of an untouched list
// is, so that opening the tool is no edit.
func normRules(list []rules.UploadRule) []rules.UploadRule {
	var out []rules.UploadRule
	for _, r := range cloneRuleList(list) {
		out = append(out, formFromRule(r).rule(r.Disabled))
	}
	return out
}

func formFromRule(r rules.UploadRule) ruleForm {
	f := ruleForm{name: r.Name, bucket: r.BucketPattern, key: r.KeyPattern, class: r.StorageClass, level: "-1"}
	if r.StorageClass != "" && !slices.Contains(s3Classes, r.StorageClass) {
		f.class, f.otherClass = customClass, r.StorageClass
	}
	keys := make([]string, 0, len(r.Headers))
	for k := range r.Headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		f.headers = append(f.headers, ruleKV{k, r.Headers[k]})
	}
	keys = keys[:0]
	for k := range r.Metadata {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		f.meta = append(f.meta, ruleKV{k, r.Metadata[k]})
	}
	if s := r.SSE; s != nil {
		f.enc, f.kms, f.keyRef = s.Type, s.KMSKeyID, s.CustomerKeyRef
	}
	if z := r.Compression; z != nil {
		f.comp, f.level, f.pwRef = z.Method, strconv.Itoa(z.Level), z.PasswordRef
		if z.Method == "zip" && z.PasswordRef != "" {
			f.comp = "zipaes"
		}
	}
	return f
}

func (f ruleForm) rule(disabled bool) rules.UploadRule {
	r := rules.UploadRule{Name: f.name, BucketPattern: f.bucket, KeyPattern: f.key, Disabled: disabled, StorageClass: f.storageClass()}
	for _, h := range f.headers {
		if h.k = strings.TrimSpace(h.k); h.k != "" {
			if r.Headers == nil {
				r.Headers = map[string]string{}
			}
			r.Headers[http.CanonicalHeaderKey(h.k)] = h.v
		}
	}
	for _, m := range f.meta {
		if m.k = strings.TrimSpace(m.k); m.k != "" {
			if r.Metadata == nil {
				r.Metadata = map[string]string{}
			}
			r.Metadata[m.k] = m.v
		}
	}
	switch f.enc {
	case "AES256":
		r.SSE = &rules.Encryption{Type: "AES256"}
	case "aws:kms":
		r.SSE = &rules.Encryption{Type: "aws:kms", KMSKeyID: strings.TrimSpace(f.kms)}
	case "SSE-C":
		r.SSE = &rules.Encryption{Type: "SSE-C", CustomerKeyRef: f.keyRef}
	}
	if f.comp != "" {
		lv, err := strconv.Atoi(f.level)
		if err != nil {
			lv = -1
		}
		z := &rules.Compression{Method: f.comp, Level: lv}
		switch f.comp {
		case "zipaes":
			z.Method, z.PasswordRef = "zip", f.pwRef
		case "gzip":
		}
		r.Compression = z
	}
	return r
}

// ruleSummary is the one-line digest in the list: "Headers · GZIP 6 · STANDARD_IA".
func ruleSummary(r rules.UploadRule) string {
	var p []string
	if len(r.Headers) > 0 || len(r.Metadata) > 0 {
		p = append(p, locales.RulesSummaryHeaders())
	}
	if z := r.Compression; z != nil {
		name := strings.ToUpper(z.Method)
		if z.Method == "zip" && z.PasswordRef != "" {
			name = "ZIP AES-256"
		}
		if z.Level >= 0 {
			name += " " + strconv.Itoa(z.Level)
		}
		p = append(p, name)
	}
	if r.StorageClass != "" {
		p = append(p, r.StorageClass)
	}
	if r.SSE != nil {
		p = append(p, "SSE "+r.SSE.Type)
	}
	if len(p) == 0 {
		return locales.RulesSummaryNone()
	}
	return strings.Join(p, " · ")
}

func maskText(r rules.UploadRule) string {
	b, k := r.BucketPattern, r.KeyPattern
	if b == "" {
		b = "*"
	}
	if k == "" {
		k = "*"
	}
	return b + " / " + k
}

// optionsSummary words the effective options of an evaluation.
func optionsSummary(o rules.UploadOptions) string {
	var p []string
	hk := make([]string, 0, len(o.Headers))
	for k := range o.Headers {
		hk = append(hk, k)
	}
	sort.Strings(hk)
	for _, k := range hk {
		p = append(p, k+": "+o.Headers[k])
	}
	mk := make([]string, 0, len(o.Metadata))
	for k := range o.Metadata {
		mk = append(mk, k)
	}
	sort.Strings(mk)
	for _, k := range mk {
		p = append(p, locales.RulesResultMeta(k, o.Metadata[k]))
	}
	if o.StorageClass != "" {
		p = append(p, o.StorageClass)
	}
	if s := o.SSE; s != nil {
		switch s.Type {
		case "aws:kms":
			p = append(p, "SSE aws:kms "+s.KMSKeyID)
		case "SSE-C":
			p = append(p, "SSE-C "+s.CustomerKeyRef)
		default:
			p = append(p, "SSE "+s.Type)
		}
	}
	if z := o.Compression; z != nil {
		name := strings.ToUpper(z.Method)
		if z.Method == "zip" && z.PasswordRef != "" {
			name = "ZIP AES-256"
		}
		if z.Level >= 0 {
			name = locales.RulesResultLevel(name, strconv.Itoa(z.Level))
		}
		p = append(p, name)
	}
	if len(p) == 0 {
		return locales.RulesResultNone()
	}
	s := strings.Join(p, " · ")
	if len(o.MatchedRules) > 0 {
		s += "  (" + strings.Join(o.MatchedRules, ", ") + ")"
	}
	return s
}

// draftRules is the draft as a list of rules.
func (t rulesTool) draftRules() []rules.UploadRule {
	out := make([]rules.UploadRule, len(t.items))
	for i, it := range t.items {
		out[i] = it.form.rule(it.disabled)
	}
	return out
}

// draftResult evaluates the draft list for bucket and key.
func (t rulesTool) draftResult(bucket, key string) (string, bool) {
	o, err := rules.Evaluate(t.draftRules(), bucket, key)
	if err != nil {
		return err.Error(), false
	}
	return optionsSummary(o), true
}

func (t rulesTool) dirty() bool { return rulesJSON(t.draftRules()) != rulesJSON(t.saved) }

// index is where item id is, -1 for none.
func (t rulesTool) index(id int) int {
	return slices.IndexFunc(t.items, func(it ruleItem) bool { return it.id == id })
}

// problem is the first thing wrong with the draft, "" when it is sound.
func (t rulesTool) problem() string {
	list := t.draftRules()
	if err := rules.Validate(list); err != nil {
		return err.Error()
	}
	for i, r := range list {
		if v, ok := r.Headers["Expires"]; ok {
			if _, err := http.ParseTime(v); err != nil {
				return locales.RulesProblemExpires(strconv.Itoa(i), r.Name)
			}
		}
	}
	if i := t.index(t.sel); i >= 0 && t.items[i].form.comp == "zipaes" && t.items[i].form.pwRef == "" {
		return locales.RulesProblemPassword()
	}
	return ""
}

// load makes the draft the rules in list, each a new item, and chooses the
// one at index want (the first for -1... clamped), or none for an empty list.
func (t *rulesTool) load(list []rules.UploadRule, want int) {
	t.saved = list
	t.items = make([]ruleItem, 0, len(list))
	for _, r := range list {
		t.nextID++
		t.items = append(t.items, ruleItem{id: t.nextID, form: formFromRule(r), disabled: r.Disabled})
	}
	t.sel = 0
	if len(t.items) > 0 {
		t.sel = t.items[max(0, min(want, len(t.items)-1))].id
	}
}

// ---- actions ---------------------------------------------------------------------------------

func (a *app) rulesEnter() {
	if st := a.tl.rules.st; st != nil && st.Peek().dirty() {
		return // unsaved rules wait where the user left them
	}
	var t rulesTool
	t.load(normRules(a.svc.UploadRules()), 0)
	a.tl.rules = rulesState{st: ui.NewStore(t), testBucket: sigOf(""), testKey: sigOf("")}
}

func (a *app) rulesAdd() {
	a.tl.rules.st.Update(func(t *rulesTool) {
		t.nextID++
		t.items = append(slices.Clone(t.items), ruleItem{id: t.nextID, form: formFromRule(rules.UploadRule{Name: locales.RulesNewRule()})})
		t.sel = t.nextID
	})
}

func (a *app) rulesDuplicate() {
	a.tl.rules.st.Update(func(t *rulesTool) {
		i := t.index(t.sel)
		if i < 0 {
			return
		}
		r := t.items[i].form.rule(t.items[i].disabled)
		cp := cloneRuleList([]rules.UploadRule{r})[0]
		cp.Name = locales.RulesCopyName(cp.Name)
		t.nextID++
		t.items = slices.Insert(slices.Clone(t.items), i+1, ruleItem{id: t.nextID, form: formFromRule(cp), disabled: cp.Disabled})
		t.sel = t.nextID
	})
}

func (a *app) rulesDelete() {
	a.tl.rules.st.Update(func(t *rulesTool) {
		i := t.index(t.sel)
		if i < 0 {
			return
		}
		t.items = slices.Delete(slices.Clone(t.items), i, i+1)
		t.sel = 0
		if len(t.items) > 0 {
			t.sel = t.items[min(i, len(t.items)-1)].id
		}
	})
}

func (a *app) rulesMove(d int) {
	a.tl.rules.st.Update(func(t *rulesTool) {
		i := t.index(t.sel)
		j := i + d
		if i < 0 || j < 0 || j >= len(t.items) {
			return
		}
		items := slices.Clone(t.items)
		items[i], items[j] = items[j], items[i]
		t.items = items
	})
}

func (a *app) rulesRevert() {
	a.tl.rules.st.Update(func(t *rulesTool) {
		want := max(t.index(t.sel), 0)
		t.err = ""
		t.load(t.saved, want)
	})
}

func (a *app) rulesSave() {
	st := a.tl.rules.st
	t := st.Peek()
	if t.saving {
		return
	}
	list := t.draftRules()
	st.Update(func(t *rulesTool) { t.saving, t.err = true, "" })
	a.bg(func() func() {
		err := a.svc.SaveUploadRules(list)
		return func() {
			if err != nil {
				st.Update(func(t *rulesTool) { t.saving, t.err = false, humanError(err) })
				return
			}
			saved := normRules(a.svc.UploadRules())
			st.Update(func(t *rulesTool) { t.saving, t.saved = false, saved })
			a.toast(locales.RulesSaved())
		}
	})
}

// ---- view -------------------------------------------------------------------------------------

func (a *app) rulesView() {
	st := a.tl.rules.st
	empty := st.Select(func(t *rulesTool) bool { return len(t.items) == 0 })
	ui.Column().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.Show(empty, func() {
			// No list and no editor: one empty state over the whole body.
			emptyAction("list-filter", locales.RulesNoRules(), locales.RulesNoRulesSub(), locales.RulesAddRule(), a.rulesAdd)
			a.rulesFooter(false)
		}, func() {
			ui.Row().Style(style.Grow(1), style.MinHeight(0), style.Align(style.Stretch)).Children(func() {
				a.rulesList()
				a.ruleEditor()
			})
		})
		a.rulesTestStrip()
	})
}

func (a *app) rulesList() {
	st := a.tl.rules.st
	sel := st.Select(func(t *rulesTool) int { return t.sel })
	chosen := ui.NewSelector(sel)
	pos := st.Select(func(t *rulesTool) int { return t.index(t.sel) })
	count := st.Select(func(t *rulesTool) int { return len(t.items) })
	toolPane("rules-pane", 300, func() {
		paneBar("rules-bar", func() {
			paneCreate(locales.RulesAddRule(), locales.RulesAddRule()).OnClick(a.rulesAdd)
			none := func() bool { return pos.Get() < 0 }
			paneIcon("copy", locales.RulesDuplicateRule(), locales.RulesDuplicateRule(), false).
				Disabled(none).
				OnClick(a.rulesDuplicate)
			paneIcon("trash-2", locales.RulesDeleteRule(), locales.RulesDeleteRule(), false).
				Disabled(none).
				OnClick(a.rulesDelete)
			ui.Spacer()
			helpIcon(locales.RulesOrderHelp())
			paneIcon("arrow-up", locales.RulesMoveRuleUp(), locales.RulesMoveUp(), false).
				Disabled(func() bool { return pos.Get() <= 0 }).
				OnClick(func() { a.rulesMove(-1) })
			paneIcon("arrow-down", locales.RulesMoveRuleDown(), locales.RulesMoveDown(), false).
				Disabled(func() bool { return pos.Get() < 0 || pos.Get() == count.Get()-1 }).
				OnClick(func() { a.rulesMove(1) })
		})
		toolListScroll(func() {
			ui.ForStore(st.Field(func(t *rulesTool) *[]ruleItem { return &t.items }), func(it ruleItem) int { return it.id }, func(item *ui.Store[ruleItem]) {
				id := item.Peek().id
				name := item.Select(func(it *ruleItem) string {
					if strings.TrimSpace(it.form.name) == "" {
						return locales.RulesUntitled()
					}
					return it.form.name
				})
				rule := func(it *ruleItem) rules.UploadRule { return it.form.rule(it.disabled) }
				mask := item.Select(func(it *ruleItem) string { return maskText(rule(it)) })
				summary := item.Select(func(it *ruleItem) string { return ruleSummary(rule(it)) })
				off := item.Select(func(it *ruleItem) bool { return it.disabled })
				row := toolListRow("rule:"+strconv.Itoa(id), func() bool { return chosen.Is(id) })
				row.Children(func() {
					ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
						ui.Text(name.Get).Style(style.FontSize(sizeBody), style.FontWeight(500), style.SingleLine(true),
							style.TextColor(func() style.Color {
								if off.Get() {
									return style.Palette.TextMuted
								}
								return style.Palette.Text
							}))
						mono(ui.Text(mask.Get).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted), style.SingleLine(true)))
						ui.Text(summary.Get).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted), style.SingleLine(true))
					})
					on := ui.NewSignal(!off.Peek())
					switchControl(on, "").
						Label(func() string { return locales.RulesEnableRule(name.Get()) }).
						OnChange(func() {
							item.Update(func(it *ruleItem) { it.disabled = !on.Peek() })
						})
				})
				row.OnClick(func() {
					if st.Peek().sel != id {
						st.Update(func(t *rulesTool) { t.sel = id })
					}
				})
			})
		})
	})
}

func (a *app) ruleEditor() {
	st := a.tl.rules.st
	sel := st.Select(func(t *rulesTool) int { return t.sel })
	noSel := st.Select(func(t *rulesTool) bool { return t.index(t.sel) < 0 })
	ui.Column().Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0)).Children(func() {
		ui.Show(noSel, func() {
			emptyBlock("list-filter", locales.RulesNoneSelected(), "", 0)
			a.rulesFooter(false)
		}, func() {
			paneScroll(func() {
				ui.Column().Style(style.MaxWidth(640), style.AlignSelf(style.Start), style.Padding(20, 24, 24, 24), style.Gap(16)).Children(func() {
					ui.DynamicOn(sel.Get, a.ruleFields)
				})
			})
			a.rulesFooter(true)
		})
	})
}

// rulesFooter is the strip under the editor: Manage secrets (only while a rule
// is being edited, as it belongs to its fields), the problem with the draft,
// Revert and Save. With no rule chosen there is nothing to manage, so the strip
// is left out unless the draft holds changes that still need saving (a rule
// switched off in the list, or the last rule deleted) or an error to show.
func (a *app) rulesFooter(editing bool) {
	st := a.tl.rules.st
	dirty := st.Select(func(t *rulesTool) bool { return t.dirty() })
	saving := st.Select(func(t *rulesTool) bool { return t.saving })
	msg := st.Select(func(t *rulesTool) string {
		if t.err != "" {
			return t.err
		}
		return t.problem()
	})
	shown := ui.NewMemo(func() bool { return editing || dirty.Get() || st.Get().err != "" })
	ui.Show(shown, func() {
		footerBar("rules-foot", func() {
			if editing {
				secondaryButton(locales.RulesManageSecrets(), false).OnClick(func() {
					a.openSecrets()
				})
			}
			ui.Spacer()
			ui.Show(func() bool { return msg.Get() != "" }, func() {
				ui.Row().Style(style.Shrink(1), style.MinWidth(0), style.MaxWidth(420)).Children(func() {
					ui.Row().Style(style.Gap(8), style.Align(style.Start)).Children(func() {
						ui.Icon(icons.Get("circle-alert")).Style(style.FontSize(14), style.TextColor(style.Palette.Danger), style.NoShrink(true), style.Margin(1, 0, 1, 0))
						ui.Text(msg.Get).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.Text), style.Grow(1), style.MinWidth(0))
					})
				})
			})
			ui.Show(dirty, func() {
				ghostButton(nil, locales.CommonRevert(), locales.RulesDiscardTip(), false).
					Disabled(saving).
					OnClick(a.rulesRevert)
			})
			primaryButton(locales.CommonSave(), false).
				Disabled(func() bool { return !dirty.Get() || saving.Get() }).
				OnClick(a.rulesSave)
		})
	})
}

// ruleSection is formSection with an optional "?" after the title.
func ruleSection(title, help string) {
	ui.Column().Key("fsec:"+title).Style(style.Gap(6), style.Margin(4, 0, 0, 0)).Children(func() {
		labelHelp(help, func() ui.Element { return sectionLabel(title) })
		hairline()
	})
}

// ruleKVRow is a header or metadata row of the editor.
type ruleKVRow struct {
	id   int
	k, v string
}

// ruleEdit is what the editor of one rule holds: the text of its boxes, and its
// header and metadata rows.
type ruleEdit struct {
	name, bucket, key, class, otherClass, enc, kms, keyRef, comp, level, pwRef *ui.Signal[string]
	headers, meta                                                              *ui.Store[[]ruleKVRow]
	next                                                                       int
}

func newRuleEdit(f ruleForm) *ruleEdit {
	e := &ruleEdit{
		name: sigOf(f.name), bucket: sigOf(f.bucket), key: sigOf(f.key),
		class: sigOf(f.class), otherClass: sigOf(f.otherClass),
		enc: sigOf(f.enc), kms: sigOf(f.kms), keyRef: sigOf(f.keyRef),
		comp: sigOf(f.comp), level: sigOf(f.level), pwRef: sigOf(f.pwRef),
	}
	rows := func(kvs []ruleKV) *ui.Store[[]ruleKVRow] {
		out := make([]ruleKVRow, len(kvs))
		for i, kv := range kvs {
			e.next++
			out[i] = ruleKVRow{e.next, kv.k, kv.v}
		}
		return ui.NewStore(out)
	}
	e.headers, e.meta = rows(f.headers), rows(f.meta)
	return e
}

func kvs(rows []ruleKVRow) []ruleKV {
	out := make([]ruleKV, len(rows))
	for i, r := range rows {
		out[i] = ruleKV{r.k, r.v}
	}
	return out
}

// form is the editor's text as a form.
func (e *ruleEdit) form() ruleForm {
	return ruleForm{
		name: e.name.Peek(), bucket: e.bucket.Peek(), key: e.key.Peek(),
		headers: kvs(e.headers.Peek()), meta: kvs(e.meta.Peek()),
		class: e.class.Peek(), otherClass: e.otherClass.Peek(),
		enc: e.enc.Peek(), kms: e.kms.Peek(), keyRef: e.keyRef.Peek(),
		comp: e.comp.Peek(), level: e.level.Peek(), pwRef: e.pwRef.Peek(),
	}
}

// refSelect is the choice among the secret references: the list is read as the
// choice opens, so a secret added a moment ago is there.
func refSelect(label string, value *ui.Signal[string], app *app) ui.Element {
	return selectBoxDetailFn(label, value, func() []choiceDetail {
		var out []choiceDetail
		for _, c := range app.refChoices(locales.CommonChoose(), value.Peek()) {
			out = append(out, choiceDetail{Value: c.Value, Label: c.Label})
		}
		return out
	}, "", 0)
}

// ruleFields is the editor of the rule item id.
func (a *app) ruleFields(id int) {
	st := a.tl.rules.st
	it, ok := st.Peek().itemByID(id)
	if !ok {
		return
	}
	e := newRuleEdit(it.form)
	// commit tells the draft what the boxes say.
	commit := func() {
		form := e.form()
		st.Update(func(t *rulesTool) {
			if i := t.index(id); i >= 0 {
				t.items[i].form = form
			}
		})
	}
	formField(locales.CommonName(), "", func() {
		inputBox(e.name, locales.CommonName(), "", inputOpts{}).OnChange(commit)
	})
	ui.Row().Style(style.Gap(12)).Children(func() {
		cell("bm", func() {
			formFieldHelp(locales.RulesBucketMask(), locales.RulesBucketMaskHelp(), "", func() {
				inputBox(e.bucket, locales.RulesBucketMask(), locales.RulesBucketMaskPh(), inputOpts{mono: true}).OnChange(commit)
			})
		})
		cell("km", func() {
			formFieldHelp(locales.RulesKeyMask(), locales.RulesKeyMaskHelp(), "", func() {
				inputBox(e.key, locales.RulesKeyMask(), locales.RulesKeyMaskPh(), inputOpts{mono: true}).OnChange(commit)
			})
		})
	})

	ruleSection(locales.RulesSectionHeaders(), locales.RulesHeadersHelp())
	a.ruleKVRows(e.headers, "hrow:", locales.RulesHeaderValue, locales.RulesRemoveHeader(), commit, func(n func() string, n0 string, kSig *ui.Signal[string], changed func()) {
		selectBox(locales.RulesHeaderName(n0), kSig, headerChoices, 200).Label(func() string { return locales.RulesHeaderName(n()) }).OnChange(changed)
	})
	ui.Row().Key("hadd").Children(func() {
		ghostButton(icons.Get("plus"), locales.RulesAddHeader(), locales.RulesAddHeaderTip(), false).
			Disabled(func() bool { return len(e.headers.Get()) >= len(headerNames) }).
			OnClick(func() {
				e.next++
				id, name := e.next, nextHeader(kvs(e.headers.Peek()))
				e.headers.Update(func(rs *[]ruleKVRow) { *rs = append(slices.Clone(*rs), ruleKVRow{id: id, k: name}) })
				commit()
			})
	})

	ruleSection(locales.RulesSectionMetadata(), locales.RulesMetadataHelp())
	a.ruleKVRows(e.meta, "mrow:", locales.RulesMetadataValue, locales.RulesRemoveMetadata(), commit, func(n func() string, n0 string, kSig *ui.Signal[string], changed func()) {
		ui.Box().Style(style.Width(200), style.NoShrink(true)).Children(func() {
			inputBox(kSig, locales.RulesMetadataKey(n0), locales.CommonKey(), inputOpts{mono: true}).Label(func() string { return locales.RulesMetadataKey(n()) }).OnChange(changed)
		})
	})
	ui.Row().Key("madd").Children(func() {
		ghostButton(icons.Get("plus"), locales.RulesAddMetadata(), locales.RulesAddMetadataTip(), false).OnClick(func() {
			e.next++
			id := e.next
			e.meta.Update(func(rs *[]ruleKVRow) { *rs = append(slices.Clone(*rs), ruleKVRow{id: id}) })
			commit()
		})
	})

	ruleSection(locales.RulesSectionStorage(), "")
	classErrFn := func() string {
		cls, other := e.class.Get(), e.otherClass.Get()
		if cls == customClass && strings.TrimSpace(other) != "" && !classNameRe.MatchString(strings.ToUpper(strings.TrimSpace(other))) {
			return locales.RewriteClassInvalid()
		}
		return ""
	}
	formFieldHelp(locales.RulesStorageClass(), locales.RulesStorageClassHelp(), classErrFn, func() {
		selectNone(locales.RulesStorageClass(), e.class, storageClassChoices(), 240).OnChange(commit)
		ui.Show(func() bool { return e.class.Get() == customClass }, func() {
			inputBox(e.otherClass, locales.RewriteCustomClass(), locales.RewriteCustomPlaceholder(), inputOpts{
				mono:      true,
				invalidFn: func() bool { return classErrFn() != "" },
			}).OnChange(commit)
		})
	})

	ruleSection(locales.RulesSectionEncryption(), "")
	ui.Row().Style(style.Gap(12)).Children(func() {
		cell("enc", func() {
			formFieldHelp(locales.RulesEncryption(), locales.RulesEncryptionHelp(), "", func() {
				selectNone(locales.RulesEncryption(), e.enc, encChoices(), 0).OnChange(commit)
			})
		})
		cell("enc2", func() {
			ui.DynamicOn(e.enc.Get, func(enc string) {
				switch enc {
				case "aws:kms":
					formFieldHelp(locales.RulesKmsKeyId(), locales.RulesKmsKeyIdHelp(), "", func() {
						inputBox(e.kms, locales.RulesKmsKeyId(), locales.RulesKmsKeyIdPh(), inputOpts{mono: true}).OnChange(commit)
					})
				case "SSE-C":
					formFieldHelp(locales.RulesKeyRef(), locales.RulesKeyRefHelp(), "", func() {
						refSelect(locales.RulesSseCKeyRef(), e.keyRef, a).OnChange(commit)
					})
				}
			})
		})
	})

	ruleSection(locales.RulesSectionCompression(), "")
	ui.Row().Style(style.Gap(12)).Children(func() {
		cell("cmp", func() {
			formFieldHelp(locales.RulesCompression(), locales.RulesCompressionHelp(), "", func() {
				selectNone(locales.RulesCompression(), e.comp, compChoices(), 0).OnChange(commit)
			})
		})
		cell("cmp2", func() {
			ui.Show(func() bool { return e.comp.Get() != "" }, func() {
				formFieldHelp(locales.RulesLevel(), locales.RulesLevelHelp(), "", func() {
					selectBox(locales.RulesCompressionLevel(), e.level, levelChoices(), 0).OnChange(commit)
				})
			})
		})
		cell("cmp3", func() {
			ui.Show(func() bool { return e.comp.Get() == "zipaes" }, func() {
				formFieldHelp(locales.RulesPassword(), locales.RulesPasswordHelp(), "", func() {
					refSelect(locales.RulesZipPasswordRef(), e.pwRef, a).OnChange(commit)
				})
			})
		})
	})
}

func (t rulesTool) itemByID(id int) (ruleItem, bool) {
	if i := t.index(id); i >= 0 {
		return t.items[i], true
	}
	return ruleItem{}, false
}

// ruleKVRows draws the header or metadata rows of the rule editor, one
// ForStore row each, so that a row keeps its focus as the others come and go.
// name draws the name control of a row, given the row's number (from 1) and its
// key's signal; then comes a value box that takes the rest and the remove
// button.
func (a *app) ruleKVRows(
	rows *ui.Store[[]ruleKVRow],
	prefix string,
	valueLabel func(string) string,
	removeLabel string,
	commit func(),
	name func(n func() string, n0 string, kSig *ui.Signal[string], changed func()),
) {
	ui.ForStore(rows, func(r ruleKVRow) int { return r.id }, func(row *ui.Store[ruleKVRow]) {
		id := row.Peek().id
		cur := row.Peek()
		kSig, vSig := ui.NewSignal(cur.k), ui.NewSignal(cur.v)
		num := rows.Select(func(rs *[]ruleKVRow) string {
			return strconv.Itoa(slices.IndexFunc(*rs, func(r ruleKVRow) bool { return r.id == id }) + 1)
		})
		ui.Row().Key(prefix+strconv.Itoa(id)).Style(style.Gap(8), style.Align(style.Center)).Children(func() {
			name(num.Get, num.Peek(), kSig, func() {
				row.Update(func(r *ruleKVRow) { r.k = kSig.Peek() })
				commit()
			})
			ui.Box().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
				inputBox(vSig, valueLabel(num.Peek()), locales.CommonValue(), inputOpts{mono: true}).
					Label(func() string { return valueLabel(num.Get()) }).
					OnChange(func() {
						row.Update(func(r *ruleKVRow) { r.v = vSig.Peek() })
						commit()
					})
			})
			iconButton(icons.Get("x"), removeLabel).OnClick(func() {
				rows.Update(func(rs *[]ruleKVRow) {
					if i := slices.IndexFunc(*rs, func(r ruleKVRow) bool { return r.id == id }); i >= 0 {
						*rs = slices.Delete(slices.Clone(*rs), i, i+1)
					}
				})
				commit()
			})
		})
	})
}

// nextHeader is the first standard header that has no row yet.
func nextHeader(rows []ruleKV) string {
	for _, n := range headerNames {
		if !slices.ContainsFunc(rows, func(r ruleKV) bool { return strings.EqualFold(r.k, n) }) {
			return n
		}
	}
	return headerNames[0]
}

func (a *app) rulesTestStrip() {
	rs := &a.tl.rules
	st := rs.st
	type result struct {
		text string
		ok   bool
	}
	res := ui.NewMemo(func() result {
		text, ok := st.Get().draftResult(rs.testBucket.Get(), rs.testKey.Get())
		return result{text, ok}
	})
	text := func() string { return res.Get().text }
	testStrip(locales.RulesTest(), locales.RulesTestHelp(), func() {
		inputBox(rs.testBucket, locales.RulesTestBucket(), locales.CommonBucket(), inputOpts{width: 180, mono: true})
		// The key takes what the bucket and the result leave, so that the strip
		// ends at the content padding.
		ui.Box().Key("test-key").Style(style.Grow(1), style.MinWidth(120)).Children(func() {
			inputBox(rs.testKey, locales.RulesTestKey(), locales.RulesObjectKey(), inputOpts{mono: true})
		})
		hasInput := ui.NewMemo(func() bool { return rs.testBucket.Get() != "" || rs.testKey.Get() != "" })
		ui.Show(hasInput, func() {
			ui.Text(locales.RulesDraftResult()).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.NoShrink(true))
			tipIfCut(ui.Text(text).Style(style.FontSize(sizeSecondary), style.SingleLine(true), style.Shrink(1), style.MinWidth(0),
				style.TextColor(func() style.Color {
					if res.Get().ok {
						return style.Palette.Text
					}
					return style.Palette.Danger
				})), text)
		})
	})
}
