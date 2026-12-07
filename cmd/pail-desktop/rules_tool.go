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

type ruleKV struct{ k, v string }

// ruleForm holds the text of the chosen rule's fields. It is turned back into
// a rule whenever fields change, so that the draft list is always current.
type ruleForm struct {
	name, bucket, key string
	headers, meta     []ruleKV
	class             string // "", a name of s3Classes, or customClass
	otherClass        string // the class typed for customClass
	enc, kms, keyRef  string // enc: "", AES256, aws:kms, SSE-C
	comp, level       string // comp: "", gzip, zip, zipaes
	pwRef             string
}

type rulesState struct {
	saved, draft []rules.UploadRule
	sel          int
	form         ruleForm
	saving       bool
	err          string
	testBucket   string
	testKey      string

	// Reactive signals for MyGo 1.0 views.
	rev           *ui.Signal[uint64]
	formGen       *ui.Signal[uint64]
	headersGen    *ui.Signal[uint64]
	metaGen       *ui.Signal[uint64]
	nameSig       *ui.Signal[string]
	bucketSig     *ui.Signal[string]
	keySig        *ui.Signal[string]
	classSig      *ui.Signal[string]
	otherClassSig *ui.Signal[string]
	encSig        *ui.Signal[string]
	kmsSig        *ui.Signal[string]
	keyRefSig     *ui.Signal[string]
	compSig       *ui.Signal[string]
	levelSig      *ui.Signal[string]
	pwRefSig      *ui.Signal[string]
	testBucketSig *ui.Signal[string]
	testKeySig    *ui.Signal[string]
}

func (rs *rulesState) initSigs() {
	if rs.rev == nil {
		rs.rev = revSig()
	}
	if rs.formGen == nil {
		rs.formGen = revSig()
	}
	if rs.headersGen == nil {
		rs.headersGen = revSig()
	}
	if rs.metaGen == nil {
		rs.metaGen = revSig()
	}
	f := &rs.form
	ensureSig(&rs.nameSig, f.name)
	ensureSig(&rs.bucketSig, f.bucket)
	ensureSig(&rs.keySig, f.key)
	ensureSig(&rs.classSig, f.class)
	ensureSig(&rs.otherClassSig, f.otherClass)
	ensureSig(&rs.encSig, f.enc)
	ensureSig(&rs.kmsSig, f.kms)
	ensureSig(&rs.keyRefSig, f.keyRef)
	ensureSig(&rs.compSig, f.comp)
	ensureSig(&rs.levelSig, f.level)
	ensureSig(&rs.pwRefSig, f.pwRef)
	ensureSig(&rs.testBucketSig, rs.testBucket)
	ensureSig(&rs.testKeySig, rs.testKey)
}

func (rs *rulesState) syncFormSigs() {
	if rs.sel >= 0 && rs.sel < len(rs.draft) {
		rs.draft[rs.sel] = rs.form.rule(rs.draft[rs.sel].Disabled)
	}
	rs.syncFormSigsOnly()
}

func (rs *rulesState) syncFormSigsOnly() {
	f := &rs.form
	setSig(&rs.nameSig, f.name)
	setSig(&rs.bucketSig, f.bucket)
	setSig(&rs.keySig, f.key)
	setSig(&rs.classSig, f.class)
	setSig(&rs.otherClassSig, f.otherClass)
	setSig(&rs.encSig, f.enc)
	setSig(&rs.kmsSig, f.kms)
	setSig(&rs.keyRefSig, f.keyRef)
	setSig(&rs.compSig, f.comp)
	setSig(&rs.levelSig, f.level)
	setSig(&rs.pwRefSig, f.pwRef)
	bumpRev(rs.formGen)
}

func (rs *rulesState) track() {
	if rs.rev != nil {
		rs.rev.Get()
	}
}

func (rs *rulesState) bump() {
	bumpRev(rs.rev)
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

func (f *ruleForm) rule(disabled bool) rules.UploadRule {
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

// draftResult evaluates the draft list for bucket and key.
func (rs *rulesState) draftResult() (string, bool) {
	o, err := rules.Evaluate(rs.draft, rs.testBucket, rs.testKey)
	if err != nil {
		return err.Error(), false
	}
	return optionsSummary(o), true
}

func (rs *rulesState) dirty() bool { return rulesJSON(rs.draft) != rulesJSON(rs.saved) }

// problem is the first thing wrong with the draft, "" when it is sound.
func (rs *rulesState) problem() string {
	if err := rules.Validate(rs.draft); err != nil {
		return err.Error()
	}
	for i, r := range rs.draft {
		if v, ok := r.Headers["Expires"]; ok {
			if _, err := http.ParseTime(v); err != nil {
				return locales.RulesProblemExpires(strconv.Itoa(i), r.Name)
			}
		}
	}
	if rs.sel >= 0 && rs.sel < len(rs.draft) && rs.form.comp == "zipaes" && rs.form.pwRef == "" {
		return locales.RulesProblemPassword()
	}
	return ""
}

// ---- actions ---------------------------------------------------------------------------------

func (a *app) rulesEnter() {
	rs := &a.tl.rules
	if rs.saved != nil || len(rs.draft) > 0 {
		a.rulesCommit()
		if rs.dirty() {
			rs.initSigs()
			return // unsaved rules wait where the user left them
		}
	}
	*rs = rulesState{saved: a.svc.UploadRules(), sel: -1}
	rs.draft = cloneRuleList(rs.saved)
	if len(rs.draft) > 0 {
		rs.sel = 0
		rs.form = formFromRule(rs.draft[0])
	}
	// Create fresh signals on enter (zero OwnedWrites if called during toolView mount).
	rs.initSigs()
}

func (a *app) rulesSelect(i int) {
	rs := &a.tl.rules
	a.rulesCommit()
	rs.sel = i
	if i >= 0 && i < len(rs.draft) {
		rs.form = formFromRule(rs.draft[i])
	}
	rs.syncFormSigsOnly()
	rs.bump()
}

// rulesCommit copies the form into the chosen rule of the draft.
func (a *app) rulesCommit() {
	rs := &a.tl.rules
	if rs.sel >= 0 && rs.sel < len(rs.draft) {
		rs.draft[rs.sel] = rs.form.rule(rs.draft[rs.sel].Disabled)
	}
}

func (a *app) rulesAdd() {
	rs := &a.tl.rules
	a.rulesCommit()
	rs.draft = append(rs.draft, rules.UploadRule{Name: locales.RulesNewRule()})
	a.rulesSelect(len(rs.draft) - 1)
}

func (a *app) rulesDuplicate() {
	rs := &a.tl.rules
	a.rulesCommit()
	if rs.sel < 0 {
		return
	}
	cp := cloneRuleList([]rules.UploadRule{rs.draft[rs.sel]})[0]
	cp.Name = locales.RulesCopyName(cp.Name)
	rs.draft = slices.Insert(rs.draft, rs.sel+1, cp)
	a.rulesSelect(rs.sel + 1)
}

func (a *app) rulesDelete() {
	rs := &a.tl.rules
	if rs.sel < 0 || rs.sel >= len(rs.draft) {
		return
	}
	rs.draft = slices.Delete(rs.draft, rs.sel, rs.sel+1)
	i := min(rs.sel, len(rs.draft)-1)
	rs.sel = -2 // force the form to reload
	a.rulesSelect(i)
}

func (a *app) rulesMove(d int) {
	rs := &a.tl.rules
	a.rulesCommit()
	j := rs.sel + d
	if rs.sel < 0 || j < 0 || j >= len(rs.draft) {
		return
	}
	rs.draft[rs.sel], rs.draft[j] = rs.draft[j], rs.draft[rs.sel]
	rs.sel = j
	rs.bump()
}

func (a *app) rulesRevert() {
	rs := &a.tl.rules
	rs.draft = cloneRuleList(rs.saved)
	rs.err = ""
	i := min(rs.sel, len(rs.draft)-1)
	rs.sel = -2
	a.rulesSelect(i)
}

func (a *app) rulesSave() {
	rs := &a.tl.rules
	if rs.saving {
		return
	}
	a.rulesCommit()
	list := cloneRuleList(rs.draft)
	rs.saving, rs.err = true, ""
	rs.bump()
	a.bg(func() func() {
		err := a.svc.SaveUploadRules(list)
		return func() {
			rs.saving = false
			if err != nil {
				rs.err = humanError(err)
				rs.bump()
				return
			}
			rs.saved = a.svc.UploadRules()
			rs.bump()
			a.toast(locales.RulesSaved())
		}
	})
}

// ---- view -------------------------------------------------------------------------------------

func (a *app) rulesView() {
	rs := &a.tl.rules
	rs.initSigs()
	emptyMemo := ui.NewMemo(func() bool {
		rs.track()
		return len(rs.draft) == 0
	})
	ui.Column().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.Show(emptyMemo, func() {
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
	rs := &a.tl.rules
	toolPane("rules-pane", 300, func() {
		paneBar("rules-bar", func() {
			paneCreate(locales.RulesAddRule(), locales.RulesAddRule()).OnClick(func() {
				a.rulesAdd()
			})
			has := func() bool { rs.track(); return rs.sel >= 0 && rs.sel < len(rs.draft) }
			paneIcon("copy", locales.RulesDuplicateRule(), locales.RulesDuplicateRule(), false).
				Disabled(func() bool { return !has() }).
				OnClick(func() { a.rulesDuplicate() })
			paneIcon("trash-2", locales.RulesDeleteRule(), locales.RulesDeleteRule(), false).
				Disabled(func() bool { return !has() }).
				OnClick(func() { a.rulesDelete() })
			ui.Spacer()
			helpIcon(locales.RulesOrderHelp())
			paneIcon("arrow-up", locales.RulesMoveRuleUp(), locales.RulesMoveUp(), false).
				Disabled(func() bool { return !has() || rs.sel == 0 }).
				OnClick(func() { a.rulesMove(-1) })
			paneIcon("arrow-down", locales.RulesMoveRuleDown(), locales.RulesMoveDown(), false).
				Disabled(func() bool { return !has() || rs.sel == len(rs.draft)-1 }).
				OnClick(func() { a.rulesMove(1) })
		})
		toolListScroll(func() {
			ui.Dynamic(func() {
				rs.track()
				for i := range rs.draft {
					idx := i
					r := rs.draft[idx]
					row := toolListRow("rule:"+strconv.Itoa(idx), idx == rs.sel)
					row.Children(func() {
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
							name := r.Name
							if strings.TrimSpace(name) == "" {
								name = locales.RulesUntitled()
							}
							col := style.Palette.Text
							if r.Disabled {
								col = style.Palette.TextMuted
							}
							ui.Text(name).Style(style.FontSize(sizeBody), style.FontWeight(500), style.TextColor(col), style.SingleLine(true))
							mono(ui.Text(maskText(r)).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted), style.SingleLine(true)))
							ui.Text(ruleSummary(r)).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted), style.SingleLine(true))
						})
						onSig := ui.NewSignal(!r.Disabled)
						switchControl(onSig, locales.RulesEnableRule(r.Name)).OnChange(func() {
							rs.draft[idx].Disabled = !onSig.Peek()
							rs.bump()
						})
					})
					row.OnClick(func() {
						if idx != rs.sel {
							a.rulesSelect(idx)
						}
					})
				}
			})
		})
	})
}

func (a *app) ruleEditor() {
	rs := &a.tl.rules
	noSel := ui.NewMemo(func() bool {
		rs.track()
		return rs.sel < 0 || rs.sel >= len(rs.draft)
	})
	ui.Column().Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0)).Children(func() {
		ui.Show(noSel, func() {
			emptyBlock("list-filter", locales.RulesNoneSelected(), "", 0)
			a.rulesFooter(false)
		}, func() {
			paneScroll(func() {
				ui.Column().Style(style.MaxWidth(640), style.AlignSelf(style.Start), style.Padding(20, 24, 24, 24), style.Gap(16)).Children(func() {
					ui.DynamicOn(rs.formGen.Get, func(_ uint64) {
						a.ruleFields(&rs.form)
					})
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
	rs := &a.tl.rules
	shown := ui.NewMemo(func() bool {
		rs.track()
		return editing || rs.dirty() || rs.err != ""
	})
	ui.Show(shown, func() {
		footerBar("rules-foot", func() {
			if editing {
				secondaryButton(locales.RulesManageSecrets(), false).OnClick(func() {
					a.openSecrets()
				})
			}
			ui.Spacer()
			msgFn := func() string {
				rs.track()
				if rs.err != "" {
					return rs.err
				}
				return rs.problem()
			}
			ui.Show(func() bool { return msgFn() != "" }, func() {
				ui.Row().Style(style.Shrink(1), style.MinWidth(0), style.MaxWidth(420)).Children(func() {
					ui.Dynamic(func() {
						resultLine("circle-alert", style.Palette.Danger, msgFn())
					})
				})
			})
			ui.Show(func() bool { rs.track(); return rs.dirty() }, func() {
				ghostButton(nil, locales.CommonRevert(), locales.RulesDiscardTip(), false).
					Disabled(func() bool { rs.track(); return rs.saving }).
					OnClick(func() { a.rulesRevert() })
			})
			primaryButton(locales.CommonSave(), false).
				Disabled(func() bool { rs.track(); return !rs.dirty() || rs.saving }).
				OnClick(func() { a.rulesSave() })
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

func (a *app) ruleFields(f *ruleForm) {
	rs := &a.tl.rules
	commit := func() {
		a.rulesCommit()
		rs.bump()
	}

	formField(locales.CommonName(), "", func() {
		inputBox(rs.nameSig, locales.CommonName(), "", inputOpts{}).OnChange(func() {
			f.name = rs.nameSig.Peek()
			commit()
		})
	})
	ui.Row().Style(style.Gap(12)).Children(func() {
		cell("bm", func() {
			formFieldHelp(locales.RulesBucketMask(), locales.RulesBucketMaskHelp(), "", func() {
				inputBox(rs.bucketSig, locales.RulesBucketMask(), locales.RulesBucketMaskPh(), inputOpts{mono: true}).OnChange(func() {
					f.bucket = rs.bucketSig.Peek()
					commit()
				})
			})
		})
		cell("km", func() {
			formFieldHelp(locales.RulesKeyMask(), locales.RulesKeyMaskHelp(), "", func() {
				inputBox(rs.keySig, locales.RulesKeyMask(), locales.RulesKeyMaskPh(), inputOpts{mono: true}).OnChange(func() {
					f.key = rs.keySig.Peek()
					commit()
				})
			})
		})
	})

	ruleSection(locales.RulesSectionHeaders(), locales.RulesHeadersHelp())
	a.ruleKVRows(&f.headers, rs.headersGen, "hrow:", locales.RulesHeaderValue, locales.RulesRemoveHeader(), func(n string, h *ruleKV, kSig *ui.Signal[string], onEdit func()) {
		selectBox(locales.RulesHeaderName(n), kSig, headerChoices, 200).OnChange(func() {
			h.k = kSig.Peek()
			onEdit()
		})
	})
	ui.Row().Key("hadd").Children(func() {
		ghostButton(icons.Get("plus"), locales.RulesAddHeader(), locales.RulesAddHeaderTip(), false).
			Disabled(func() bool { rs.headersGen.Get(); return len(f.headers) >= len(headerNames) }).
			OnClick(func() {
				f.headers = append(f.headers, ruleKV{k: nextHeader(f.headers)})
				bumpRev(rs.headersGen)
				commit()
			})
	})

	ruleSection(locales.RulesSectionMetadata(), locales.RulesMetadataHelp())
	a.ruleKVRows(&f.meta, rs.metaGen, "mrow:", locales.RulesMetadataValue, locales.RulesRemoveMetadata(), func(n string, m *ruleKV, kSig *ui.Signal[string], onEdit func()) {
		ui.Box().Style(style.Width(200), style.NoShrink(true)).Children(func() {
			inputBox(kSig, locales.RulesMetadataKey(n), locales.CommonKey(), inputOpts{mono: true}).OnChange(func() {
				m.k = kSig.Peek()
				onEdit()
			})
		})
	})
	ui.Row().Key("madd").Children(func() {
		ghostButton(icons.Get("plus"), locales.RulesAddMetadata(), locales.RulesAddMetadataTip(), false).OnClick(func() {
			f.meta = append(f.meta, ruleKV{})
			bumpRev(rs.metaGen)
			commit()
		})
	})

	ruleSection(locales.RulesSectionStorage(), "")
	classErrFn := func() string {
		cls := rs.classSig.Get()
		other := rs.otherClassSig.Get()
		if cls == customClass && strings.TrimSpace(other) != "" && !classNameRe.MatchString(strings.ToUpper(strings.TrimSpace(other))) {
			return locales.RewriteClassInvalid()
		}
		return ""
	}
	formFieldHelp(locales.RulesStorageClass(), locales.RulesStorageClassHelp(), classErrFn, func() {
		selectNone(locales.RulesStorageClass(), rs.classSig, storageClassChoices(), 240).OnChange(func() {
			f.class = rs.classSig.Peek()
			commit()
		})
		ui.Show(func() bool { return rs.classSig.Get() == customClass }, func() {
			inputBox(rs.otherClassSig, locales.RewriteCustomClass(), locales.RewriteCustomPlaceholder(), inputOpts{
				mono:      true,
				invalidFn: func() bool { return classErrFn() != "" },
			}).OnChange(func() {
				f.otherClass = rs.otherClassSig.Peek()
				commit()
			})
		})
	})

	ruleSection(locales.RulesSectionEncryption(), "")
	ui.Row().Style(style.Gap(12)).Children(func() {
		cell("enc", func() {
			formFieldHelp(locales.RulesEncryption(), locales.RulesEncryptionHelp(), "", func() {
				selectNone(locales.RulesEncryption(), rs.encSig, encChoices(), 0).OnChange(func() {
					f.enc = rs.encSig.Peek()
					commit()
				})
			})
		})
		cell("enc2", func() {
			ui.DynamicOn(rs.encSig.Get, func(enc string) {
				switch enc {
				case "aws:kms":
					formFieldHelp(locales.RulesKmsKeyId(), locales.RulesKmsKeyIdHelp(), "", func() {
						inputBox(rs.kmsSig, locales.RulesKmsKeyId(), locales.RulesKmsKeyIdPh(), inputOpts{mono: true}).OnChange(func() {
							f.kms = rs.kmsSig.Peek()
							commit()
						})
					})
				case "SSE-C":
					formFieldHelp(locales.RulesKeyRef(), locales.RulesKeyRefHelp(), "", func() {
						ui.Dynamic(func() {
							a.dlgRev.Get()
							a.toolRev.Get()
							selectNone(locales.RulesSseCKeyRef(), rs.keyRefSig, a.refChoices(locales.CommonChoose(), rs.keyRefSig.Peek()), 0).OnChange(func() {
								f.keyRef = rs.keyRefSig.Peek()
								commit()
							})
						})
					})
				}
			})
		})
	})

	ruleSection(locales.RulesSectionCompression(), "")
	ui.Row().Style(style.Gap(12)).Children(func() {
		cell("cmp", func() {
			formFieldHelp(locales.RulesCompression(), locales.RulesCompressionHelp(), "", func() {
				selectNone(locales.RulesCompression(), rs.compSig, compChoices(), 0).OnChange(func() {
					f.comp = rs.compSig.Peek()
					commit()
				})
			})
		})
		cell("cmp2", func() {
			ui.Show(func() bool { return rs.compSig.Get() != "" }, func() {
				formFieldHelp(locales.RulesLevel(), locales.RulesLevelHelp(), "", func() {
					selectBox(locales.RulesCompressionLevel(), rs.levelSig, levelChoices(), 0).OnChange(func() {
						f.level = rs.levelSig.Peek()
						commit()
					})
				})
			})
		})
		cell("cmp3", func() {
			ui.Show(func() bool { return rs.compSig.Get() == "zipaes" }, func() {
				formFieldHelp(locales.RulesPassword(), locales.RulesPasswordHelp(), "", func() {
					ui.Dynamic(func() {
						a.dlgRev.Get()
						a.toolRev.Get()
						selectNone(locales.RulesZipPasswordRef(), rs.pwRefSig, a.refChoices(locales.CommonChoose(), rs.pwRefSig.Peek()), 0).OnChange(func() {
							f.pwRef = rs.pwRefSig.Peek()
							commit()
						})
					})
				})
			})
		})
	})
}

// ruleKVRows draws the header or metadata rows of the rule editor and removes
// the one whose x was clicked. Each row is keyed prefix+index: name draws the
// name control for the row numbered n (from 1), then comes a value box that
// takes the rest (valueLabel(n) names it) and the remove button.
func (a *app) ruleKVRows(
	rows *[]ruleKV,
	gen *ui.Signal[uint64],
	prefix string,
	valueLabel func(string) string,
	removeLabel string,
	name func(n string, r *ruleKV, kSig *ui.Signal[string], onEdit func()),
) {
	rs := &a.tl.rules
	onEdit := func() {
		a.rulesCommit()
		rs.bump()
	}
	ui.DynamicOn(gen.Get, func(_ uint64) {
		for i := range *rows {
			idx := i
			r := &(*rows)[idx]
			n := strconv.Itoa(idx + 1)
			kSig := ui.NewSignal(r.k)
			vSig := ui.NewSignal(r.v)
			ui.Row().Key(prefix+strconv.Itoa(idx)).Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				name(n, r, kSig, onEdit)
				ui.Box().Style(style.Grow(1), style.MinWidth(0)).Children(func() {
					inputBox(vSig, valueLabel(n), locales.CommonValue(), inputOpts{mono: true}).OnChange(func() {
						(*rows)[idx].v = vSig.Peek()
						onEdit()
					})
				})
				iconButton(icons.Get("x"), removeLabel).OnClick(func() {
					*rows = slices.Delete(*rows, idx, idx+1)
					bumpRev(gen)
					onEdit()
				})
			})
		}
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
	testStrip(locales.RulesTest(), locales.RulesTestHelp(), func() {
		inputBox(rs.testBucketSig, locales.RulesTestBucket(), locales.CommonBucket(), inputOpts{width: 180, mono: true}).OnChange(func() {
			rs.testBucket = rs.testBucketSig.Peek()
			rs.bump()
		})
		// The key takes what the bucket and the result leave, so that the strip
		// ends at the content padding.
		ui.Box().Key("test-key").Style(style.Grow(1), style.MinWidth(120)).Children(func() {
			inputBox(rs.testKeySig, locales.RulesTestKey(), locales.RulesObjectKey(), inputOpts{mono: true}).OnChange(func() {
				rs.testKey = rs.testKeySig.Peek()
				rs.bump()
			})
		})
		hasInput := ui.NewMemo(func() bool {
			rs.track()
			return rs.testBucketSig.Get() != "" || rs.testKeySig.Get() != "" || rs.testBucket != "" || rs.testKey != ""
		})
		ui.Show(hasInput, func() {
			ui.Text(locales.RulesDraftResult()).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.NoShrink(true))
			ui.Dynamic(func() {
				rs.track()
				rs.testBucketSig.Get()
				rs.testKeySig.Get()
				res, ok := rs.draftResult()
				col := style.Palette.Text
				if !ok {
					col = style.Palette.Danger
				}
				tipIfCut(ui.Text(res).Style(style.FontSize(sizeSecondary), style.TextColor(col), style.SingleLine(true), style.Shrink(1), style.MinWidth(0)), res)
			})
		})
	})
}
