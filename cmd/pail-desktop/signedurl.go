package main

import (
	"strconv"
	"strings"
	"time"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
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

type signedForm struct {
	open    bool
	openSig *ui.Signal[bool]
	loc     Scope
	keys    []string
	method  int // index into signedMethods
	expiry  int // a preset, or expiryCustom
	amount  string
	unit    int // index into customUnits
	version string
	busy    bool
	err     string
	gen     int // which opening of the dialog a reply belongs to

	res     []signedURL // the answer; empty while the options show
	expires time.Time
	valid   time.Duration // how long the answer is valid
}

// ttl is the validity the options describe; 0 and a message when they are not
// valid (an empty custom amount is 0 without a message).
func (f *signedForm) ttl() (time.Duration, string) {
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
		if v := &a.mg.vers; v.key == keys[0] && len(v.sel) == 1 {
			for id := range v.sel {
				version = id
			}
		}
	}
	sig := ensureSig(&a.objOps.sg.openSig, false)
	a.objOps.sg = signedForm{open: true, openSig: sig, loc: a.scope, keys: keys, expiry: 1, unit: 1, version: version, gen: a.objOps.sg.gen + 1}
	sig.Set(true)
	a.notifyDlg()
}

// generateSigned signs every key with the chosen options.
func (a *app) generateSigned() {
	f := &a.objOps.sg
	ttl, _ := f.ttl()
	if !f.open || f.busy || ttl <= 0 || len(f.res) > 0 {
		return
	}
	method := signedMethods[f.method]
	ver := ""
	if method == "GET" && len(f.keys) == 1 {
		ver = strings.TrimSpace(f.version)
	}
	loc, keys, gen := f.loc, f.keys, f.gen
	f.busy, f.err = true, ""
	a.notifyDlg()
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
			if f.gen != gen { // the dialog was closed and opened again
				return
			}
			f.busy = false
			if !f.open {
				return
			}
			if err != nil {
				f.err = locales.SignedFailed(humanError(err))
				a.notifyDlg()
				return
			}
			f.res, f.expires, f.valid = out, time.Now().Add(ttl), ttl
			a.notifyDlg()
		}
	})
}

func (f *signedForm) urls() string {
	parts := make([]string, len(f.res))
	for i, r := range f.res {
		parts[i] = r.URL
	}
	return strings.Join(parts, "\n")
}

func (a *app) signedDialog() {
	f := &a.objOps.sg
	openSig := dlgOpenSig(f.open, &f.openSig)
	ui.Watch(openSig.Get, func(on, _ bool) { f.open = on })
	dialogW(openSig, func() string {
		a.langRev.Get()
		return locales.SignedTitle()
	}, 480, func() {
		methodSig := ui.NewSignal(f.method)
		expirySig := ui.NewSignal(f.expiry)
		amountSig := ui.NewSignal(f.amount)
		unitSig := ui.NewSignal(f.unit)
		versionSig := ui.NewSignal(f.version)
		ui.Watch(a.dlgRev.Get, func(_, _ uint64) {
			methodSig.Set(f.method)
			expirySig.Set(f.expiry)
			amountSig.Set(f.amount)
			unitSig.Set(f.unit)
			versionSig.Set(f.version)
		})
		ui.Dynamic(func() {
			a.dlgRev.Get()
			a.langRev.Get()
			ui.Column().Style(style.Gap(8)).Children(func() {
				fieldRow(locales.CommonAccount(), a.account().Name, false)
				fieldRow(locales.CommonBucket(), f.loc.Bucket, false)
				if len(f.keys) == 1 {
					fieldRow(locales.SignedObject(), f.keys[0], true)
				} else {
					fieldRow(locales.SignedObjects(), locales.CommonObjects(len(f.keys)), false)
				}
			})
		})
		ui.Show(func() bool {
			a.dlgRev.Get()
			return len(f.res) == 0
		}, func() {
			a.signedOptions(methodSig, expirySig, amountSig, unitSig, versionSig)
		}, func() {
			a.signedResult()
		})
	}, func() {
		ui.Dynamic(func() {
			a.dlgRev.Get()
			a.langRev.Get()
			if f.err != "" {
				errorLine(f.err)
			}
			ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
				if len(f.res) > 0 {
					if a.signedHasCDN() {
						ghostButton(icons.Get("globe"), locales.SignedCopyCdn(), locales.SignedCopyCdnTip(), false).OnClick(func() {
							a.copyCDNURLs()
						})
					} else {
						ghostButton(icons.Get("globe"), locales.SignedCopyPublic(), locales.SignedCopyPublicTip(), false).OnClick(func() {
							a.copyPublicURLs()
						})
					}
					ui.Spacer()
					secondaryButton(locales.CommonClose(), false).OnClick(func() {
						f.open = false
						openSig.Set(false)
						a.notifyDlg()
					})
					label := locales.CommonCopy()
					if len(f.res) > 1 {
						label = locales.SignedCopyAll()
					}
					primaryButton(label, false).OnClick(func() {
						a.copySecret(f.urls())
						if len(f.res) == 1 {
							a.toast(locales.SignedCopied())
						} else {
							a.toast(locales.SignedCopiedMany(len(f.res)))
						}
					})
					return
				}
				ui.Spacer()
				secondaryButton(locales.CommonCancel(), false).OnClick(func() {
					f.open = false
					openSig.Set(false)
					a.notifyDlg()
				})
				ttl, _ := f.ttl()
				primaryButton(locales.SignedGenerate(), f.busy || ttl <= 0).OnClick(func() {
					a.generateSigned()
				})
			})
		})
	})
}

func (a *app) signedOptions(methodSig, expirySig *ui.Signal[int], amountSig *ui.Signal[string], unitSig *ui.Signal[int], versionSig *ui.Signal[string]) {
	f := &a.objOps.sg
	formFieldHelp(locales.SignedMethod(), locales.SignedMethodHelp(), "", func() {
		segmented(methodSig, locales.SignedMethod(), signedMethods...).OnChange(func() {
			f.method = methodSig.Peek()
			f.err = ""
			a.notifyDlg()
		})
	})
	expErr := func() string {
		a.dlgRev.Get()
		a.langRev.Get()
		_, msg := f.ttl()
		return msg
	}
	formFieldHelp(locales.SignedValidFor(), locales.SignedExpiryHelp(), expErr, func() {
		labels := make([]string, 0, len(expiryPresets)+1)
		for _, p := range expiryPresets {
			labels = append(labels, p.label())
		}
		labels = append(labels, locales.SignedCustom())
		segmented(expirySig, locales.SignedValidFor(), labels...).OnChange(func() {
			f.expiry = expirySig.Peek()
			f.err = ""
			a.notifyDlg()
		})
		ui.Show(func() bool { return expirySig.Get() == expiryCustom }, func() {
			ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Margin(4, 0, 0, 0)).Children(func() {
				in := inputBox(amountSig, locales.SignedCustomExpiry(), locales.SignedAmount(), inputOpts{
					width:     96,
					mono:      true,
					invalidFn: func() bool { return expErr() != "" },
					focus:     true,
				})
				in.OnChange(func() {
					f.amount = amountSig.Peek()
					f.err = ""
					a.notifyDlg()
				})
				in.OnSubmit(func() {
					a.generateSigned()
				})
				segmented(unitSig, locales.SignedUnit(), locales.SignedUnitMinutes(), locales.SignedUnitHours(), locales.SignedUnitDays()).OnChange(func() {
					f.unit = unitSig.Peek()
					f.err = ""
					a.notifyDlg()
				})
			})
		})
	})
	ui.Show(func() bool {
		a.dlgRev.Get()
		return len(f.keys) == 1 && methodSig.Get() == 0
	}, func() {
		formFieldHelp(locales.SignedVersionIdOptional(), locales.SignedVersionHelp(), "", func() {
			in := inputBox(versionSig, locales.SignedVersionId(), locales.SignedLatestVersion(), inputOpts{mono: true})
			in.OnChange(func() {
				f.version = versionSig.Peek()
				f.err = ""
				a.notifyDlg()
			})
			in.OnSubmit(func() {
				a.generateSigned()
			})
		})
	})
}

// signedResult shows the URL read-only (a list for several objects) and until
// when it works.
func (a *app) signedResult() {
	f := &a.objOps.sg
	ui.Dynamic(func() {
		a.dlgRev.Get()
		a.langRev.Get()
		if len(f.res) == 0 {
			return
		}
		method := signedMethods[f.method]
		if len(f.res) == 1 {
			urlSig := ui.NewSignal(f.res[0].URL)
			in := ui.TextAreaBase(urlSig).ReadOnly(true)
			in.Key("signed-url").Label(locales.SignedTitle()).Style(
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
							iconButton(icons.Get("copy"), locales.SignedCopyUrlOf(baseName(res.Key))).OnClick(func() {
								a.copySecret(res.URL)
								a.toast(locales.SignedCopied())
							})
						})
					}
				})
			})
		}
		mutedText(locales.SignedSummary(method, formatTime(f.expires), humanTTL(f.valid)))
	})
}

// signedHasCDN is true when every object of the dialog has a CDN link.
func (a *app) signedHasCDN() bool {
	f := &a.objOps.sg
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
	f := &a.objOps.sg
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
	f := &a.objOps.sg
	urls := make([]string, len(f.res))
	for i, r := range f.res {
		urls[i] = a.svc.PublicURL(f.loc, r.Key)
	}
	a.copyText(strings.Join(urls, "\n"))
	a.toast(locales.SignedPublicCopied())
}
