package main

import (
	"encoding/json"
	"strings"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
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

// bucketSettings is the settings dialog of one bucket.
type bucketSettings struct {
	open       bool
	openSig    *ui.Signal[bool]
	bucket     string
	section    int
	sectionSig *ui.Signal[int]
	secs       map[core.BucketConfig]*cfgState
	gen        int
}

// cfgState is one section: what the service holds and what the form shows.
type cfgState struct {
	state  loadPhase
	server string
	draft  string
	err    string
	unsupp bool

	configuring bool // "Configure" was pressed on a section with nothing set
	msg         string
	msgOK       bool
	saving      bool

	// small forms
	verStatus int // 0 Enabled, 1 Suspended
	sse       string
	kms       string
	pab       [4]bool
	owner     string
	requester bool
	accel     bool
	loaded    cfgForm // the form values as loaded, for the dirty check

	// JSON editor: the buffer behind draft, and the text and version last synced.
	ed     *editor.State
	edText string
	edVer  uint64
}

type cfgForm struct {
	verStatus int
	sse, kms  string
	pab       [4]bool
	owner     string
	requester bool
	accel     bool
}

func (s *cfgState) formNow() cfgForm {
	return cfgForm{s.verStatus, s.sse, s.kms, s.pab, s.owner, s.requester, s.accel}
}

func (s *cfgState) formDirty() bool { return s.formNow() != s.loaded }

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

func (a *app) openBucketSettings(name string) {
	if name == "" {
		return
	}
	bs := &a.mg.bs
	oSig := ensureSig(&bs.openSig, false)
	sSig := ensureSig(&bs.sectionSig, 0)
	*bs = bucketSettings{
		open:       true,
		openSig:    oSig,
		bucket:     name,
		section:    0,
		sectionSig: sSig,
		secs:       map[core.BucketConfig]*cfgState{},
		gen:        bs.gen + 1,
	}
	sSig.Set(0)
	oSig.Set(true)
	a.notifyDlg()
	a.ensureVersioning(a.accountID, name)
}

func (bs *bucketSettings) cur() (bsSection, *cfgState) {
	sec := bsSections[bs.section]
	if bs.secs == nil {
		bs.secs = map[core.BucketConfig]*cfgState{}
	}
	s := bs.secs[sec.cfg]
	if s == nil {
		s = &cfgState{}
		bs.secs[sec.cfg] = s
	}
	return sec, s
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
      "Resource": "arn:aws:s3:::` + bs.bucket + `/*"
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

// ---- loading -----------------------------------------------------------------------------

func (a *app) ensureCfg() {
	bs := &a.mg.bs
	if !bs.open || bs.section == secDangerIndex() {
		return
	}
	sec, s := bs.cur()
	if s.state != loadNone {
		return
	}
	s.state = loadBusy
	gen, acct, bucket, cfg := bs.gen, a.accountID, bs.bucket, sec.cfg
	a.bg(func() func() {
		ctx, cancel := a.shortCtx()
		defer cancel()
		js, err := a.svc.GetBucketConfig(ctx, acct, bucket, cfg)
		return func() {
			bs := &a.mg.bs
			if bs.gen != gen || !bs.open {
				return
			}
			s := bs.secs[cfg]
			if s == nil {
				return
			}
			if err != nil {
				s.state, s.unsupp = loadFailed, core.KindOf(err) == core.ErrUnsupported
				s.err = plainError(err, locales.BucketSettingsReadWhat())
				a.notifyDlg()
				return
			}
			s.state, s.err, s.unsupp = loadReady, "", false
			s.server, s.draft, s.configuring = js, js, false
			s.parseForm(cfg, js)
			a.notifyDlg()
		}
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

func (a *app) validateCfg(s *cfgState) bool {
	if msg := syntaxError(s.draft); msg != "" {
		s.msg, s.msgOK = msg, false
		a.notifyDlg()
		return false
	}
	s.msg, s.msgOK = locales.BucketSettingsValidJson(), true
	a.notifyDlg()
	return true
}

// formJSON builds the JSON a small form stands for.
func (s *cfgState) formJSON(cfg core.BucketConfig) string {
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

// saveCfg writes the section. js "" with remove removes the configuration.
func (a *app) saveCfg(sec bsSection, s *cfgState, js string, remove bool) {
	bs := &a.mg.bs
	if s.saving {
		return
	}
	s.saving, s.msg = true, ""
	a.notifyDlg()
	gen, acct, bucket, cfg := bs.gen, a.accountID, bs.bucket, sec.cfg
	a.bg(func() func() {
		ctx, cancel := a.shortCtx()
		defer cancel()
		var err error
		if remove {
			err = a.svc.DeleteBucketConfig(ctx, acct, bucket, cfg)
		} else {
			err = a.svc.PutBucketConfig(ctx, acct, bucket, cfg, js)
		}
		return func() {
			bs := &a.mg.bs
			if cfg == core.ConfigVersioning {
				a.invalidateVersioning(acct, bucket)
				a.ensureVersioning(acct, bucket)
			}
			if bs.gen != gen || !bs.open {
				return
			}
			s := bs.secs[cfg]
			if s == nil {
				return
			}
			s.saving = false
			if err != nil {
				s.msg, s.msgOK = plainError(err, locales.BucketSettingsChangeWhat()), false
				a.notifyDlg()
				return
			}
			s.state = loadNone // read it back
			s.msg, s.msgOK = locales.CommonSaved(), true
			if remove {
				s.msg = locales.BucketSettingsRemoved()
			}
			a.notifyDlg()
		}
	})
}

func (a *app) askRemoveCfg(sec bsSection, s *cfgState) {
	bs := &a.mg.bs
	rows := append(a.scopeRows(Scope{Bucket: bs.bucket}), KV{locales.BucketSettingsSettingRow(), sec.label()})
	a.confirm = confirmState{
		open: true, title: locales.BucketSettingsRemoveTitle(), rows: rows, danger: true, action: locales.CommonRemove(),
		message: locales.BucketSettingsRemoveMessage(),
		run:     func() { a.saveCfg(sec, s, "", true) },
	}
	a.setConfirmOpen(true)
}

// ---- view --------------------------------------------------------------------------------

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

func (a *app) bucketSettingsDialog() {
	size := ui.Current().Size()
	bs := &a.mg.bs
	openSig := dlgOpenSig(bs.open, &bs.openSig)
	secSig := ensureSig(&bs.sectionSig, bs.section)
	ui.Watch(openSig.Get, func(on, _ bool) { bs.open = on })
	ui.Watch(a.dlgRev.Get, func(_, _ uint64) { secSig.Set(bs.section) })
	type cfgReq struct {
		open    bool
		section int
		rev     uint64
	}
	ui.Watch(func() cfgReq {
		return cfgReq{
			open:    openSig.Get(),
			section: secSig.Get(),
			rev:     a.dlgRev.Get(),
		}
	}, func(r, _ cfgReq) {
		if r.open && r.section != secDangerIndex() {
			a.ensureCfg()
		}
	})
	modalLayer("bucket-settings", openSig, ldScrim, func(backdrop, panel ui.Element) {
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
			a.langRev.Get()
			return locales.BucketSettingsTitle()
		}, func() {
			ui.Text(func() string {
				a.dlgRev.Get()
				return bs.bucket
			}).Style(style.FontSize(sizeBody), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.Shrink(1), style.MinWidth(0))
			// Every section changes the bucket on the service: say which one.
			ui.Spacer()
			// The icon is centred on the text's line; the text gives the row its
			// baseline (AlignSelf), which the header lines up with the title's.
			ui.Row().Style(style.Gap(4), style.Align(style.Center), style.Shrink(1), style.MinWidth(0)).Children(func() {
				ui.Icon(iconOf("cloud")).Style(style.FontSize(12), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
				ui.Text(func() string {
					a.dlgRev.Get()
					a.navRev.Get()
					a.langRev.Get()
					return a.account().Name + " · " + serviceLabel(a.account(), a.bucketRegion(bs.bucket))
				}).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.MinWidth(0), style.AlignSelf(style.Baseline))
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
			ui.DynamicOn(a.langRev.Get, func(_ uint64) {
				buttonRow(func() {
					secondaryButton(locales.CommonClose(), false).OnClick(func() {
						bs.open = false
						openSig.Set(false)
						a.notifyDlg()
					})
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
		ui.DynamicOn(a.langRev.Get, func(_ uint64) {
			ui.ScrollView().Style(style.Grow(1), style.MinHeight(0)).ScrollbarInsets(style.Pad(0, scrollBarInset, 0, 0)).Children(func() {
				ui.Column().Style(style.Padding(8, scrollGutter, 8, dialogPad-8), style.Gap(2)).Children(func() {
					for i, sec := range bsSections {
						idx := i
						lbl := sec.label()
						navRow(fill, "sec:"+lbl, lbl, func() bool { return secSig.Get() == idx }).OnClick(func() {
							bs.section = idx
							secSig.Set(idx)
							a.notifyDlg()
						})
					}
				})
			})
			ui.Box().Style(style.Height(1), style.NoShrink(true), style.Background(style.Palette.Border))
			ui.Column().Style(style.NoShrink(true), style.Padding(8, scrollGutter, 8, dialogPad-8)).Children(func() {
				dangerIdx := secDangerIndex()
				navRow(fill, "sec:danger", locales.BucketSettingsDangerName(), func() bool { return secSig.Get() == dangerIdx }).OnClick(func() {
					bs.section = dangerIdx
					secSig.Set(dangerIdx)
					a.notifyDlg()
				})
			})
		})
	})
}

func (a *app) settingsPane(secSig *ui.Signal[int]) {
	bs := &a.mg.bs
	type paneKey struct {
		section     int
		loadState   loadPhase
		configuring bool
		hasServer   bool
		langRev     uint64
		gen         int
	}
	ui.DynamicOn(func() paneKey {
		a.dlgRev.Get()
		secIdx := secSig.Get()
		k := paneKey{
			section: secIdx,
			langRev: a.langRev.Get(),
			gen:     bs.gen,
		}
		if secIdx != secDangerIndex() && secIdx >= 0 && secIdx < len(bsSections) {
			cfg := bsSections[secIdx].cfg
			if st := bs.secs[cfg]; st != nil {
				k.loadState = st.state
				k.configuring = st.configuring
				k.hasServer = st.server != ""
			}
		}
		return k
	}, func(pk paneKey) {
		if pk.section == secDangerIndex() {
			a.dangerPane()
			return
		}
		sec, st := bs.cur()
		// The title row is as high as a nav row and as far down as the first one,
		// so the section's name stands level with the row that chose it.
		ui.Column().Key("pane:"+sec.label()).Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0), style.Padding(8, 0, 0, 0), style.Gap(12), style.Justify(style.Start)).Children(func() {
			ui.Row().Style(style.Height(28), style.Padding(0, dialogPad), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				labelHelp(sec.help(), func() ui.Element { return sectionTitle(sec.label()) })
			})
			// The form scrolls with its bar in the 20px right-hand gutter; the JSON
			// editor scrolls inside itself and takes the whole pane.
			scrolls := st.state == loadReady && sec.form != secJSON
			body := func() {
				switch st.state {
				case loadNone, loadBusy:
					loadingLine(locales.CommonLoading())
				case loadFailed:
					if st.unsupp {
						emptyBlock("circle-alert", locales.BucketSettingsUnsupported(), "", 200)
						return
					}
					errorLine(st.err)
					ghostButton(iconOf("refresh-cw"), locales.CommonRetry(), locales.CommonRetry(), false).Style(style.AlignSelf(style.Start)).OnClick(func() {
						st.state = loadNone
						a.notifyDlg()
					})
				default:
					a.settingsBody(sec, st)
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
	name := bs.bucket
	ui.Column().Key("pane:danger").Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0), style.Padding(8, 0, 0, 0), style.Gap(12), style.Justify(style.Start)).Children(func() {
		ui.Row().Style(style.Height(28), style.Padding(0, dialogPad), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			sectionTitle(locales.BucketSettingsDangerName())
		})
		paneScroll(func() {
			ui.Column().Style(style.Padding(0, 20, 20, 20), style.Gap(16)).Children(func() {
				a.remoteNotice(locales.BucketSettingsDangerNotice(), name)
				dangerAction(locales.BucketDialogsEmptyAction(), locales.BucketSettingsDangerEmptyHelp(), locales.SidebarEmptyBucket(), func() {
					bs.open = false
					dlgSyncOpen(false, &bs.openSig)
					a.openEmptyBucket(name)
				})
				dangerAction(locales.BucketDialogsDeleteButton(), locales.BucketSettingsDangerDeleteHelp(), locales.SidebarDeleteBucket(), func() {
					bs.open = false
					dlgSyncOpen(false, &bs.openSig)
					a.openDeleteBucket(name)
				})
			})
		})
	})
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

func (a *app) settingsBody(sec bsSection, st *cfgState) {
	switch sec.form {
	case secVersioning:
		a.versioningForm(sec, st)
	case secEncryption:
		sseSig := ui.NewSignal(st.sse)
		kmsSig := ui.NewSignal(st.kms)
		ui.Watch(a.dlgRev.Get, func(_, _ uint64) {
			sseSig.Set(st.sse)
			kmsSig.Set(st.kms)
		})
		ui.Column().Style(style.Gap(12)).Children(func() {
			formFieldHelp(locales.BucketSettingsDefaultEncryption(), locales.BucketSettingsDefaultEncryptionHelp(), "", func() {
				selectBox(locales.BucketSettingsDefaultEncryption(), sseSig, sseChoices(), 240).OnChange(func() {
					st.sse = sseSig.Peek()
					a.notifyDlg()
				})
			})
			ui.Show(func() bool { return sseSig.Get() == "aws:kms" }, func() {
				formFieldHelp(locales.BucketSettingsKmsKeyId(), locales.BucketSettingsKmsKeyIdHelp(), "", func() {
					inputBox(kmsSig, locales.BucketSettingsKmsKeyId(), locales.BucketSettingsKmsPlaceholder(), inputOpts{mono: true}).OnChange(func() {
						st.kms = kmsSig.Peek()
						a.notifyDlg()
					})
				})
			})
		})
		a.formFooter(sec, st, true)
	case secPublicAccess:
		var pabSigs [4]*ui.Signal[bool]
		for i := range st.pab {
			pabSigs[i] = ui.NewSignal(st.pab[i])
		}
		ui.Watch(a.dlgRev.Get, func(_, _ uint64) {
			for i := range st.pab {
				pabSigs[i].Set(st.pab[i])
			}
		})
		ui.Column().Style(style.Gap(4)).Children(func() {
			labels, helps := pabLabels(), pabHelps()
			for i := range st.pab {
				idx := i
				switchRowHelp(labels[idx], helps[idx], pabSigs[idx]).OnChange(func() {
					st.pab[idx] = pabSigs[idx].Peek()
					a.notifyDlg()
				})
			}
		})
		a.formFooter(sec, st, true)
	case secOwnership:
		ownerSig := ui.NewSignal(st.owner)
		ui.Watch(a.dlgRev.Get, func(_, _ uint64) {
			ownerSig.Set(st.owner)
		})
		formField(locales.BucketSettingsOwnershipName(), "", func() {
			selectBox(locales.BucketSettingsOwnershipName(), ownerSig, ownChoices(), 260).OnChange(func() {
				st.owner = ownerSig.Peek()
				a.notifyDlg()
			})
		})
		a.formFooter(sec, st, true)
	case secRequester:
		reqSig := ui.NewSignal(st.requester)
		ui.Watch(a.dlgRev.Get, func(_, _ uint64) {
			reqSig.Set(st.requester)
		})
		switchRow(locales.BucketSettingsRequesterName(), reqSig).OnChange(func() {
			st.requester = reqSig.Peek()
			a.notifyDlg()
		})
		a.formFooter(sec, st, false)
	case secAccelerate:
		accSig := ui.NewSignal(st.accel)
		ui.Watch(a.dlgRev.Get, func(_, _ uint64) {
			accSig.Set(st.accel)
		})
		switchRow(locales.BucketSettingsAccelerateName(), accSig).OnChange(func() {
			st.accel = accSig.Peek()
			a.notifyDlg()
		})
		a.formFooter(sec, st, false)
	default:
		a.jsonEditor(sec, st)
	}
}

// resultLine under a form: the last validate or save outcome.
func (a *app) cfgMessage(st *cfgState) {
	ui.Dynamic(func() {
		a.dlgRev.Get()
		if st.msg == "" {
			return
		}
		if st.msgOK {
			resultLine("check", style.Palette.Success, st.msg)
		} else {
			resultLine("circle-alert", style.Palette.Danger, st.msg)
		}
	})
}

func (a *app) versioningForm(sec bsSection, st *cfgState) {
	if st.server == "" {
		ui.Column().Style(style.Gap(12)).Children(func() {
			mutedText(locales.BucketSettingsNeverVersioned())
			a.cfgMessage(st)
			ui.Row().Children(func() {
				primaryButton(locales.BucketSettingsEnable(), false).Disabled(func() bool {
					a.dlgRev.Get()
					return st.saving
				}).OnClick(func() {
					st.verStatus = 0
					a.saveCfg(sec, st, st.formJSON(sec.cfg), false)
				})
			})
		})
		return
	}
	verSig := ui.NewSignal(st.verStatus)
	ui.Watch(a.dlgRev.Get, func(_, _ uint64) {
		verSig.Set(st.verStatus)
	})
	ui.Column().Style(style.Gap(12)).Children(func() {
		formField(locales.CommonStatus(), "", func() {
			segmented(verSig, locales.BucketSettingsVersioningName(), locales.CommonEnabled(), locales.CommonSuspended()).OnChange(func() {
				st.verStatus = verSig.Peek()
				a.notifyDlg()
			})
		})
		a.cfgMessage(st)
		ui.Row().Style(style.Justify(style.End)).Children(func() {
			primaryButton(locales.CommonSave(), false).Disabled(func() bool {
				a.dlgRev.Get()
				return st.saving || !st.formDirty()
			}).OnClick(func() {
				a.saveCfg(sec, st, st.formJSON(sec.cfg), false)
			})
		})
	})
}

// formFooter is the message line and the buttons under a small form.
func (a *app) formFooter(sec bsSection, st *cfgState, removable bool) {
	a.cfgMessage(st)
	ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
		if removable && st.server != "" {
			ghostDanger(locales.BucketSettingsRemoveButton(), locales.BucketSettingsRemoveTip(), false).Disabled(func() bool {
				a.dlgRev.Get()
				return st.saving
			}).OnClick(func() {
				a.askRemoveCfg(sec, st)
			})
		}
		ui.Spacer()
		primaryButton(locales.CommonSave(), false).Disabled(func() bool {
			a.dlgRev.Get()
			return st.saving || !st.formDirty()
		}).OnClick(func() {
			switch {
			case sec.cfg == core.ConfigEncryption && st.sse == "none":
				if st.server == "" {
					return
				}
				a.saveCfg(sec, st, "", true)
			default:
				a.saveCfg(sec, st, st.formJSON(sec.cfg), false)
			}
		})
	})
}

func (a *app) jsonEditor(sec bsSection, st *cfgState) {
	bs := &a.mg.bs
	if st.server == "" && !st.configuring {
		ui.Column().Style(style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Gap(4)).Children(func() {
			ui.Text(locales.BucketSettingsNotConfigured()).Style(style.FontSize(sizeBody), style.FontWeight(500), style.TextColor(style.Palette.Text))
			ui.Box().Style(style.Height(8))
			secondaryButton(locales.BucketSettingsConfigure(), false).OnClick(func() {
				st.draft, st.configuring, st.msg = bs.template(sec.cfg), true, ""
				a.notifyDlg()
			})
		})
		return
	}
	a.codeEditor(sec, st)
	a.cfgMessage(st)
	ui.Row().Style(style.Gap(8), style.Align(style.Center), style.NoShrink(true)).Children(func() {
		if sec.deletable && st.server != "" {
			ghostDanger(locales.BucketSettingsRemoveButton(), locales.BucketSettingsRemoveTip(), false).Disabled(func() bool {
				a.dlgRev.Get()
				return st.saving
			}).OnClick(func() {
				a.askRemoveCfg(sec, st)
			})
		}
		ui.Spacer()
		secondaryButton(locales.BucketSettingsValidate(), false).Disabled(func() bool {
			a.dlgRev.Get()
			return st.saving
		}).OnClick(func() {
			a.validateCfg(st)
		})
		primaryButton(locales.CommonSave(), false).Disabled(func() bool {
			a.dlgRev.Get()
			changed := strings.TrimSpace(st.draft) != "" && st.draft != st.server
			return st.saving || !changed
		}).OnClick(func() {
			if a.validateCfg(st) {
				st.msg = ""
				a.saveCfg(sec, st, st.draft, false)
			}
		})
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

// codeEditor is the JSON text of a section in mygo's code editor, kept in
// step with st.draft (which the rest of the dialog reads and writes).
func (a *app) codeEditor(sec bsSection, st *cfgState) {
	readTok := tokensReader()
	readTheme := themeReader()
	if st.ed == nil {
		buf := editor.NewBuffer(st.draft)
		buf.SetLanguage(editor.LanguageNamed("json"))
		st.ed = &editor.State{
			Buffer:    buf,
			NoFolding: true,
			Label:     locales.BucketSettingsEditorLabel(sec.label()),
			Theme:     codeTheme(tkPeek(), ui.Untrack(readTheme)),
		}
		st.edText, st.edVer = st.draft, buf.Version()
	}

	// Keep editor theme & label synced with theme cross-fade and locale changes.
	type editorChrome struct {
		tok   tokens
		theme *ui.Theme
		label string
		lang  uint64
	}
	ui.WatchFunc(func() editorChrome {
		lang := a.langRev.Get()
		return editorChrome{
			tok:   readTok(),
			theme: readTheme(),
			label: locales.BucketSettingsEditorLabel(sec.label()),
			lang:  lang,
		}
	}, func(v, _ editorChrome) {
		st.ed.Theme = codeTheme(v.tok, v.theme)
		st.ed.Label = v.label
		st.ed.Refresh()
	}, func(x, y editorChrome) bool { return x == y })

	// Follow external draft updates (reload, template) while the editor is mounted.
	ui.Watch(a.dlgRev.Get, func(_, _ uint64) {
		if st.draft != st.edText {
			st.ed.Buffer.Reset(st.draft)
			st.edText, st.edVer = st.draft, st.ed.Buffer.Version()
			st.ed.Refresh()
		}
	})

	// Track user edits reactively via st.ed.Version() and sync back to st.draft.
	ui.Watch(st.ed.Version, func(v, _ uint64) {
		if v != st.edVer {
			st.draft = st.ed.Buffer.String()
			st.edText, st.edVer = st.draft, v
			st.msg = ""
			a.notifyDlg()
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
		editor.View(st.ed).Style(style.Grow(1), style.Width(style.Fill))
	})
}
