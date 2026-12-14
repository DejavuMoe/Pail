package main

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// Section forms: a few settings have a small form, the rest are edited as the
// JSON the service exchanges.
const (
	secVersioning = iota
	secEncryption
	secPublicAccess
	secOwnership
	secRequester
	secAccelerate
	secJSON
)

type bsSection struct {
	name, help func() string // the label and the "?" of the section, in the language shown
	cfg        core.BucketConfig
	form       int
	deletable  bool
}

// label is the section name in the language the app shows.
func (s bsSection) label() string { return s.name() }

var bsSections = []bsSection{
	{locales.BucketSettingsVersioningName, locales.BucketSettingsVersioningHelp, core.ConfigVersioning, secVersioning, false},
	{locales.BucketSettingsEncryptionName, locales.BucketSettingsEncryptionHelp, core.ConfigEncryption, secEncryption, true},
	{locales.BucketSettingsPublicAccessName, locales.BucketSettingsPublicAccessHelp, core.ConfigPublicAccessBlock, secPublicAccess, true},
	{locales.BucketSettingsOwnershipName, locales.BucketSettingsOwnershipHelp, core.ConfigOwnership, secOwnership, true},
	{locales.BucketSettingsPolicyName, locales.BucketSettingsPolicyHelp, core.ConfigPolicy, secJSON, true},
	{locales.BucketSettingsCorsName, locales.BucketSettingsCorsHelp, core.ConfigCORS, secJSON, true},
	{locales.BucketSettingsLifecycleName, locales.BucketSettingsLifecycleHelp, core.ConfigLifecycle, secJSON, true},
	{locales.BucketSettingsLoggingName, locales.BucketSettingsLoggingHelp, core.ConfigLogging, secJSON, false},
	{locales.BucketSettingsTagsName, locales.BucketSettingsTagsHelp, core.ConfigTagging, secJSON, true},
	{locales.BucketSettingsWebsiteName, locales.BucketSettingsWebsiteHelp, core.ConfigWebsite, secJSON, true},
	{locales.BucketSettingsObjectLockName, locales.BucketSettingsObjectLockHelp, core.ConfigObjectLock, secJSON, false},
	{locales.BucketSettingsReplicationName, locales.BucketSettingsReplicationHelp, core.ConfigReplication, secJSON, true},
	{locales.BucketSettingsRequesterName, locales.BucketSettingsRequesterHelp, core.ConfigRequestPayment, secRequester, false},
	{locales.BucketSettingsAccelerateName, locales.BucketSettingsAccelerateHelp, core.ConfigAccelerate, secAccelerate, false},
}

// bsNavW is the width of the section list of the bucket settings dialog.
const bsNavW = 200

// bucketSettings is the settings dialog of one bucket. The dialog is one
// store (which opening, which bucket, which section is chosen) and each
// section is a store of its own, so that a section keeps its form while
// another is shown. Both are made when the dialog opens; a section is read by
// the open dialog (bucketSettingsDialog), one read at a time.
type bucketSettings struct {
	openFlag
	form *formStore[bsDialog]
	secs map[core.BucketConfig]*formStore[cfgState]
	eds  map[core.BucketConfig]*cfgEditor
	// ask is the Remove confirmation on its way, if any: it belongs to one
	// opening of the dialog, and goes with it.
	ask *removeAsk
}

// removeAsk is one Remove confirmation: the opening, bucket and section store
// it was asked on. Its confirmation runs only while it is still the one
// outstanding (retireAsk drops it).
type removeAsk struct {
	title, action string // of the confirmation it opened
}

// retireAsk drops the Remove confirmation on its way, and closes it if it is
// still on screen: the dialog it was asked in is closed or opened again.
func (bs *bucketSettings) retireAsk(a *app) {
	ask := bs.ask
	if ask == nil {
		return
	}
	bs.ask = nil
	if c := a.confirm.Peek(); a.confirmOpenSig.Peek() && c.title == ask.title && c.action == ask.action {
		a.setConfirmOpen(false)
	}
}

// bsDialog is one opening of the dialog. target is the bucket and the account
// it opened on: every read and write of every section is about it.
type bsDialog struct {
	id      int
	target  bucketTarget
	section int
}

func (bs *bucketSettings) st() *formStore[bsDialog] {
	if bs.form == nil {
		bs.form = newForm(bsDialog{})
	}
	return bs.form
}

// bucketName is the bucket the dialog is about.
func (bs *bucketSettings) bucketName() string { return bs.st().Peek().target.bucket }

// sec is the store of one section of this opening.
func (bs *bucketSettings) sec(cfg core.BucketConfig) *formStore[cfgState] {
	if bs.secs == nil {
		bs.secs = map[core.BucketConfig]*formStore[cfgState]{}
	}
	s := bs.secs[cfg]
	if s == nil {
		s = newForm(cfgState{})
		bs.secs[cfg] = s
	}
	return s
}

// pick shows a section.
func (bs *bucketSettings) pick(i int) {
	bs.st().Update(func(d *bsDialog) { d.section = i })
}

// cfgEditor is the code editor of a section and the text and version it last
// held, to tell an edit made in it from a draft set from outside.
type cfgEditor struct {
	ed   *editor.State
	text string
	ver  uint64
}

// cfgState is one section: what the service holds and what the form shows.
type cfgState struct {
	// ready or failed (with err) is set as the section's read lands, and both
	// are cleared when it is to be read again; reads counts those requests, and
	// the read of the open dialog answers the last.
	ready  bool
	failed bool
	reads  int
	server string
	draft  string
	err    string
	unsupp bool

	configuring bool // "Configure" was pressed on a section with nothing set
	msg         string
	msgOK       bool
	saving      bool
	// readKeep is set on the post-save readback so edits made during the save
	// or readback (draft or small-form fields differing from snapDraft/snapForm)
	// are preserved instead of overwritten by the server response.
	readKeep  bool
	snapDraft string
	snapForm  cfgForm

	// small forms
	verStatus int // 0 Enabled, 1 Suspended
	sse       string
	kms       string
	pab       [4]bool
	owner     string
	requester bool
	accel     bool
	loaded    cfgForm // the form values as loaded, for the dirty check
}

type cfgForm struct {
	verStatus int
	sse, kms  string
	pab       [4]bool
	owner     string
	requester bool
	accel     bool
}

func (s cfgState) formNow() cfgForm {
	return cfgForm{s.verStatus, s.sse, s.kms, s.pab, s.owner, s.requester, s.accel}
}

func (s cfgState) formDirty() bool { return s.formNow() != s.loaded }

var pabFields = [4]string{"BlockPublicAcls", "IgnorePublicAcls", "BlockPublicPolicy", "RestrictPublicBuckets"}

// pabLabels and pabHelps are the switches of Public access, in the order of pabFields.
func pabLabels() [4]string {
	return [4]string{locales.BucketSettingsPabAcls(), locales.BucketSettingsPabIgnoreAcls(), locales.BucketSettingsPabPolicy(), locales.BucketSettingsPabRestrict()}
}

func pabHelps() [4]string {
	return [4]string{locales.BucketSettingsPabAclsHelp(), locales.BucketSettingsPabIgnoreAclsHelp(), locales.BucketSettingsPabPolicyHelp(), locales.BucketSettingsPabRestrictHelp()}
}

func sseChoices() []choice {
	return []choice{{"none", locales.CommonNone()}, {"AES256", "AES-256 (SSE-S3)"}, {"aws:kms", "AWS KMS"}}
}

func ownChoices() []choice {
	return []choice{
		{"BucketOwnerEnforced", locales.BucketSettingsOwnerEnforced()},
		{"BucketOwnerPreferred", locales.BucketSettingsOwnerPreferred()},
		{"ObjectWriter", locales.BucketSettingsOwnerWriter()},
	}
}

// template is what "Configure" puts in the editor of a section with nothing set.
func (bs *bucketSettings) template(cfg core.BucketConfig) string {
	switch cfg {
	case core.ConfigPolicy:
		return `{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "AllowRead",
      "Effect": "Allow",
      "Principal": "*",
      "Action": "s3:GetObject",
      "Resource": "arn:aws:s3:::` + bs.bucketName() + `/*"
    }
  ]
}`
	case core.ConfigCORS:
		return `{
  "CORSRules": [
    {
      "AllowedMethods": ["GET"],
      "AllowedOrigins": ["*"],
      "AllowedHeaders": ["*"],
      "MaxAgeSeconds": 3000
    }
  ]
}`
	case core.ConfigLifecycle:
		return `{
  "Rules": [
    {
      "ID": "expire-old-objects",
      "Status": "Enabled",
      "Filter": { "Prefix": "" },
      "Expiration": { "Days": 365 }
    }
  ]
}`
	case core.ConfigLogging:
		return `{
  "LoggingEnabled": {
    "TargetBucket": "my-log-bucket",
    "TargetPrefix": "logs/"
  }
}`
	case core.ConfigTagging:
		return `{
  "TagSet": [
    { "Key": "environment", "Value": "production" }
  ]
}`
	case core.ConfigWebsite:
		return `{
  "IndexDocument": { "Suffix": "index.html" },
  "ErrorDocument": { "Key": "error.html" }
}`
	case core.ConfigObjectLock:
		return `{
  "ObjectLockEnabled": "Enabled",
  "Rule": {
    "DefaultRetention": { "Mode": "GOVERNANCE", "Days": 30 }
  }
}`
	case core.ConfigReplication:
		return `{
  "Role": "arn:aws:iam::123456789012:role/replication-role",
  "Rules": [
    {
      "ID": "replicate-all",
      "Status": "Enabled",
      "Priority": 1,
      "Filter": { "Prefix": "" },
      "DeleteMarkerReplication": { "Status": "Disabled" },
      "Destination": { "Bucket": "arn:aws:s3:::my-destination-bucket" }
    }
  ]
}`
	}
	return "{\n  \n}"
}

func (a *app) openBucketSettings(name string) {
	if name == "" {
		return
	}
	bs := &a.mg.bs
	bs.retireAsk(a)
	bs.secs, bs.eds = map[core.BucketConfig]*formStore[cfgState]{}, map[core.BucketConfig]*cfgEditor{}
	bs.st().Set(bsDialog{id: nextFormID(), target: a.targetOf(name)})
	bs.setOpen(true)
	a.ensureVersioning(a.accountIDSig.Peek(), name)
}

// ---- loading -----------------------------------------------------------------------------

// cfgReq is what the read of the open dialog is for: this opening, this
// bucket, this section, and which request for it (cfgState.reads); need is -1
// when the section needs no read (it is loaded, or it is not a section).
type cfgReq struct {
	id     int
	target bucketKey
	cfg    core.BucketConfig
	need   int
}

// cfgAnswer is what the read lands.
type cfgAnswer struct {
	req cfgReq
	js  string
	err error
}

// readCfg is the fetch of the dialog's read.
func (a *app) readCfg(ctx context.Context, r cfgReq) (*cfgAnswer, error) {
	if r.need < 0 {
		return nil, nil
	}
	js, err := a.svc.GetBucketConfig(ctx, r.target.acct, r.target.bucket, r.cfg)
	return &cfgAnswer{req: r, js: js, err: err}, nil
}

// cfgRequest is the request of the chosen section, tracked.
func (a *app) cfgRequest() cfgReq {
	bs := &a.mg.bs
	d := bs.st().Get()
	if d.section == secDangerIndex() || d.section < 0 || d.section >= len(bsSections) {
		return cfgReq{need: -1}
	}
	cfg := bsSections[d.section].cfg
	c := bs.sec(cfg).Get()
	need := -1
	if !c.ready && !c.failed {
		need = c.reads
	}
	return cfgReq{id: d.id, target: d.target.key(), cfg: cfg, need: need}
}

// cfgLanded applies the answer of a read to its section, unless the dialog was
// opened again or the section asked again since the read began.
func (a *app) cfgLanded(ans *cfgAnswer) {
	bs := &a.mg.bs
	if ans == nil { // no read was due
		return
	}
	d := bs.st().Peek()
	if ans.req.id != d.id || ans.req.target != d.target.key() {
		return
	}
	ss := bs.sec(ans.req.cfg)
	if c := ss.Peek(); c.ready || c.failed || c.reads != ans.req.need {
		return
	}
	ss.Update(func(c *cfgState) {
		preserve := c.readKeep && (c.draft != c.snapDraft || c.formNow() != c.snapForm)
		c.readKeep = false
		if ans.err != nil {
			c.failed, c.unsupp = true, core.KindOf(ans.err) == core.ErrUnsupported
			c.err = plainError(ans.err, locales.BucketSettingsReadWhat())
			return
		}
		c.ready, c.err, c.unsupp = true, "", false
		c.server = ans.js
		if preserve {
			var tmp cfgState
			tmp.parseForm(ans.req.cfg, ans.js)
			c.loaded = tmp.loaded
			c.msg = ""
			return
		}
		c.draft, c.configuring = ans.js, false
		c.parseForm(ans.req.cfg, ans.js)
	})
}

// again asks for a section to be read again.
func (c *cfgState) again() {
	c.ready, c.failed = false, false
	c.reads++
}

// ---- saving ------------------------------------------------------------------------------

func (a *app) validateCfg(ss *formStore[cfgState]) bool {
	if msg := syntaxError(ss.Peek().draft); msg != "" {
		ss.Update(func(c *cfgState) { c.msg, c.msgOK = msg, false })
		return false
	}
	ok := locales.BucketSettingsValidJson()
	ss.Update(func(c *cfgState) { c.msg, c.msgOK = ok, true })
	return true
}

// saveCfg writes the section to the bucket the dialog opened on. js "" with
// remove removes the configuration. When another account is selected now than
// the one the dialog opened on, nothing is written.
func (a *app) saveCfg(sec bsSection, ss *formStore[cfgState], js string, remove bool) {
	a.saveCfgAs(a.mg.bs.st().Peek(), sec, ss, js, remove)
}

// saveCfgAs is saveCfg for the opening d, the one the request was made in: a
// request made in another opening (a confirmation that outlived its dialog),
// or for a section store of another opening, writes nothing.
func (a *app) saveCfgAs(d bsDialog, sec bsSection, ss *formStore[cfgState], js string, remove bool) {
	bs := &a.mg.bs
	if cur := bs.st().Peek(); !bs.isOpen() || cur.id != d.id || cur.target.key() != d.target.key() || bs.sec(sec.cfg) != ss {
		return
	}
	if ss.Peek().saving {
		return
	}
	t := d.target
	if !a.live(t) {
		bs.setOpen(false)
		return
	}
	before := ss.Peek()
	snapDraft, snapForm := before.draft, before.formNow()
	ss.Update(func(c *cfgState) { c.saving, c.msg = true, "" })
	id, cfg := d.id, sec.cfg
	a.bg(func() func() {
		ctx, cancel := a.shortCtx()
		defer cancel()
		var err error
		if remove {
			err = a.svc.DeleteBucketConfig(ctx, t.acct, t.bucket, cfg)
		} else {
			err = a.svc.PutBucketConfig(ctx, t.acct, t.bucket, cfg, js)
		}
		return func() {
			if cfg == core.ConfigVersioning {
				a.invalidateVersioning(t.acct, t.bucket)
				a.ensureVersioning(t.acct, t.bucket)
			}
			if bs.st().Peek().id != id || !bs.isOpen() {
				return
			}
			ss.Update(func(c *cfgState) {
				c.saving = false
				if err != nil {
					c.msg, c.msgOK = plainError(err, locales.BucketSettingsChangeWhat()), false
					return
				}
				edited := c.draft != snapDraft || c.formNow() != snapForm
				c.again() // read it back
				c.readKeep, c.snapDraft, c.snapForm = true, snapDraft, snapForm
				if edited {
					c.msg = ""
					return
				}
				c.msg, c.msgOK = locales.CommonSaved(), true
				if remove {
					c.msg = locales.BucketSettingsRemoved()
				}
			})
		}
	})
}

func (a *app) askRemoveCfg(sec bsSection, ss *formStore[cfgState]) {
	bs := &a.mg.bs
	d := bs.st().Peek() // the opening this question is asked in
	rows := append(a.scopeRows(Scope{Bucket: d.target.bucket}), KV{locales.BucketSettingsSettingRow(), sec.label()})
	ask := &removeAsk{title: locales.BucketSettingsRemoveTitle(), action: locales.CommonRemove()}
	bs.retireAsk(a)
	bs.ask = ask
	a.askConfirm(confirmState{
		title: ask.title, rows: rows, danger: true, action: ask.action,
		message: locales.BucketSettingsRemoveMessage(),
		run: func() {
			if bs.ask != ask { // retired: its dialog was closed or opened again
				return
			}
			bs.ask = nil
			a.saveCfgAs(d, sec, ss, "", true)
		},
	})
}

// ---- view --------------------------------------------------------------------------------

func (a *app) bucketSettingsDialog() {
	size := ui.Current().Size()
	bs := &a.mg.bs
	st := bs.st()
	openSig := bs.sig()
	ui.Watch(openSig.Get, func(on, _ bool) {
		if !on {
			bs.retireAsk(a)
		}
	})
	a.watchTarget(&bs.openFlag, func() bucketTarget { return st.Peek().target })
	modalLayer("bucket-settings", openSig, ldScrim, func(backdrop, panel ui.Element) {
		secSig := storeSig(st, func(d *bsDialog) *int { return &d.section })
		// One read of the chosen section at a time: another section or a request
		// to read it again cancels the one running.
		read := viewAsync(a, 30*time.Second, a.cfgRequest, a.readCfg)
		ui.Watch(func() *cfgAnswer {
			v, err := read.value()
			if v == nil && err != nil {
				return nil
			}
			return v
		}, func(ans, _ *cfgAnswer) { a.cfgLanded(ans) })
		t := st.Peek().target
		// The same card as every dialog (dialogFrame); only the height is fixed,
		// since the nav and the pane share it and scroll inside it.
		dialogFrame(panel, 760, size.Peek().Height)
		// 600 holds the 14 sections and the pinned "Empty or delete" row
		// without scrolling; lower windows scroll the list.
		panel.Style(
			style.Height(func() float32 { return min(600, max(360, size.Get().Height-dialogMargin)) }),
			style.MaxHeight(func() float32 { return max(240, size.Get().Height-dialogMargin) }),
		)
		dialogHeader(func() string {
			return locales.BucketSettingsTitle()
		}, func() {
			ui.Text(t.bucket).Style(style.FontSize(sizeBody), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Shrink(1), style.MinWidth(0))
			// Every section changes the bucket on the service: say which one.
			ui.Spacer()
			// The icon is centred on the text's line; the text gives the row its
			// baseline (AlignSelf), which the header lines up with the title's.
			ui.Row().Style(style.Gap(4), style.Align(style.Center), style.Shrink(1), style.MinWidth(0)).Children(func() {
				ui.Icon(iconOf("cloud")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
				ui.Text(t.account.Name+" · "+serviceLabel(t.account, t.region)).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.MinWidth(0), style.AlignSelf(style.Baseline))
			})
		})
		// One sheet in three parts: the title, the nav beside the form, the
		// buttons. The line between nav and form meets the lines above and below
		// it, so those always show here (dialogW shows them only while its body
		// scrolls).
		divider(true)
		ui.Row().Style(style.Grow(1), style.MinHeight(0), style.Align(style.Stretch)).Children(func() {
			a.settingsNav(secSig)
			a.settingsPane(secSig)
		})
		divider(true)
		dialogFooter(func() {
			buttonRow(func() {
				secondaryButton(locales.CommonClose(), false).OnClick(func() {
					bs.setOpen(false)
				})
			})
		})
	})
}

// settingsNav is the list of sections: on the card's own Surface, parted from
// the form by a 1px Border line, so the dialog stays one sheet. The rows sit
// dialogPad-8 in from the card's edge with 8px padding, so their labels start
// on the title's left edge. The current section is ActiveFill and weight 600,
// the others TextMuted (two cues).
//
// "Empty or delete" is not one of the scrolling rows: it stays at the foot of
// the nav, under a full-width Border line, so it shows at every window height
// (as a 15th row it fell below the fold even at 1440×900). Its row has the same
// insets as the rows above, so all the labels share one left edge, and the
// current-section fill travels between the two parts.
func (a *app) settingsNav(secSig *ui.Signal[int]) {
	bs := &a.mg.bs
	nav := ui.Column().Style(
		style.Width(bsNavW), style.NoShrink(true), style.MinHeight(0),
		style.BorderColor(style.Palette.Border), style.BorderWidth(0, 1, 0, 0),
	)
	fill := newMarkGroup()
	nav.Children(func() {
		ui.ScrollView().Style(style.Grow(1), style.MinHeight(0)).ScrollbarInsets(style.Pad(0, scrollBarInset, 0, 0)).Children(func() {
			ui.Column().Style(style.Padding(8, scrollGutter, 8, dialogPad-8), style.Gap(2)).Children(func() {
				for i, sec := range bsSections {
					idx := i
					lbl := sec.label()
					navRow(fill, "sec:"+lbl, lbl, func() bool { return secSig.Get() == idx }).OnClick(func() {
						bs.pick(idx)
					})
				}
			})
		})
		ui.Box().Style(style.Height(1), style.NoShrink(true), style.Background(style.Palette.Border))
		ui.Column().Style(style.NoShrink(true), style.Padding(8, scrollGutter, 8, dialogPad-8)).Children(func() {
			dangerIdx := secDangerIndex()
			navRow(fill, "sec:danger", locales.BucketSettingsDangerName(), func() bool { return secSig.Get() == dangerIdx }).OnClick(func() {
				bs.pick(dangerIdx)
			})
		})
	})
}

func (a *app) settingsPane(secSig *ui.Signal[int]) {
	bs := &a.mg.bs
	// paneKey is what makes the pane a different pane: which section, and which
	// of its four shapes (loading, failed, not configured, a form). Text typed
	// into a form, a message, a save in flight never rebuild it.
	type paneKey struct {
		id          int
		section     int
		ready       bool
		failed      bool
		configuring bool
		hasServer   bool
	}
	ui.DynamicOn(func() paneKey {
		secIdx := secSig.Get()
		k := paneKey{id: bs.st().Get().id, section: secIdx}
		if secIdx != secDangerIndex() && secIdx >= 0 && secIdx < len(bsSections) {
			c := bs.sec(bsSections[secIdx].cfg).Get()
			k.ready, k.failed = c.ready, c.failed
			k.configuring = c.configuring
			k.hasServer = c.server != ""
		}
		return k
	}, func(pk paneKey) {
		if pk.section == secDangerIndex() {
			a.dangerPane()
			return
		}
		sec := bsSections[pk.section]
		ss := bs.sec(sec.cfg)
		// The title row is as high as a nav row and as far down as the first one,
		// so the section's name stands level with the row that chose it.
		ui.Column().Key("pane:"+sec.label()).Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0), style.Padding(8, 0, 0, 0), style.Gap(12), style.Justify(style.Start)).Children(func() {
			ui.Row().Style(style.Height(28), style.Padding(0, dialogPad), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				labelHelp(sec.help(), func() ui.Element { return sectionTitle(sec.label()) })
			})
			// The form scrolls with its bar in the 20px right-hand gutter; the JSON
			// editor scrolls inside itself and takes the whole pane.
			scrolls := pk.ready && sec.form != secJSON
			body := func() {
				switch {
				case pk.failed:
					c := ss.Peek()
					if c.unsupp {
						emptyBlock("circle-alert", locales.BucketSettingsUnsupported(), "", 200)
						return
					}
					errorLine(c.err)
					ghostButton(iconOf("refresh-cw"), locales.CommonRetry, locales.CommonRetry, false).Style(style.AlignSelf(style.Start)).OnClick(func() {
						ss.Update(func(c *cfgState) { c.again() })
					})
				case !pk.ready:
					loadingLine(locales.CommonLoading())
				default:
					a.settingsBody(sec, ss)
				}
			}
			if !scrolls {
				ui.Column().Style(style.Grow(1), style.MinHeight(0), style.Padding(0, 20, 20, 20), style.Gap(16)).Children(body)
				return
			}
			paneScroll(func() {
				ui.Column().Style(style.Padding(0, 20, 20, 20), style.Gap(16)).Children(body)
			})
		})
	})
}

// secDangerIndex is the section index of "Empty or delete", after the
// settings: it loads nothing and only leads to the two confirmations.
func secDangerIndex() int { return len(bsSections) }

// dangerPane is the "Empty or delete" section. Emptying and deleting are not
// in the bucket's menu: both act on the service, and reaching them through
// here keeps them a deliberate step. Each button closes this dialog and opens
// its own confirmation, which says again where the change goes.
func (a *app) dangerPane() {
	bs := &a.mg.bs
	t := bs.st().Peek().target
	ui.Column().Key("pane:danger").Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0), style.Padding(8, 0, 0, 0), style.Gap(12), style.Justify(style.Start)).Children(func() {
		ui.Row().Style(style.Height(28), style.Padding(0, dialogPad), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			sectionTitle(locales.BucketSettingsDangerName())
		})
		paneScroll(func() {
			ui.Column().Style(style.Padding(0, 20, 20, 20), style.Gap(16)).Children(func() {
				remoteNoticeFor(t, locales.BucketSettingsDangerNotice())
				dangerAction(locales.BucketDialogsEmptyAction(), locales.BucketSettingsDangerEmptyHelp(), locales.SidebarEmptyBucket(), func() {
					bs.setOpen(false)
					a.openEmptyBucket(t.bucket)
				})
				dangerAction(locales.BucketDialogsDeleteButton(), locales.BucketSettingsDangerDeleteHelp(), locales.SidebarDeleteBucket(), func() {
					bs.setOpen(false)
					a.openDeleteBucket(t.bucket)
				})
			})
		})
	})
}

func (a *app) settingsBody(sec bsSection, ss *formStore[cfgState]) {
	switch sec.form {
	case secVersioning:
		a.versioningForm(sec, ss)
	case secEncryption:
		sseSig := storeSig(ss, func(c *cfgState) *string { return &c.sse })
		kmsSig := storeSig(ss, func(c *cfgState) *string { return &c.kms })
		ui.Column().Style(style.Gap(12)).Children(func() {
			formFieldHelp(locales.BucketSettingsDefaultEncryption(), locales.BucketSettingsDefaultEncryptionHelp(), "", func() {
				selectBox(locales.BucketSettingsDefaultEncryption(), sseSig, sseChoices(), 240).OnChange(
					storeSet(ss, sseSig, func(c *cfgState) *string { return &c.sse }, nil))
			})
			ui.Show(func() bool { return sseSig.Get() == "aws:kms" }, func() {
				formFieldHelp(locales.BucketSettingsKmsKeyId(), locales.BucketSettingsKmsKeyIdHelp(), "", func() {
					inputBox(kmsSig, locales.BucketSettingsKmsKeyId(), locales.BucketSettingsKmsPlaceholder(), inputOpts{mono: true}).OnChange(
						storeSet(ss, kmsSig, func(c *cfgState) *string { return &c.kms }, nil))
				})
			})
		})
		a.formFooter(sec, ss, true)
	case secPublicAccess:
		ui.Column().Style(style.Gap(4)).Children(func() {
			labels, helps := pabLabels(), pabHelps()
			for i := range pabFields {
				idx := i
				field := func(c *cfgState) *bool { return &c.pab[idx] }
				sig := storeSig(ss, field)
				switchRowHelp(labels[idx], helps[idx], sig).OnChange(storeSet(ss, sig, field, nil))
			}
		})
		a.formFooter(sec, ss, true)
	case secOwnership:
		ownerSig := storeSig(ss, func(c *cfgState) *string { return &c.owner })
		formField(locales.BucketSettingsOwnershipName(), "", func() {
			selectBox(locales.BucketSettingsOwnershipName(), ownerSig, ownChoices(), 260).OnChange(
				storeSet(ss, ownerSig, func(c *cfgState) *string { return &c.owner }, nil))
		})
		a.formFooter(sec, ss, true)
	case secRequester:
		reqSig := storeSig(ss, func(c *cfgState) *bool { return &c.requester })
		switchRow(locales.BucketSettingsRequesterName(), reqSig).OnChange(
			storeSet(ss, reqSig, func(c *cfgState) *bool { return &c.requester }, nil))
		a.formFooter(sec, ss, false)
	case secAccelerate:
		accSig := storeSig(ss, func(c *cfgState) *bool { return &c.accel })
		switchRow(locales.BucketSettingsAccelerateName(), accSig).OnChange(
			storeSet(ss, accSig, func(c *cfgState) *bool { return &c.accel }, nil))
		a.formFooter(sec, ss, false)
	default:
		a.jsonEditor(sec, ss)
	}
}

// cfgMessage is the line under a form: the last validate or save outcome, its
// text bound.
func (a *app) cfgMessage(ss *formStore[cfgState]) {
	const (
		none = iota
		good
		bad
	)
	kind := ss.Select(func(c *cfgState) int {
		switch {
		case c.msg == "":
			return none
		case c.msgOK:
			return good
		}
		return bad
	})
	msg := ss.Select(func(c *cfgState) string { return c.msg })
	ui.Dynamic(func() {
		switch kind.Get() {
		case good:
			resultLineBound("check", style.Palette.Success, msg.Get)
		case bad:
			resultLineBound("circle-alert", style.Palette.Danger, msg.Get)
		}
	})
}

func (a *app) versioningForm(sec bsSection, ss *formStore[cfgState]) {
	saving := ss.Select(func(c *cfgState) bool { return c.saving })
	if ss.Peek().server == "" {
		ui.Column().Style(style.Gap(12)).Children(func() {
			mutedText(locales.BucketSettingsNeverVersioned())
			a.cfgMessage(ss)
			ui.Row().Children(func() {
				primaryButton(locales.BucketSettingsEnable(), false).Disabled(saving.Get).OnClick(func() {
					ss.Update(func(c *cfgState) { c.verStatus = 0 })
					a.saveCfg(sec, ss, ss.Peek().formJSON(sec.cfg), false)
				})
			})
		})
		return
	}
	verSig := storeSig(ss, func(c *cfgState) *int { return &c.verStatus })
	cantSave := ss.Select(func(c *cfgState) bool { return c.saving || !c.formDirty() })
	ui.Column().Style(style.Gap(12)).Children(func() {
		formField(locales.CommonStatus(), "", func() {
			segmented(verSig, locales.BucketSettingsVersioningName(), locales.CommonEnabled, locales.CommonSuspended).OnChange(
				storeSet(ss, verSig, func(c *cfgState) *int { return &c.verStatus }, nil))
		})
		a.cfgMessage(ss)
		ui.Row().Style(style.Justify(style.End)).Children(func() {
			primaryButton(locales.CommonSave(), false).Disabled(cantSave.Get).OnClick(func() {
				a.saveCfg(sec, ss, ss.Peek().formJSON(sec.cfg), false)
			})
		})
	})
}

// formFooter is the message line and the buttons under a small form.
func (a *app) formFooter(sec bsSection, ss *formStore[cfgState], removable bool) {
	saving := ss.Select(func(c *cfgState) bool { return c.saving })
	cantSave := ss.Select(func(c *cfgState) bool { return c.saving || !c.formDirty() })
	a.cfgMessage(ss)
	ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
		if removable && ss.Peek().server != "" {
			ghostDanger(locales.BucketSettingsRemoveButton(), locales.BucketSettingsRemoveTip(), false).Disabled(saving.Get).OnClick(func() {
				a.askRemoveCfg(sec, ss)
			})
		}
		ui.Spacer()
		primaryButton(locales.CommonSave(), false).Disabled(cantSave.Get).OnClick(func() {
			c := ss.Peek()
			switch {
			case sec.cfg == core.ConfigEncryption && c.sse == "none":
				if c.server == "" {
					return
				}
				a.saveCfg(sec, ss, "", true)
			default:
				a.saveCfg(sec, ss, c.formJSON(sec.cfg), false)
			}
		})
	})
}

func (a *app) jsonEditor(sec bsSection, ss *formStore[cfgState]) {
	bs := &a.mg.bs
	c := ss.Peek()
	if c.server == "" && !c.configuring {
		ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Gap(4)).Children(func() {
			ui.Text(locales.BucketSettingsNotConfigured()).Style(style.FontSize(sizeBody), style.FontWeight(500), style.TextColor(style.Palette.Text))
			ui.Box().Style(style.Height(8))
			secondaryButton(locales.BucketSettingsConfigure(), false).OnClick(func() {
				tpl := bs.template(sec.cfg)
				ss.Update(func(c *cfgState) { c.draft, c.configuring, c.msg = tpl, true, "" })
			})
		})
		return
	}
	saving := ss.Select(func(c *cfgState) bool { return c.saving })
	cantSave := ss.Select(func(c *cfgState) bool {
		changed := strings.TrimSpace(c.draft) != "" && c.draft != c.server
		return c.saving || !changed
	})
	a.codeEditor(sec, ss)
	a.cfgMessage(ss)
	ui.Row().Style(style.Gap(8), style.Align(style.Center), style.NoShrink(true)).Children(func() {
		if sec.deletable && c.server != "" {
			ghostDanger(locales.BucketSettingsRemoveButton(), locales.BucketSettingsRemoveTip(), false).Disabled(saving.Get).OnClick(func() {
				a.askRemoveCfg(sec, ss)
			})
		}
		ui.Spacer()
		secondaryButton(locales.BucketSettingsValidate(), false).Disabled(saving.Get).OnClick(func() {
			a.validateCfg(ss)
		})
		primaryButton(locales.CommonSave(), false).Disabled(cantSave.Get).OnClick(func() {
			if a.validateCfg(ss) {
				ss.Update(func(c *cfgState) { c.msg = "" })
				a.saveCfg(sec, ss, ss.Peek().draft, false)
			}
		})
	})
}

// codeEditor is the JSON text of a section in mygo's code editor, kept in
// step with the section's draft (which the rest of the dialog reads and
// writes).
func (a *app) codeEditor(sec bsSection, ss *formStore[cfgState]) {
	bs := &a.mg.bs
	readTok := tokensReader()
	readTheme := themeReader()
	if bs.eds == nil {
		bs.eds = map[core.BucketConfig]*cfgEditor{}
	}
	e := bs.eds[sec.cfg]
	if e == nil {
		draft := ss.Peek().draft
		buf := editor.NewBuffer(draft)
		buf.SetLanguage(editor.LanguageNamed("json"))
		e = &cfgEditor{
			ed: &editor.State{
				Buffer:    buf,
				NoFolding: true,
				Label:     locales.BucketSettingsEditorLabel(sec.label()),
				Theme:     codeTheme(tkPeek(), ui.Untrack(readTheme)),
			},
			text: draft, ver: buf.Version(),
		}
		bs.eds[sec.cfg] = e
	}

	// Keep editor theme & label synced with theme cross-fade and locale changes.
	type editorChrome struct {
		tok   tokens
		theme *ui.Theme
		label string
		lang  string
	}
	ui.WatchFunc(func() editorChrome {
		lang := i18n.Locale()
		return editorChrome{
			tok:   readTok(),
			theme: readTheme(),
			label: locales.BucketSettingsEditorLabel(sec.label()),
			lang:  lang,
		}
	}, func(v, _ editorChrome) {
		e.ed.Theme = codeTheme(v.tok, v.theme)
		e.ed.Label = v.label
		e.ed.Refresh()
	}, func(x, y editorChrome) bool { return x == y })

	// Follow external draft updates (reload, template) while the editor is mounted.
	draft := ss.Select(func(c *cfgState) string { return c.draft })
	ui.Watch(draft.Get, func(d, _ string) {
		if d != e.text {
			e.ed.Buffer.Reset(d)
			e.text, e.ver = d, e.ed.Buffer.Version()
			e.ed.Refresh()
		}
	})

	// Track user edits reactively via the editor's version and sync them back
	// into the draft.
	ui.Watch(e.ed.Version, func(v, _ uint64) {
		if v != e.ver {
			text := e.ed.Buffer.String()
			e.text, e.ver = text, v
			ss.Update(func(c *cfgState) { c.draft, c.msg = text, "" })
		}
	})

	// An input like any other: Surface, a BorderStrong outline, Focus while it
	// has the keyboard.
	box := ui.Column().Key("jsonbox:"+string(sec.cfg)).Style(
		style.Grow(1), style.MinHeight(120), style.Radius(RadiusControl),
		style.Background(style.Palette.Surface), style.Overflow(style.Clip),
		style.BorderWidth(1), style.BorderColor(style.Palette.BorderStrong),
		style.FocusWithin(style.BorderColor(style.Palette.Focus)),
	)
	box.Children(func() {
		editor.View(e.ed).Style(style.Grow(1), style.Width(style.Fill))
	})
}

// parseForm reads the values of the small forms out of the JSON the service
// returned.
func (s *cfgState) parseForm(cfg core.BucketConfig, js string) {
	switch cfg {
	case core.ConfigVersioning:
		s.verStatus = 0
		if parseVersioning(js) == "Suspended" {
			s.verStatus = 1
		}
	case core.ConfigEncryption:
		s.sse, s.kms = "none", ""
		var v struct {
			Rules []struct {
				ApplyServerSideEncryptionByDefault *struct {
					SSEAlgorithm   string
					KMSMasterKeyID *string
				}
			}
		}
		if json.Unmarshal([]byte(js), &v) == nil && len(v.Rules) > 0 && v.Rules[0].ApplyServerSideEncryptionByDefault != nil {
			d := v.Rules[0].ApplyServerSideEncryptionByDefault
			s.sse = d.SSEAlgorithm
			if d.KMSMasterKeyID != nil {
				s.kms = *d.KMSMasterKeyID
			}
		}
	case core.ConfigPublicAccessBlock:
		s.pab = [4]bool{}
		var v map[string]any
		if json.Unmarshal([]byte(js), &v) == nil {
			for i, f := range pabFields {
				if b, ok := v[f].(bool); ok {
					s.pab[i] = b
				}
			}
		}
	case core.ConfigOwnership:
		s.owner = "BucketOwnerEnforced"
		var v struct {
			Rules []struct{ ObjectOwnership string }
		}
		if json.Unmarshal([]byte(js), &v) == nil && len(v.Rules) > 0 && v.Rules[0].ObjectOwnership != "" {
			s.owner = v.Rules[0].ObjectOwnership
		}
	case core.ConfigRequestPayment:
		var v struct{ Payer string }
		_ = json.Unmarshal([]byte(js), &v)
		s.requester = v.Payer == "Requester"
	case core.ConfigAccelerate:
		var v struct{ Status string }
		_ = json.Unmarshal([]byte(js), &v)
		s.accel = v.Status == "Enabled"
	}
	s.loaded = s.formNow()
}

// ---- saving ------------------------------------------------------------------------------

// syntaxError words what is wrong with the JSON text, "" when it is fine.
func syntaxError(text string) string {
	var v any
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		return locales.BucketSettingsInvalidJson(err.Error())
	}
	if _, ok := v.(map[string]any); !ok {
		return locales.BucketSettingsNotObject()
	}
	return ""
}

// formJSON builds the JSON a small form stands for.
func (s cfgState) formJSON(cfg core.BucketConfig) string {
	var v any
	switch cfg {
	case core.ConfigVersioning:
		st := "Enabled"
		if s.verStatus == 1 {
			st = "Suspended"
		}
		v = map[string]any{"Status": st}
	case core.ConfigEncryption:
		d := map[string]any{"SSEAlgorithm": s.sse}
		if s.sse == "aws:kms" && strings.TrimSpace(s.kms) != "" {
			d["KMSMasterKeyID"] = strings.TrimSpace(s.kms)
		}
		v = map[string]any{"Rules": []any{map[string]any{"ApplyServerSideEncryptionByDefault": d}}}
	case core.ConfigPublicAccessBlock:
		m := map[string]any{}
		for i, f := range pabFields {
			m[f] = s.pab[i]
		}
		v = m
	case core.ConfigOwnership:
		v = map[string]any{"Rules": []any{map[string]any{"ObjectOwnership": s.owner}}}
	case core.ConfigRequestPayment:
		p := "BucketOwner"
		if s.requester {
			p = "Requester"
		}
		v = map[string]any{"Payer": p}
	case core.ConfigAccelerate:
		st := "Suspended"
		if s.accel {
			st = "Enabled"
		}
		v = map[string]any{"Status": st}
	}
	b, _ := json.MarshalIndent(v, "", "  ")
	return string(b)
}

// ghostDanger is a ghost button whose label is Danger-colored.
func ghostDanger(label, tip string, disabled bool) ui.Element {
	b := ui.ButtonBase().Key("gd:"+label).Label(label).Tooltip(tip).Style(
		style.Radius(RadiusControl), style.Height(28), style.Padding(0, 8),
		style.Align(style.Center), style.Justify(style.Center),
		style.Hover(style.Background(style.Palette.SurfaceHover)),
		style.Pressed(style.Background(style.Palette.SurfacePressed)),
		style.Disabled(style.Opacity(0.4), style.Background(style.Transparent)),
	)
	if disabled {
		b.Disabled(true)
	}
	return b.Children(func() {
		ui.Text(label).Style(style.FontSize(sizeBody), style.TextColor(style.Palette.Danger), style.SingleLine(true))
	})
}

// codeTheme colors the JSON editor from the design tokens alone: neutral
// text, muted strings, subtle punctuation, Danger for invalid input.
func codeTheme(k tokens, uiTheme *ui.Theme) *editor.Theme {
	th := editor.DefaultTheme(uiTheme)
	th.Background, th.Text = k.Surface, k.Text
	th.LineNumber, th.ActiveLineNumber = k.TextSubtle, k.TextMuted
	th.ActiveLine = k.ActiveFill.Alpha(0.5)
	th.Selection, th.InactiveSelection = k.Selection, k.Selection.Alpha(0.6)
	th.Cursor = k.Text
	th.IndentGuide, th.ActiveIndentGuide = k.Border, k.BorderStrong
	th.MatchingBracket = k.TextSubtle.Alpha(0.5)
	th.Error = k.Danger
	for i := range th.Tokens {
		th.Tokens[i] = editor.TokenStyle{Color: k.Text}
	}
	th.Tokens[editor.TokenString] = editor.TokenStyle{Color: k.TextMuted}
	th.Tokens[editor.TokenPunctuation] = editor.TokenStyle{Color: k.TextSubtle}
	th.Tokens[editor.TokenOperator] = editor.TokenStyle{Color: k.TextSubtle}
	th.Tokens[editor.TokenComment] = editor.TokenStyle{Color: k.TextSubtle}
	th.Tokens[editor.TokenInvalid] = editor.TokenStyle{Color: k.Danger}
	return th
}

// dangerAction is one row of dangerPane: a title and what it does, and an
// outlined Danger button that opens the confirmation.
func dangerAction(title, help, button string, open func()) {
	ui.Row().Key("danger:"+button).Style(style.Gap(16), style.Align(style.Center)).Children(func() {
		ui.Column().Style(style.Gap(2), style.Grow(1), style.MinWidth(0)).Children(func() {
			ui.Text(title).Style(style.FontSize(sizeBody), style.FontWeight(500), style.TextColor(style.Palette.Text))
			mutedText(help)
		})
		dangerOutlineButton(button, false).Style(style.NoShrink(true)).OnClick(open)
	})
}
