package main

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// acctForm is the add/edit account dialog.
type acctForm struct {
	open    bool
	editing string // account ID, "" when adding
	hasSec  bool   // the edited account already has a stored secret
	missing bool   // the edited account lost its secret (vault reset): enter it again
	// noKeychain: saving failed because the system has no keychain.
	noKeychain bool
	// fromLink: the form was filled in from a setup link (setuplink.go);
	// linkKeys: the link carried keys.
	fromLink bool
	linkKeys bool

	provider   int // 0 AWS, 1 S3-compatible
	name       string
	endpoint   string
	region     string
	path       bool
	cdnURL     string // optional CDN base URL or template
	cdnBuckets string // comma-separated; empty = all buckets
	buckets    string // comma-separated "bucket" or "bucket/folder/"; empty = the service lists them
	creds      string // core.Cred*
	access     string
	secret     string
	session    string
	profile    string
	// local holds the profiles of the local AWS config/credentials files and
	// the AWS environment, read when the dialog opens; profilePick tracks the
	// select box (profile name or customProfile). regionEdited tracks whether
	// the user edited Region so switching to an AWS profile can clear the
	// untouched default us-east-1.
	local        core.AWSLocal
	profilePick  string
	regionEdited bool
	openGen      int

	advanced   bool
	roleARN    string
	externalID string
	roleName   string
	skipTLS    bool
	checksum   string
	reqPays    bool   // Requester Pays buckets
	proxyMode  string // core.Proxy*
	proxyURL   string // the account's own proxy

	tried   bool // Save was pressed: show every field error
	saving  bool
	saveErr string

	test    int // testIdle, testRunning, testOK, testFailed
	testMsg string
	testGen int
	testSig string // the settings the shown result is about (sig)
}

const (
	testIdle = iota
	testRunning
	testOK
	testFailed
)

const customProfile = "__custom__"

func (f *acctForm) busy() bool { return f.saving || f.test == testRunning }

func (f *acctForm) hasProfile(name string) bool {
	for _, p := range f.local.Profiles {
		if p.Name == name {
			return true
		}
	}
	return false
}

func (f *acctForm) syncProfilePick() {
	if len(f.local.Profiles) == 0 {
		f.profilePick = ""
		return
	}
	if f.profilePick == customProfile {
		return
	}
	if f.profile == "" {
		f.profilePick = ""
		return
	}
	if f.hasProfile(f.profile) {
		f.profilePick = f.profile
		return
	}
	f.profilePick = customProfile
}

// selectedProfileRegion is the region an account with the chosen profile or
// the default chain and no region of its own would use: AWS_REGION when set,
// else the profile's (for the default chain, AWS_PROFILE's or "default"); ""
// when neither sets one.
func (f *acctForm) selectedProfileRegion() string {
	switch f.creds {
	case core.CredProfile:
		return f.local.Region(strings.TrimSpace(f.profile))
	case core.CredDefault:
		return f.local.Region("")
	}
	return ""
}

func profileAuthLabel(auth string) string {
	switch auth {
	case core.ProfileAuthLogin:
		return locales.AcctProfileAuthLogin()
	case core.ProfileAuthSSO:
		return locales.AcctProfileAuthSso()
	case core.ProfileAuthStatic:
		return locales.AcctProfileAuthStatic()
	case core.ProfileAuthRole:
		return locales.AcctProfileAuthRole()
	case core.ProfileAuthProcess:
		return locales.AcctProfileAuthProcess()
	case core.ProfileAuthWebIdentity:
		return locales.AcctProfileAuthWebIdentity()
	default:
		return ""
	}
}

func (f *acctForm) profileChoices() []choiceDetail {
	opts := make([]choiceDetail, 0, len(f.local.Profiles)+1)
	for _, p := range f.local.Profiles {
		var parts []string
		if auth := profileAuthLabel(p.Auth); auth != "" {
			parts = append(parts, auth)
		}
		if p.Region != "" {
			parts = append(parts, p.Region)
		}
		opts = append(opts, choiceDetail{
			Value:     p.Name,
			Label:     p.Name,
			Secondary: strings.Join(parts, " · "),
		})
	}
	opts = append(opts, choiceDetail{Value: customProfile, Label: locales.AcctProfileOther()})
	return opts
}

func credChoices() []choice {
	return []choice{
		{core.CredStatic, locales.AcctCredAccessKeys()},
		{core.CredProfile, locales.AcctCredProfile()},
		{core.CredDefault, locales.AcctCredDefault()},
		{core.CredAnonymous, locales.AcctCredAnonymous()},
	}
}

func checksumChoices() []choice {
	return []choice{
		{"auto", locales.AcctChecksumAuto()},
		{"when_required", locales.AcctChecksumWhenRequired()},
		{"when_supported", locales.AcctChecksumWhenSupported()},
	}
}

// openAccountForm opens the dialog to add an account, or to edit the current
// one.
func (a *app) openAccountForm(edit bool) {
	f := &a.af
	gen := f.testGen + 1
	openGen := f.openGen + 1
	// Path-style addressing is what most S3-compatible services need, so a
	// new account starts with it on.
	*f = acctForm{open: true, creds: core.CredStatic, region: "us-east-1", checksum: "auto", path: true, testGen: gen, openGen: openGen}
	if edit {
		ac := a.account()
		if ac.ID == "" {
			a.setAfOpen(false)
			return
		}
		f.editing = ac.ID
		f.provider = 0
		if ac.Provider == core.ProviderS3 {
			f.provider = 1
		}
		f.name, f.endpoint, f.region, f.path = ac.Name, ac.Endpoint, ac.Region, ac.PathStyle
		f.regionEdited = true
		f.cdnURL, f.cdnBuckets = ac.CDNURL, strings.Join(ac.CDNBuckets, ", ")
		f.buckets = bucketsText(ac.Buckets)
		f.creds, f.access, f.profile = ac.Credentials, ac.AccessKeyID, ac.Profile
		f.hasSec = ac.Credentials == core.CredStatic && !ac.SecretMissing
		f.missing = ac.SecretMissing
		f.roleARN, f.externalID, f.roleName = ac.RoleARN, ac.ExternalID, ac.RoleSessionName
		f.skipTLS = ac.InsecureSkipVerify
		f.checksum = ac.ChecksumMode
		if f.checksum == "" {
			f.checksum = "auto"
		}
		f.reqPays, f.proxyMode, f.proxyURL = ac.RequesterPays, ac.ProxyMode, ac.ProxyURL
		f.advanced = f.roleARN != "" || f.skipTLS || f.checksum != "auto" || f.reqPays || f.proxyMode != core.ProxyGlobal
	}
	a.setAfOpen(true)
	if localAWS := a.localAWS; localAWS != nil {
		a.bg(func() func() {
			local, _ := localAWS()
			return func() {
				if !a.af.open || a.af.openGen != openGen {
					return
				}
				a.af.local = local
				a.af.syncProfilePick()
				a.notifyDlg()
			}
		})
	}
}

// proxyModeChoices are the proxy choices of an account.
func proxyModeChoices() []choice {
	return []choice{
		{core.ProxyGlobal, locales.AcctProxyGlobal()},
		{core.ProxyDirect, locales.AcctProxyDirect()},
		{core.ProxyCustom, locales.AcctProxyCustom()},
	}
}

// fieldErrors validates the form the way the service will, field by field.
func (f *acctForm) fieldErrors() map[string]string {
	e := map[string]string{}
	if strings.TrimSpace(f.name) == "" {
		e["name"] = locales.AcctErrName()
	}
	if f.provider == 1 {
		ep := strings.TrimSpace(f.endpoint)
		u, err := url.Parse(ep)
		switch {
		case ep == "":
			e["endpoint"] = locales.AcctErrEndpointEmpty()
		case err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https"):
			e["endpoint"] = locales.AcctErrEndpointScheme()
		}
	}
	switch f.creds {
	case core.CredStatic:
		if strings.TrimSpace(f.access) == "" {
			e["access"] = locales.AcctErrAccess()
		}
		if f.secret == "" && !(f.editing != "" && f.hasSec) {
			e["secret"] = locales.AcctErrSecret()
		}
		if f.secret == "" && f.session != "" {
			e["session"] = locales.AcctErrSession()
		}
	case core.CredProfile:
		if strings.TrimSpace(f.profile) == "" {
			e["profile"] = locales.AcctErrProfile()
		}
	}
	if f.proxyMode == core.ProxyCustom {
		u, err := url.Parse(strings.TrimSpace(f.proxyURL))
		switch {
		case err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5"):
			e["proxy"] = locales.AcctErrProxy()
		case u.User != nil:
			e["proxy"] = locales.AcctErrProxyUser()
		}
	}
	if _, err := core.NormalizeCDNURL(f.cdnURL); err != nil {
		e["cdn"] = cdnErrText(err)
	}
	if _, err := core.NormalizeCDNBuckets(splitList(f.cdnBuckets)); err != nil {
		e["cdnBuckets"] = strings.TrimPrefix(err.Error(), "CDN buckets: ")
	}
	if _, err := core.ParseAccountBuckets(splitEntries(f.buckets)); err != nil {
		e["buckets"] = strings.TrimPrefix(err.Error(), "buckets: ")
	}
	if r := strings.TrimSpace(f.roleARN); r != "" && !strings.HasPrefix(r, "arn:") {
		e["role"] = locales.AcctErrRole()
	}
	return e
}

// cdnErrText says the two CDN URL errors of the service in the language shown
// now; any other message stays as the service worded it.
func cdnErrText(err error) string {
	msg := err.Error()
	for _, known := range []struct {
		en  string
		say func() string
	}{
		{"CDN URL must be an http(s) URL without credentials, query or fragment", locales.AcctErrCDNURL},
		{"CDN URL template with {bucket} must also contain {key}", locales.AcctErrCDNTemplate},
	} {
		if msg == known.en {
			return known.say()
		}
	}
	return msg
}

// build turns the form into an account and, for access keys with a new
// secret, its secrets (nil keeps the stored ones).
func (f *acctForm) build() (core.Account, *core.Secrets) {
	ac := core.Account{
		ID: f.editing, Name: strings.TrimSpace(f.name), Provider: core.ProviderAWS,
		Region: strings.TrimSpace(f.region), Credentials: f.creds,
		RoleARN: strings.TrimSpace(f.roleARN), ExternalID: strings.TrimSpace(f.externalID),
		RoleSessionName: strings.TrimSpace(f.roleName), InsecureSkipVerify: f.skipTLS, ChecksumMode: f.checksum,
		RequesterPays: f.reqPays, ProxyMode: f.proxyMode,
		CDNURL: strings.TrimSpace(f.cdnURL), CDNBuckets: splitList(f.cdnBuckets),
	}
	// Both callers run fieldErrors first, which refuses entries that do not parse.
	ac.Buckets, _ = core.ParseAccountBuckets(splitEntries(f.buckets))
	if f.provider == 1 {
		ac.Provider = core.ProviderS3
		ac.Endpoint = strings.TrimSpace(f.endpoint)
		ac.PathStyle = f.path
	}
	if f.proxyMode == core.ProxyCustom {
		ac.ProxyURL = strings.TrimSpace(f.proxyURL)
	}
	switch f.creds {
	case core.CredStatic:
		ac.AccessKeyID = strings.TrimSpace(f.access)
	case core.CredProfile:
		ac.Profile = strings.TrimSpace(f.profile)
	}
	var sec *core.Secrets
	if f.creds == core.CredStatic && f.secret != "" {
		sec = &core.Secrets{SecretAccessKey: f.secret, SessionToken: strings.TrimSpace(f.session)}
	}
	return ac, sec
}

// splitList splits a comma, semicolon or whitespace separated list.
func splitList(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' })
}

// splitEntries splits a comma, semicolon or newline separated list whose
// entries may contain spaces, such as "data/my reports/".
func splitEntries(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == '\n' })
}

// bucketsText is the form's text of an account's named buckets.
func bucketsText(bs []core.AccountBucket) string {
	parts := make([]string, len(bs))
	for i, b := range bs {
		parts[i] = b.String()
	}
	return strings.Join(parts, ", ")
}

// sig is what the form would connect with, for telling whether a test result
// is still about it.
func (f *acctForm) sig() string {
	ac, sec := f.build()
	var s core.Secrets
	if sec != nil {
		s = *sec
	}
	return fmt.Sprintf("%+v|%+v", ac, s)
}

// testAccount checks the form's connection in the background.
func (a *app) testAccount() {
	f := &a.af
	if f.test == testRunning || f.saving {
		return
	}
	if errs := f.fieldErrors(); len(errs) > 0 {
		f.tried = true
		a.notifyDlg()
		return
	}
	ac, sec := f.build()
	f.testGen++
	gen := f.testGen
	f.test, f.testMsg, f.testSig = testRunning, "", f.sig()
	f.saveErr, f.noKeychain = "", false // the line under the form is the test's now
	a.notifyDlg()
	ctx, cancel := a.timeout(20 * time.Second)
	a.bg(func() func() {
		defer cancel()
		err := a.svc.TestAccount(ctx, ac, sec)
		return func() {
			if gen != a.af.testGen || !a.af.open {
				return
			}
			if err != nil {
				a.af.test, a.af.testMsg = testFailed, a.noteErr(err, "acct-test", func() {
					if a.af.open {
						a.testAccount()
					}
				})
				if cannotListBuckets(err) && strings.TrimSpace(a.af.buckets) == "" {
					a.af.testMsg += " " + locales.AcctTestDeniedHint()
				}
				a.notifyDlg()
				return
			}
			a.af.test, a.af.testMsg = testOK, ""
			a.notifyDlg()
		}
	})
}

// saveAccount stores the form's account.
func (a *app) saveAccount() {
	f := &a.af
	if f.saving {
		return
	}
	f.tried = true
	if len(f.fieldErrors()) > 0 {
		a.notifyDlg()
		return
	}
	ac, sec := f.build()
	editing := f.editing
	f.saving, f.saveErr = true, ""
	f.testGen++ // a running test no longer matters
	gen := f.testGen
	if f.test == testRunning {
		f.test = testIdle
	}
	a.notifyDlg()
	a.bg(func() func() {
		saved, err := a.svc.SaveAccount(ac, sec)
		return func() {
			current := a.af.open && a.af.testGen == gen
			if current {
				a.af.saving = false
			}
			if saved.ID == "" && err != nil {
				if !current {
					a.toast(humanError(err))
					return
				}
				a.af.saveErr = a.noteErr(err, "acct-save", func() {
					if a.af.open {
						a.saveAccount()
					}
				})
				a.af.noKeychain = errors.Is(err, core.ErrKeyringUnavailable)
				a.notifyDlg()
				return
			}
			if current {
				a.setAfOpen(false)
			}
			a.accounts = a.svc.Accounts()
			a.notifyNav()
			if err != nil { // saved, but cleaning up the old secret failed
				a.toast(humanError(err))
			} else if editing == "" {
				a.toast(locales.AcctAdded(saved.Name))
			} else {
				a.toast(locales.AcctSavedAccount(saved.Name))
			}
			if !current {
				return
			}
			if editing == "" || editing != a.accountID {
				a.selectAccount(saved.ID)
				return
			}
			// The current account changed: its client was rebuilt, reload.
			id := a.accountID
			a.accountID = ""
			a.selectAccount(id)
		}
	})
}

// askRemoveAccount opens the confirmation for the current account.
func (a *app) askRemoveAccount() {
	ac := a.account()
	if ac.ID == "" {
		return
	}
	where := ac.Region
	if where == "" && ac.Profile != "" {
		where = ac.Profile
	}
	if ac.Endpoint != "" {
		where = ac.Endpoint
	}
	a.confirm = confirmState{
		open: true, title: locales.AcctRemoveTitle(), danger: true, action: locales.CommonRemove(),
		rows:    []KV{{locales.CommonAccount(), ac.Name}, {locales.AcctWhere(), where}},
		message: locales.AcctRemoveMessage(),
		run: func() {
			a.bg(func() func() {
				err := a.svc.DeleteAccount(ac.ID)
				return func() {
					a.refreshAccounts()
					if err != nil {
						a.toast(humanError(err))
						return
					}
					a.toast(locales.AcctRemoved(ac.Name))
				}
			})
		},
	}
	a.setConfirmOpen(true)
}

// ---- view -----------------------------------------------------------------------------------

const acctDialogW = 480

func (a *app) accountDialog() {
	f := &a.af
	ui.Watch(a.afOpenSig.Get, func(on, _ bool) {
		if !on && f.test == testRunning {
			f.testGen++
			f.test = testIdle
		}
	})
	// A new account can start from a setup link instead: the entry sits at
	// the right of the title row, so it costs the form no height (at 960×600
	// the form already scrolls). The paste dialog opens over this one and, on
	// Continue, fills it in.
	extra := func() {
		ui.Show(func() bool {
			a.dlgRev.Get()
			return f.editing == "" && !f.fromLink
		}, func() {
			ui.Spacer()
			headerAction(icons.Get("link"), locales.AcctFromLinkButton()).OnClick(a.openPasteLink)
		})
	}
	dialogWHead(a.afOpenSig, func() string {
		a.dlgRev.Get()
		a.langRev.Get()
		if f.editing != "" {
			return locales.AcctTitleEdit()
		}
		return locales.AcctTitleAdd()
	}, extra, acctDialogW, func() {
		ui.Column().Style(style.Gap(8)).Children(func() {
			a.accountFields()
		})
	}, func() { a.accountFooter() })
}

func (a *app) accountFields() {
	f := &a.af
	providerSig := ui.NewSignal(f.provider)
	nameSig := ui.NewSignal(f.name)
	endpointSig := ui.NewSignal(f.endpoint)
	regionSig := ui.NewSignal(f.region)
	pathSig := ui.NewSignal(f.path)
	bucketsSig := ui.NewSignal(f.buckets)
	cdnURLSig := ui.NewSignal(f.cdnURL)
	cdnBucketsSig := ui.NewSignal(f.cdnBuckets)
	credsSig := ui.NewSignal(f.creds)
	accessSig := ui.NewSignal(f.access)
	secretSig := ui.NewSignal(f.secret)
	sessionSig := ui.NewSignal(f.session)
	profileSig := ui.NewSignal(f.profile)
	profilePickSig := ui.NewSignal(f.profilePick)
	advancedSig := ui.NewSignal(f.advanced)
	roleARNSig := ui.NewSignal(f.roleARN)
	externalIDSig := ui.NewSignal(f.externalID)
	roleNameSig := ui.NewSignal(f.roleName)
	checksumSig := ui.NewSignal(f.checksum)
	skipTLSSig := ui.NewSignal(f.skipTLS)
	reqPaysSig := ui.NewSignal(f.reqPays)
	proxyModeSig := ui.NewSignal(f.proxyMode)
	proxyURLSig := ui.NewSignal(f.proxyURL)

	ui.Watch(a.dlgRev.Get, func(_, _ uint64) {
		providerSig.Set(f.provider)
		nameSig.Set(f.name)
		endpointSig.Set(f.endpoint)
		regionSig.Set(f.region)
		pathSig.Set(f.path)
		bucketsSig.Set(f.buckets)
		cdnURLSig.Set(f.cdnURL)
		cdnBucketsSig.Set(f.cdnBuckets)
		credsSig.Set(f.creds)
		accessSig.Set(f.access)
		secretSig.Set(f.secret)
		sessionSig.Set(f.session)
		profileSig.Set(f.profile)
		profilePickSig.Set(f.profilePick)
		advancedSig.Set(f.advanced)
		roleARNSig.Set(f.roleARN)
		externalIDSig.Set(f.externalID)
		roleNameSig.Set(f.roleName)
		checksumSig.Set(f.checksum)
		skipTLSSig.Set(f.skipTLS)
		reqPaysSig.Set(f.reqPays)
		proxyModeSig.Set(f.proxyMode)
		proxyURLSig.Set(f.proxyURL)
	})

	errsMemo := ui.NewMemoFunc(func() map[string]string {
		a.dlgRev.Get()
		a.langRev.Get()
		if !f.tried {
			return nil
		}
		return f.fieldErrors()
	}, nil)
	errOf := func(key string) func() string {
		return func() string { return errsMemo.Get()[key] }
	}
	hasErr := func(key string) func() bool {
		return func() bool { return errsMemo.Get()[key] != "" }
	}

	ui.Show(func() bool {
		a.dlgRev.Get()
		return f.missing && credsSig.Get() == core.CredStatic
	}, func() {
		warnNotice(locales.AcctSecretMissing())
	})
	ui.Show(func() bool {
		a.dlgRev.Get()
		return f.fromLink
	}, func() {
		ui.Dynamic(func() {
			a.dlgRev.Get()
			a.langRev.Get()
			a.linkNotice()
		})
	})

	formFieldHelp(locales.AcctProvider(), locales.AcctProviderHelp(), "", func() {
		segmented(providerSig, locales.AcctProvider(), "AWS", locales.AcctS3Compatible()).OnChange(func() {
			f.provider = providerSig.Peek()
			f.test = testIdle
			a.notifyDlg()
		})
	})
	formField(locales.CommonName(), errOf("name"), func() {
		inputBox(nameSig, locales.CommonName(), locales.AcctNamePlaceholder(), inputOpts{
			invalidFn: hasErr("name"),
			focus:     !f.missing,
		}).OnChange(func() {
			f.name = nameSig.Peek()
			a.notifyDlg()
		})
	})
	ui.Show(func() bool { return providerSig.Get() == 1 }, func() {
		formFieldHelp(locales.AcctEndpoint(), locales.AcctEndpointHelp(), errOf("endpoint"), func() {
			inputBox(endpointSig, locales.AcctEndpoint(), "https://s3.example.com", inputOpts{
				invalidFn: hasErr("endpoint"),
				mono:      true,
			}).OnChange(func() {
				f.endpoint = endpointSig.Peek()
				a.notifyDlg()
			})
		})
	})
	regionPh := func() string {
		a.dlgRev.Get()
		a.langRev.Get()
		if credsSig.Get() == core.CredProfile || credsSig.Get() == core.CredDefault {
			if r := f.selectedProfileRegion(); r != "" {
				return locales.AcctRegionFromProfile(r)
			}
			return locales.AcctRegionDefault()
		}
		return "us-east-1"
	}
	formFieldHelp(locales.CommonRegion(), locales.AcctRegionHelp(), "", func() {
		in := inputBox(regionSig, locales.CommonRegion(), "", inputOpts{})
		in.Placeholder(regionPh)
		in.OnChange(func() {
			f.region = regionSig.Peek()
			f.regionEdited = true
			a.notifyDlg()
		})
	})
	ui.Show(func() bool { return providerSig.Get() == 1 }, func() {
		switchRowHelp(locales.AcctPathStyle(), locales.AcctPathStyleHelp(), pathSig).OnChange(func() {
			f.path = pathSig.Peek()
			a.notifyDlg()
		})
	})
	formFieldHelp(locales.AcctBuckets(), locales.AcctBucketsHelp(), errOf("buckets"), func() {
		inputBox(bucketsSig, locales.AcctBuckets(), locales.AcctBucketsAll(), inputOpts{
			invalidFn: hasErr("buckets"),
			mono:      true,
		}).OnChange(func() {
			f.buckets = bucketsSig.Peek()
			a.notifyDlg()
		})
	})
	formFieldHelp(locales.AcctCDNURL(), locales.AcctCDNURLHelp(), errOf("cdn"), func() {
		inputBox(cdnURLSig, locales.AcctCDNURL(), "https://cdn.example.com", inputOpts{
			invalidFn: hasErr("cdn"),
			mono:      true,
		}).OnChange(func() {
			f.cdnURL = cdnURLSig.Peek()
			a.notifyDlg()
		})
	})
	formFieldHelp(locales.AcctCDNBuckets(), locales.AcctCDNBucketsHelp(), errOf("cdnBuckets"), func() {
		inputBox(cdnBucketsSig, locales.AcctCDNBuckets(), locales.AcctAllBuckets(), inputOpts{
			invalidFn: hasErr("cdnBuckets"),
			mono:      true,
		}).OnChange(func() {
			f.cdnBuckets = cdnBucketsSig.Peek()
			a.notifyDlg()
		})
	})
	formFieldHelp(locales.AcctCredentials(), locales.AcctCredentialsHelp(), "", func() {
		selectBox(locales.AcctCredentials(), credsSig, credChoices(), 0).OnChange(func() {
			f.creds = credsSig.Peek()
			if !f.regionEdited {
				switch f.creds {
				case core.CredProfile, core.CredDefault:
					if f.region == "us-east-1" {
						f.region = ""
						regionSig.Set("")
					}
				default:
					if f.region == "" {
						f.region = "us-east-1"
						regionSig.Set("us-east-1")
					}
				}
			}
			a.notifyDlg()
		})
	})
	ui.Show(func() bool { return credsSig.Get() == core.CredStatic }, func() {
		formField(locales.AcctAccessKeyID(), errOf("access"), func() {
			inputBox(accessSig, locales.AcctAccessKeyID(), "AKIA…", inputOpts{
				invalidFn: hasErr("access"),
				mono:      true,
			}).OnChange(func() {
				f.access = accessSig.Peek()
				a.notifyDlg()
			})
		})
		ph := ""
		if f.editing != "" && f.hasSec {
			ph = locales.AcctKeepSecret()
		}
		formField(locales.AcctSecretKey(), errOf("secret"), func() {
			inputBox(secretSig, locales.AcctSecretKey(), ph, inputOpts{
				invalidFn: hasErr("secret"),
				password:  true,
				focus:     f.missing,
			}).OnChange(func() {
				f.secret = secretSig.Peek()
				a.notifyDlg()
			})
		})
		formFieldHelp(locales.AcctSessionToken(), locales.AcctSessionTokenHelp(), errOf("session"), func() {
			inputBox(sessionSig, locales.AcctSessionTokenLabel(), "", inputOpts{
				invalidFn: hasErr("session"),
				mono:      true,
			}).OnChange(func() {
				f.session = sessionSig.Peek()
				a.notifyDlg()
			})
		})
	})
	ui.Show(func() bool { return credsSig.Get() == core.CredProfile }, func() {
		formFieldHelp(locales.AcctProfile(), locales.AcctProfileHelp(), errOf("profile"), func() {
			ui.Show(func() bool {
				a.dlgRev.Get()
				return len(f.local.Profiles) > 0
			}, func() {
				selectBoxDetailFn(locales.AcctProfile(), profilePickSig, func() []choiceDetail {
					a.dlgRev.Get()
					a.langRev.Get()
					return f.profileChoices()
				}, locales.CommonChoose(), 0).OnChange(func() {
					f.profilePick = profilePickSig.Peek()
					if f.profilePick == customProfile {
						if f.hasProfile(f.profile) {
							f.profile = ""
							profileSig.Set("")
						}
					} else {
						f.profile = f.profilePick
						profileSig.Set(f.profile)
					}
					a.notifyDlg()
				})
				ui.Show(func() bool { return profilePickSig.Get() == customProfile }, func() {
					inputBox(profileSig, locales.AcctProfileCustom(), "default", inputOpts{
						invalidFn: hasErr("profile"),
						focus:     true,
					}).OnChange(func() {
						f.profile = profileSig.Peek()
						a.notifyDlg()
					})
				})
			}, func() {
				inputBox(profileSig, locales.AcctProfile(), "default", inputOpts{
					invalidFn: hasErr("profile"),
				}).OnChange(func() {
					f.profile = profileSig.Peek()
					a.notifyDlg()
				})
			})
		})
	})
	// Advanced disclosure.
	toggle := ui.ButtonBase().Key("advanced").Label(locales.AcctAdvanced()).Style(
		style.Height(24), style.Gap(4), style.Align(style.Center), style.AlignSelf(style.Start),
		style.Radius(RadiusControl), style.Padding(0, 6, 0, 2),
		style.Hover(style.Background(style.Palette.SurfaceHover)),
	)
	toggle.Children(func() {
		ui.Show(advancedSig, func() {
			ui.Icon(icons.Get("chevron-down")).Style(style.FontSize(14), style.TextColor(style.Palette.TextMuted))
		}, func() {
			ui.Icon(icons.Get("chevron-right")).Style(style.FontSize(14), style.TextColor(style.Palette.TextMuted))
		})
		ui.Text(locales.AcctAdvanced()).Style(style.FontSize(sizeSecondary), style.FontWeight(500), style.TextColor(style.Palette.TextMuted))
	})
	toggle.OnClick(func() {
		f.advanced = !f.advanced
		advancedSig.Set(f.advanced)
		a.notifyDlg()
	})
	ui.Show(advancedSig, func() {
		formFieldHelp(locales.AcctRoleARN(), locales.AcctRoleARNHelp(), errOf("role"), func() {
			inputBox(roleARNSig, locales.AcctRoleARN(), "arn:aws:iam::123456789012:role/…", inputOpts{
				invalidFn: hasErr("role"),
				mono:      true,
			}).OnChange(func() {
				f.roleARN = roleARNSig.Peek()
				a.notifyDlg()
			})
		})
		formFieldHelp(locales.AcctExternalID(), locales.AcctExternalIDHelp(), "", func() {
			inputBox(externalIDSig, locales.AcctExternalID(), "", inputOpts{mono: true}).OnChange(func() {
				f.externalID = externalIDSig.Peek()
				a.notifyDlg()
			})
		})
		formFieldHelp(locales.AcctSessionName(), locales.AcctSessionNameHelp(), "", func() {
			inputBox(roleNameSig, locales.AcctSessionName(), "Pail", inputOpts{}).OnChange(func() {
				f.roleName = roleNameSig.Peek()
				a.notifyDlg()
			})
		})
		formFieldHelp(locales.AcctChecksumMode(), locales.AcctChecksumModeHelp(), "", func() {
			selectBox(locales.AcctChecksumMode(), checksumSig, checksumChoices(), 0).OnChange(func() {
				f.checksum = checksumSig.Peek()
				a.notifyDlg()
			})
		})
		switchRowHelp(locales.AcctSkipTLS(), locales.AcctSkipTLSHelp(), skipTLSSig).OnChange(func() {
			f.skipTLS = skipTLSSig.Peek()
			a.notifyDlg()
		})
		switchRowHelp(locales.AcctRequesterPays(), locales.AcctRequesterPaysHelp(), reqPaysSig).OnChange(func() {
			f.reqPays = reqPaysSig.Peek()
			a.notifyDlg()
		})
		formFieldHelp(locales.AcctProxy(), locales.AcctProxyHelp(), errOf("proxy"), func() {
			selectBox(locales.AcctProxy(), proxyModeSig, proxyModeChoices(), 0).OnChange(func() {
				f.proxyMode = proxyModeSig.Peek()
				a.notifyDlg()
			})
			ui.Show(func() bool { return proxyModeSig.Get() == core.ProxyCustom }, func() {
				inputBox(proxyURLSig, locales.AcctProxyAddress(), "socks5://127.0.0.1:1080", inputOpts{
					invalidFn: hasErr("proxy"),
					mono:      true,
				}).OnChange(func() {
					f.proxyURL = proxyURLSig.Peek()
					a.notifyDlg()
				})
			})
		})
	})
}

func (a *app) accountFooter() {
	f := &a.af
	ui.Watch(a.dlgRev.Get, func(_, _ uint64) {
		if (f.test == testOK || f.test == testFailed) && f.sig() != f.testSig {
			f.test, f.testMsg = testIdle, "" // the fields changed: the result was about other settings
		}
	})
	ui.Dynamic(func() {
		a.dlgRev.Get()
		a.langRev.Get()
		testState := f.test
		if (testState == testOK || testState == testFailed) && f.sig() != f.testSig {
			testState = testIdle
		}
		// Result line: the test outcome, or a save error.
		switch {
		case f.saveErr != "":
			resultLine("circle-alert", style.Palette.Danger, f.saveErr)
		case testState == testRunning:
			loadingLine(locales.AcctTesting())
		case testState == testOK:
			resultLine("check", style.Palette.Success, locales.AcctConnected())
		case testState == testFailed:
			resultLine("circle-alert", style.Palette.Danger, f.testMsg)
		}
		if f.noKeychain && f.saveErr != "" {
			ghostButton(icons.Get("lock"), locales.AcctSetupVault(), locales.AcctSetupVaultTip(), false).
				Style(style.AlignSelf(style.Start), style.Margin(0, 0, 0, -8)).OnClick(func() {
				a.setAfOpen(false)
				a.openTool("settings")
				a.askBackend(1)
			})
		}
		ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
			secondaryButton(locales.AcctTestConnection(), f.busy()).OnClick(func() {
				a.testAccount()
			})
			ui.Spacer()
			secondaryButton(locales.CommonCancel(), false).OnClick(func() {
				a.setAfOpen(false)
			})
			primaryButton(locales.CommonSave(), f.busy()).OnClick(func() {
				a.saveAccount()
			})
		})
	})
}

// resultLine is an icon with a wrapping 12px message.
func resultLine(icon string, col style.Color, msg string) {
	ui.Row().Style(style.Gap(8), style.Align(style.Start)).Children(func() {
		ui.Icon(icons.Get(icon)).Style(style.FontSize(14), style.TextColor(col), style.NoShrink(true), style.Margin(1, 0, 1, 0))
		ui.Text(msg).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.Text), style.Grow(1), style.MinWidth(0))
	})
}
