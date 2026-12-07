package main

import (
	"strconv"
	"strings"
	"time"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The signed URL dialog: method, how long the URL stays valid, an optional
// version, then the URL (one per object for a multi-selection) to copy.

// maxSigned is the longest a signature can be valid (the S3 limit).
const maxSigned = 7 * 24 * time.Hour

var expiryPresets = []struct {
	label func() string
	d     time.Duration
}{
	{locales.SignedPreset15m, 15 * time.Minute}, {locales.SignedPreset1h, time.Hour}, {locales.SignedPreset1d, 24 * time.Hour},
	{locales.SignedPreset7d, maxSigned},
}

const expiryCustom = 4 // the segment after the presets

var (
	signedMethods = []string{"GET", "PUT"}
	customUnits   = []time.Duration{time.Minute, time.Hour, 24 * time.Hour}
)

type signedURL struct{ Key, URL string }

// signedData is the form of the dialog.
type signedData struct {
	loc     Scope
	keys    []string
	method  int // index into signedMethods
	expiry  int // a preset, or expiryCustom
	amount  string
	unit    int // index into customUnits
	version string
	busy    bool
	err     string

	res     []signedURL // the answer; empty while the options show
	expires time.Time
	valid   time.Duration // how long the answer is valid
}

// signedGate is what decides whether the dialog may generate.
type signedGate struct {
	expiry int
	amount string
	unit   int
	busy   bool
}

// ttl is the validity the options describe; 0 and a message when they are not
// valid (an empty custom amount is 0 without a message).
func (f signedData) ttl() (time.Duration, string) {
	if f.expiry < len(expiryPresets) {
		return expiryPresets[f.expiry].d, ""
	}
	s := strings.TrimSpace(f.amount)
	if s == "" {
		return 0, ""
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 0, locales.SignedEnterWhole()
	}
	if n > 10080*60 || time.Duration(n)*customUnits[f.unit] > maxSigned {
		return 0, locales.SignedAtMost()
	}
	return time.Duration(n) * customUnits[f.unit], ""
}

// humanTTL words a validity: "15 minutes", "1 hour", "7 days".
func humanTTL(d time.Duration) string {
	switch {
	case d%(24*time.Hour) == 0:
		return locales.SignedTtlDays(int(d / (24 * time.Hour)))
	case d%time.Hour == 0:
		return locales.SignedTtlHours(int(d / time.Hour))
	}
	return locales.SignedTtlMinutes(int(d / time.Minute))
}

// signedObjects are the selected keys that are objects, in table order.
func (a *app) signedObjects() []string {
	var out []string
	for _, k := range a.selectedKeys() {
		if !isFolderKey(k) {
			out = append(out, k)
		}
	}
	return out
}

// hasObjectSelection is asked every frame (the toolbar, the native menu): the
// summary says in O(1) whether an object, not only folders, is chosen.
func hasObjectSelection(a *app) bool { return a.browsing() && a.selSummary().files > 0 }

// openSigned opens the dialog for keys; version prefills the version field of
// a single object. Without one, the version chosen in the Versions tab is used.
func (a *app) openSigned(keys []string, version string) {
	if len(keys) == 0 || !a.browsing() {
		return
	}
	if version == "" && len(keys) == 1 {
		if id, ok := a.mg.vers.onlyChosen(keys[0]); ok {
			version = id
		}
	}
	a.objOps.sg.show(signedData{loc: a.scopeSig.Peek(), keys: keys, expiry: 1, unit: 1, version: version})
}

// generateSigned signs every key with the chosen options.
func (a *app) generateSigned() {
	d := &a.objOps.sg
	f := d.data()
	ttl, _ := f.ttl()
	if !d.isOpen() || f.busy || ttl <= 0 || len(f.res) > 0 {
		return
	}
	method := signedMethods[f.method]
	ver := ""
	if method == "GET" && len(f.keys) == 1 {
		ver = strings.TrimSpace(f.version)
	}
	loc, keys, formID := f.loc, f.keys, d.formID
	d.update(func(f *signedData) { f.busy, f.err = true, "" })
	a.bg(func() func() {
		ctx, cancel := a.timeout(30 * time.Second)
		defer cancel()
		var out []signedURL
		var err error
		for _, k := range keys {
			var u string
			if u, err = a.svc.PresignURL(ctx, loc, k, ver, method, ttl); err != nil {
				break
			}
			out = append(out, signedURL{k, u})
		}
		return func() {
			if !d.current(formID) { // the dialog was closed, or opened again
				return
			}
			if err != nil {
				d.update(func(f *signedData) { f.busy, f.err = false, locales.SignedFailed(humanError(err)) })
				return
			}
			d.update(func(f *signedData) {
				f.busy = false
				f.res, f.expires, f.valid = out, time.Now().Add(ttl), ttl
			})
		}
	})
}

func (f signedData) urls() string {
	parts := make([]string, len(f.res))
	for i, r := range f.res {
		parts[i] = r.URL
	}
	return strings.Join(parts, "\n")
}

func (a *app) signedDialog() {
	d := &a.objOps.sg
	d.init()
	hasRes := formSel(d, func(f *signedData) bool { return len(f.res) > 0 })
	dialogW(d.open, locales.SignedTitle, 480, func() {
		cur := d.data()
		methodSig := ui.NewSignal(cur.method)
		expirySig := ui.NewSignal(cur.expiry)
		amountSig := ui.NewSignal(cur.amount)
		unitSig := ui.NewSignal(cur.unit)
		versionSig := ui.NewSignal(cur.version)
		ui.Column().Style(style.Gap(8)).Children(func() {
			boundFieldRow(locales.CommonAccount, a.account().Name, false)
			boundFieldRow(locales.CommonBucket, cur.loc.Bucket, false)
			if len(cur.keys) == 1 {
				boundFieldRow(locales.SignedObject, cur.keys[0], true)
			} else {
				ui.Row().Style(style.Gap(12), style.Align(style.Center)).Children(func() {
					ui.Text(locales.SignedObjects).Style(secondaryText, style.Width(64), style.NoShrink(true))
					ui.Text(func() string { return locales.CommonObjects(len(cur.keys)) }).Style(style.FontSize(sizeBody), style.TextColor(style.Palette.Text), style.Grow(1), style.MinWidth(0), style.SingleLine(true))
				})
			}
		})
		ui.Show(func() bool { return !hasRes() }, func() {
			a.signedOptions(cur, methodSig, expirySig, amountSig, unitSig, versionSig)
		}, func() {
			a.signedResult()
		})
	}, func() {
		errOf := formSel(d, func(f *signedData) string { return f.err })
		ui.Show(func() bool { return errOf() != "" }, func() { errorLine(errOf) })
		ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
			ui.Show(hasRes, func() {
				res := d.data()
				if a.signedHasCDN() {
					g := ghostButton(icons.Get("globe"), locales.SignedCopyCdn(), locales.SignedCopyCdnTip(), false)
					g.Label(locales.SignedCopyCdn)
					g.Tooltip(locales.SignedCopyCdnTip)
					g.OnClick(func() { a.copyCDNURLs() })
				} else {
					g := ghostButton(icons.Get("globe"), locales.SignedCopyPublic(), locales.SignedCopyPublicTip(), false)
					g.Label(locales.SignedCopyPublic)
					g.Tooltip(locales.SignedCopyPublicTip)
					g.OnClick(func() { a.copyPublicURLs() })
				}
				ui.Spacer()
				closeBtn := secondaryButton(locales.CommonClose(), false)
				closeBtn.Label(locales.CommonClose)
				closeBtn.OnClick(func() { d.close() })
				label := func() string {
					if len(res.res) > 1 {
						return locales.SignedCopyAll()
					}
					return locales.CommonCopy()
				}
				cp := primaryButton(label(), false)
				cp.Label(label)
				cp.OnClick(func() {
					a.copySecret(res.urls())
					if len(res.res) == 1 {
						a.toast(locales.SignedCopied())
					} else {
						a.toast(locales.SignedCopiedMany(len(res.res)))
					}
				})
			}, func() {
				ui.Spacer()
				cancel := secondaryButton(locales.CommonCancel(), false)
				cancel.Label(locales.CommonCancel)
				cancel.OnClick(func() { d.close() })
				gate := formSel(d, func(f *signedData) signedGate { return signedGate{f.expiry, f.amount, f.unit, f.busy} })
				gen := primaryButton(locales.SignedGenerate(), false)
				gen.Label(locales.SignedGenerate)
				gen.Disabled(func() bool {
					g := gate()
					ttl, _ := signedData{expiry: g.expiry, amount: g.amount, unit: g.unit}.ttl()
					return g.busy || ttl <= 0
				}).OnClick(func() { a.generateSigned() })
			})
		})
	})
}

func (a *app) signedOptions(cur signedData, methodSig, expirySig *ui.Signal[int], amountSig *ui.Signal[string], unitSig *ui.Signal[int], versionSig *ui.Signal[string]) {
	d := &a.objOps.sg
	boundField(locales.SignedMethod, locales.SignedMethodHelp, nil, func() {
		segmented(methodSig, locales.SignedMethod(), signedMethods...).OnChange(func() {
			d.update(func(f *signedData) { f.method, f.err = methodSig.Peek(), "" })
		})
	})
	expGate := formSel(d, func(f *signedData) signedGate { return signedGate{f.expiry, f.amount, f.unit, false} })
	expErr := func() string {
		g := expGate()
		_, msg := signedData{expiry: g.expiry, amount: g.amount, unit: g.unit}.ttl()
		return msg
	}
	boundField(locales.SignedValidFor, locales.SignedExpiryHelp, expErr, func() {
		ui.DynamicOn(i18n.Locale, func(string) {
			labels := make([]string, 0, len(expiryPresets)+1)
			for _, p := range expiryPresets {
				labels = append(labels, p.label())
			}
			labels = append(labels, locales.SignedCustom())
			segmented(expirySig, locales.SignedValidFor(), labels...).OnChange(func() {
				d.update(func(f *signedData) { f.expiry, f.err = expirySig.Peek(), "" })
			})
		})
		ui.Show(func() bool { return expirySig.Get() == expiryCustom }, func() {
			ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Margin(4, 0, 0, 0)).Children(func() {
				in := inputBox(amountSig, locales.SignedCustomExpiry(), locales.SignedAmount(), inputOpts{
					width:     96,
					mono:      true,
					invalidFn: func() bool { return expErr() != "" },
					focus:     true,
				})
				in.Label(locales.SignedCustomExpiry)
				in.OnChange(func() {
					d.update(func(f *signedData) { f.amount, f.err = amountSig.Peek(), "" })
				})
				in.OnSubmit(func() {
					a.generateSigned()
				})
				ui.DynamicOn(i18n.Locale, func(string) {
					segmented(unitSig, locales.SignedUnit(), locales.SignedUnitMinutes(), locales.SignedUnitHours(), locales.SignedUnitDays()).OnChange(func() {
						d.update(func(f *signedData) { f.unit, f.err = unitSig.Peek(), "" })
					})
				})
			})
		})
	})
	ui.Show(func() bool { return len(cur.keys) == 1 && methodSig.Get() == 0 }, func() {
		boundField(locales.SignedVersionIdOptional, locales.SignedVersionHelp, nil, func() {
			in := inputBox(versionSig, locales.SignedVersionId(), locales.SignedLatestVersion(), inputOpts{mono: true})
			in.Label(locales.SignedVersionId)
			in.OnChange(func() {
				d.update(func(f *signedData) { f.version, f.err = versionSig.Peek(), "" })
			})
			in.OnSubmit(func() {
				a.generateSigned()
			})
		})
	})
}

// signedResult shows the URL read-only (a list for several objects) and until
// when it works. It is made as the answer lands, which does not change after.
func (a *app) signedResult() {
	f := a.objOps.sg.data()
	method := signedMethods[f.method]
	if len(f.res) == 1 {
		urlSig := ui.NewSignal(f.res[0].URL)
		in := ui.TextAreaBase(urlSig).ReadOnly(true)
		in.Key("signed-url").Label(locales.SignedTitle).Style(
			style.FontSize(sizeSecondary), style.Height(152), style.Padding(8, 10),
			style.Radius(RadiusControl), style.Background(style.Palette.Surface),
			style.BorderWidth(1), style.BorderColor(style.Palette.BorderStrong),
			style.TextColor(style.Palette.Text),
		)
		mono(in.Element)
	} else {
		rows := len(f.res)
		well(ui.ScrollView().Style(style.Height(float32(min(rows, 5))*44 + 8)).ScrollbarInsets(style.Pad(0, 2, 0, 0))).Children(func() {
			ui.Column().Style(style.Padding(4, scrollGutter+2, 4, 8)).Children(func() {
				for i, r := range f.res {
					res := r
					ui.Row().Key(i).Style(style.Height(44), style.Gap(8), style.Align(style.Center)).Children(func() {
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
							tipIfCut(ui.Text(res.Key).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.TextMuted), style.SingleLine(true)).TruncateStart(), res.Key)
							mono(ui.Text(res.URL).Style(style.FontSize(sizeLabel), style.TextColor(style.Palette.Text), style.SingleLine(true)))
						})
						boundIconButton("copy", func() string { return locales.SignedCopyUrlOf(baseName(res.Key)) }).OnClick(func() {
							a.copySecret(res.URL)
							a.toast(locales.SignedCopied())
						})
					})
				}
			})
		})
	}
	mutedText(func() string { return locales.SignedSummary(method, formatTime(f.expires), humanTTL(f.valid)) })
}

// signedHasCDN is true when every object of the dialog has a CDN link.
func (a *app) signedHasCDN() bool {
	f := a.objOps.sg.data()
	for _, r := range f.res {
		if a.svc.CDNURL(f.loc, r.Key) == "" {
			return false
		}
	}
	return len(f.res) > 0
}

// copySecret puts presigned URLs on the clipboard marked confidential, so
// clipboard histories and other devices do not keep them: they grant access
// until they expire.
func (a *app) copySecret(s string) {
	if a.writeSecret != nil && a.writeSecret(s) == nil {
		return
	}
	a.copyText(s)
}

// copyCDNURLs copies the CDN addresses of the objects.
func (a *app) copyCDNURLs() {
	f := a.objOps.sg.data()
	urls := make([]string, len(f.res))
	for i, r := range f.res {
		urls[i] = a.svc.CDNURL(f.loc, r.Key)
	}
	a.copyText(strings.Join(urls, "\n"))
	if len(urls) == 1 {
		a.toast(locales.SignedCdnCopied())
	} else {
		a.toast(locales.SignedCdnCopiedMany(len(urls)))
	}
}

// copyPublicURLs copies the addresses the objects have when they are public.
func (a *app) copyPublicURLs() {
	f := a.objOps.sg.data()
	urls := make([]string, len(f.res))
	for i, r := range f.res {
		urls[i] = a.svc.PublicURL(f.loc, r.Key)
	}
	a.copyText(strings.Join(urls, "\n"))
	a.toast(locales.SignedPublicCopied())
}
