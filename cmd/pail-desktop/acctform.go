package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// acctForm is the add/edit account dialog: afOpenSig says whether it shows,
// and the form itself is the store, one acctState per opening.
type acctForm struct {
	form *formStore[acctState]
}

// st is the dialog's form store (made on first use).
func (f *acctForm) st() *formStore[acctState] {
	if f.form == nil {
		f.form = newForm(acctState{})
	}
	return f.form
}

// now is the form as it stands; update edits it. Both are for handlers and
// background answers: a view reads the store through Select.
func (f *acctForm) now() acctState             { return f.st().Peek() }
func (f *acctForm) update(fn func(*acctState)) { f.st().Update(fn) }

// acctState is one opening of the account dialog.
type acctState struct {
	id      int    // which opening: an answer that carries another is not for this form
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
	// the AWS environment, read while the dialog is open; profilePick tracks
	// the select box (profile name or customProfile). regionEdited tracks
	// whether the user edited Region so switching to an AWS profile can clear
	// the untouched default us-east-1.
	local        core.AWSLocal
	profilePick  string
	regionEdited bool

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
	testSig string       // the settings the shown result is about (sig)
	req     *testRequest // the test being run or last run; nil: none (a save cancels it)
}

// testRequest is one press of Test connection: what to connect with. The
// dialog's test read is keyed on its address, so each press is a new read and
// a save (req nil) cancels the one running.
type testRequest struct {
	ac  core.Account
	sec *core.Secrets
}

// testAnswer is what a test read lands: the request it answers and how it went.
type testAnswer struct {
	req *testRequest
	err error
}

// localAnswer is what the profile read lands: the form it was read for.
type localAnswer struct {
	id    int
	local core.AWSLocal
}

func (f acctState) busy() bool { return f.saving || f.test == testRunning }

const (
	testIdle = iota
	testRunning
	testOK
	testFailed
)

const customProfile = "__custom__"

func (f acctState) hasProfile(name string) bool {
	for _, p := range f.local.Profiles {
		if p.Name == name {
			return true
		}
	}
	return false
}

func (f *acctState) syncProfilePick() {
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
func (f acctState) selectedProfileRegion() string {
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

func (f acctState) profileChoices() []choiceDetail {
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
// one. The profiles of the local AWS files are read by the open dialog itself.
func (a *app) openAccountForm(edit bool) {
	// Path-style addressing is what most S3-compatible services need, so a
	// new account starts with it on.
	f := acctState{id: nextFormID(), creds: core.CredStatic, region: "us-east-1", checksum: "auto", path: true}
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
	a.af.st().Set(f)
	a.setAfOpen(true)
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
func (f acctState) fieldErrors() map[string]string {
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
func (f acctState) build() (core.Account, *core.Secrets) {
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
func (f acctState) sig() string {
	ac, sec := f.build()
	var s core.Secrets
	if sec != nil {
		s = *sec
	}
	return fmt.Sprintf("%+v|%+v", ac, s)
}

// testAccount checks the form's connection: the open dialog runs the read
// (accountBody) once the form holds a request, and acctTested applies it.
func (a *app) testAccount() {
	st := a.af.st()
	f := st.Peek()
	if f.test == testRunning || f.saving {
		return
	}
	if len(f.fieldErrors()) > 0 {
		st.Update(func(s *acctState) { s.tried = true })
		return
	}
	ac, sec := f.build()
	req := &testRequest{ac: ac, sec: sec}
	sig := f.sig()
	st.Update(func(s *acctState) {
		s.req = req
		s.test, s.testMsg, s.testSig = testRunning, "", sig
		s.saveErr, s.noKeychain = "", false // the line under the form is the test's now
	})
}

// acctTested applies a test read's answer to the form it was started for. One
// for a request the form has since dropped (a save, another press, a change of
// the provider) is ignored.
func (a *app) acctTested(ans *testAnswer) {
	st := a.af.st()
	if ans == nil || !a.afOpenSig.Peek() {
		return
	}
	if cur := st.Peek(); cur.req != ans.req || cur.test != testRunning {
		return
	}
	if ans.err != nil {
		buckets, id := st.Peek().buckets, st.Peek().id
		// The retry belongs to this form: a form opened since is not tested.
		msg := a.noteErr(ans.err, "acct-test", func() {
			if a.afOpenSig.Peek() && st.Peek().id == id {
				a.testAccount()
			}
		})
		if cannotListBuckets(ans.err) && strings.TrimSpace(buckets) == "" {
			msg += " " + locales.AcctTestDeniedHint()
		}
		st.Update(func(s *acctState) { s.test, s.testMsg = testFailed, msg })
		return
	}
	st.Update(func(s *acctState) { s.test, s.testMsg = testOK, "" })
}

// saveAccount stores the form's account.
func (a *app) saveAccount() {
	st := a.af.st()
	f := st.Peek()
	if f.saving {
		return
	}
	st.Update(func(s *acctState) { s.tried = true })
	if len(f.fieldErrors()) > 0 {
		return
	}
	ac, sec := f.build()
	editing, id := f.editing, f.id
	st.Update(func(s *acctState) {
		s.saving, s.saveErr = true, ""
		s.req = nil // a running test no longer matters
		if s.test == testRunning {
			s.test = testIdle
		}
	})
	a.bg(func() func() {
		saved, err := a.svc.SaveAccount(ac, sec)
		return func() {
			sameForm := st.Peek().id == id
			current := a.afOpenSig.Peek() && sameForm
			if sameForm {
				st.Update(func(s *acctState) { s.saving = false })
			}
			if saved.ID == "" && err != nil {
				if !current {
					a.toast(humanError(err))
					return
				}
				// The retry belongs to the form that was saved: a form opened since is
				// not submitted by an unlock.
				msg := a.noteErr(err, "acct-save", func() {
					if a.afOpenSig.Peek() && st.Peek().id == id {
						a.saveAccount()
					}
				})
				keychain := errors.Is(err, core.ErrKeyringUnavailable)
				st.Update(func(s *acctState) { s.saveErr, s.noKeychain = msg, keychain })
				return
			}
			if current {
				a.setAfOpen(false)
			}
			a.setAccounts(a.svc.Accounts())
			if err != nil { // saved, but cleaning up the old secret failed
				a.toast(humanError(err))
			} else if editing == "" {
				a.toast(locales.AcctAdded(saved.Name))
			} else {
				a.toast(locales.AcctSavedAccount(saved.Name))
			}
			if editing != "" && editing == a.accountIDSig.Peek() {
				a.reloadAccount() // the current account changed: its client was rebuilt
				return
			}
			if current {
				a.selectAccount(saved.ID)
			}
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
	a.askConfirm(confirmState{
		title: locales.AcctRemoveTitle(), danger: true, action: locales.CommonRemove(),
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
	})
}

// ---- view -----------------------------------------------------------------------------------

const acctDialogW = 480

func (a *app) accountDialog() {
	st := a.af.st()
	editing := st.Select(func(f *acctState) string { return f.editing })
	fromLink := st.Select(func(f *acctState) bool { return f.fromLink })
	// A new account can start from a setup link instead: the entry sits at
	// the right of the title row, so it costs the form no height (at 960×600
	// the form already scrolls). The paste dialog opens over this one and, on
	// Continue, fills it in.
	extra := func() {
		ui.Show(func() bool { return editing.Get() == "" && !fromLink.Get() }, func() {
			ui.Spacer()
			headerAction(icons.Get("link"), locales.AcctFromLinkButton()).OnClick(a.openPasteLink)
		})
	}
	dialogWHead(a.afOpenSig, func() string {
		if editing.Get() != "" {
			return locales.AcctTitleEdit()
		}
		return locales.AcctTitleAdd()
	}, extra, acctDialogW, func() {
		a.accountReads(st)
		ui.Column().Style(style.Gap(8)).Children(func() {
			a.accountFields(st)
		})
	}, func() { a.accountFooter(st) })
}

// accountReads are the two reads the open dialog owns: the profiles of the
// local AWS files (one per opening of the form) and the connection test (one
// per press of Test connection). Both end when the dialog closes, and a test
// the form drops is canceled.
func (a *app) accountReads(st *formStore[acctState]) {
	if localAWS := a.localAWS; localAWS != nil {
		id := st.Select(func(f *acctState) int { return f.id })
		read := viewAsync(a, time.Minute, id.Get, func(ctx context.Context, id int) (*localAnswer, error) {
			local, _ := localAWS()
			// The files are read whatever the context says: an answer
			// that comes after the deadline is not taken.
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return &localAnswer{id: id, local: local}, nil
		})
		ui.Watch(func() *localAnswer {
			v, _ := read.value()
			return v
		}, func(ans, _ *localAnswer) {
			if ans == nil || st.Peek().id != ans.id {
				return
			}
			st.Update(func(f *acctState) {
				f.local = ans.local
				f.syncProfilePick()
			})
		})
	}
	req := st.Select(func(f *acctState) *testRequest { return f.req })
	test := viewAsync(a, 20*time.Second, req.Get, func(ctx context.Context, r *testRequest) (*testAnswer, error) {
		if r == nil {
			return nil, nil
		}
		return &testAnswer{req: r, err: a.svc.TestAccount(ctx, r.ac, r.sec)}, nil
	})
	ui.Watch(func() *testAnswer {
		v, err := test.value()
		if v == nil && err != nil { // the read itself failed: the form hears of it
			return &testAnswer{req: req.Peek(), err: err}
		}
		return v
	}, func(ans, _ *testAnswer) { a.acctTested(ans) })
}

func (a *app) accountFields(st *formStore[acctState]) {
	providerSig := storeSig(st, func(f *acctState) *int { return &f.provider })
	nameSig := storeSig(st, func(f *acctState) *string { return &f.name })
	endpointSig := storeSig(st, func(f *acctState) *string { return &f.endpoint })
	regionSig := storeSig(st, func(f *acctState) *string { return &f.region })
	pathSig := storeSig(st, func(f *acctState) *bool { return &f.path })
	bucketsSig := storeSig(st, func(f *acctState) *string { return &f.buckets })
	cdnURLSig := storeSig(st, func(f *acctState) *string { return &f.cdnURL })
	cdnBucketsSig := storeSig(st, func(f *acctState) *string { return &f.cdnBuckets })
	credsSig := storeSig(st, func(f *acctState) *string { return &f.creds })
	accessSig := storeSig(st, func(f *acctState) *string { return &f.access })
	secretSig := storeSig(st, func(f *acctState) *string { return &f.secret })
	sessionSig := storeSig(st, func(f *acctState) *string { return &f.session })
	profileSig := storeSig(st, func(f *acctState) *string { return &f.profile })
	profilePickSig := storeSig(st, func(f *acctState) *string { return &f.profilePick })
	advancedSig := storeSig(st, func(f *acctState) *bool { return &f.advanced })
	roleARNSig := storeSig(st, func(f *acctState) *string { return &f.roleARN })
	externalIDSig := storeSig(st, func(f *acctState) *string { return &f.externalID })
	roleNameSig := storeSig(st, func(f *acctState) *string { return &f.roleName })
	checksumSig := storeSig(st, func(f *acctState) *string { return &f.checksum })
	skipTLSSig := storeSig(st, func(f *acctState) *bool { return &f.skipTLS })
	reqPaysSig := storeSig(st, func(f *acctState) *bool { return &f.reqPays })
	proxyModeSig := storeSig(st, func(f *acctState) *string { return &f.proxyMode })
	proxyURLSig := storeSig(st, func(f *acctState) *string { return &f.proxyURL })

	errsMemo := st.SelectFunc(func(f *acctState) map[string]string {
		if !f.tried {
			return nil
		}
		return f.fieldErrors()
	}, maps.Equal)
	errOf := func(key string) func() string {
		return func() string { return errsMemo.Get()[key] }
	}
	hasErr := func(key string) func() bool {
		return func() bool { return errsMemo.Get()[key] != "" }
	}
	missing := st.Select(func(f *acctState) bool { return f.missing })
	fromLink := st.Select(func(f *acctState) bool { return f.fromLink })
	keepSecret := st.Select(func(f *acctState) bool { return f.editing != "" && f.hasSec })
	hasProfiles := st.Select(func(f *acctState) bool { return len(f.local.Profiles) > 0 })
	profileChoices := st.SelectFunc(func(f *acctState) []choiceDetail { return f.profileChoices() }, slices.Equal[[]choiceDetail])
	notice := st.Select(func(f *acctState) string { return linkNoticeText(*f) })
	regionPh := st.Select(func(f *acctState) string {
		if f.creds == core.CredProfile || f.creds == core.CredDefault {
			if r := f.selectedProfileRegion(); r != "" {
				return locales.AcctRegionFromProfile(r)
			}
			return locales.AcctRegionDefault()
		}
		return "us-east-1"
	})
	first := st.Peek() // what takes the keyboard when the dialog opens

	ui.Show(func() bool { return missing.Get() && credsSig.Get() == core.CredStatic }, func() {
		warnNotice(locales.AcctSecretMissing())
	})
	ui.Show(fromLink, func() {
		warnNotice(notice)
	})

	formFieldHelp(locales.AcctProvider(), locales.AcctProviderHelp(), "", func() {
		segmented(providerSig, locales.AcctProvider(), lit("AWS"), locales.AcctS3Compatible).OnChange(
			storeSet(st, providerSig, func(f *acctState) *int { return &f.provider }, func(f *acctState) { f.test = testIdle }))
	})
	formField(locales.CommonName(), errOf("name"), func() {
		inputBox(nameSig, locales.CommonName(), locales.AcctNamePlaceholder(), inputOpts{
			invalidFn: hasErr("name"),
			focus:     !first.missing,
		}).OnChange(storeSet(st, nameSig, func(f *acctState) *string { return &f.name }, nil))
	})
	ui.Show(func() bool { return providerSig.Get() == 1 }, func() {
		formFieldHelp(locales.AcctEndpoint(), locales.AcctEndpointHelp(), errOf("endpoint"), func() {
			inputBox(endpointSig, locales.AcctEndpoint(), "https://s3.example.com", inputOpts{
				invalidFn: hasErr("endpoint"),
				mono:      true,
			}).Keyboard(ui.KeyboardASCII).OnChange(storeSet(st, endpointSig, func(f *acctState) *string { return &f.endpoint }, nil))
		})
	})
	formFieldHelp(locales.CommonRegion(), locales.AcctRegionHelp(), "", func() {
		in := inputBox(regionSig, locales.CommonRegion(), "", inputOpts{}).Keyboard(ui.KeyboardASCII)
		in.Placeholder(regionPh.Get)
		in.OnChange(storeSet(st, regionSig, func(f *acctState) *string { return &f.region }, func(f *acctState) { f.regionEdited = true }))
	})
	ui.Show(func() bool { return providerSig.Get() == 1 }, func() {
		switchRowHelp(locales.AcctPathStyle(), locales.AcctPathStyleHelp(), pathSig).OnChange(
			storeSet(st, pathSig, func(f *acctState) *bool { return &f.path }, nil))
	})
	formFieldHelp(locales.AcctBuckets(), locales.AcctBucketsHelp(), errOf("buckets"), func() {
		inputBox(bucketsSig, locales.AcctBuckets(), locales.AcctBucketsAll(), inputOpts{
			invalidFn: hasErr("buckets"),
			mono:      true,
		}).Keyboard(ui.KeyboardASCII).OnChange(storeSet(st, bucketsSig, func(f *acctState) *string { return &f.buckets }, nil))
	})
	formFieldHelp(locales.AcctCDNURL(), locales.AcctCDNURLHelp(), errOf("cdn"), func() {
		inputBox(cdnURLSig, locales.AcctCDNURL(), "https://cdn.example.com", inputOpts{
			invalidFn: hasErr("cdn"),
			mono:      true,
		}).Keyboard(ui.KeyboardASCII).OnChange(storeSet(st, cdnURLSig, func(f *acctState) *string { return &f.cdnURL }, nil))
	})
	formFieldHelp(locales.AcctCDNBuckets(), locales.AcctCDNBucketsHelp(), errOf("cdnBuckets"), func() {
		inputBox(cdnBucketsSig, locales.AcctCDNBuckets(), locales.AcctAllBuckets(), inputOpts{
			invalidFn: hasErr("cdnBuckets"),
			mono:      true,
		}).Keyboard(ui.KeyboardASCII).OnChange(storeSet(st, cdnBucketsSig, func(f *acctState) *string { return &f.cdnBuckets }, nil))
	})
	formFieldHelp(locales.AcctCredentials(), locales.AcctCredentialsHelp(), "", func() {
		selectBox(locales.AcctCredentials(), credsSig, credChoices(), 0).OnChange(
			storeSet(st, credsSig, func(f *acctState) *string { return &f.creds }, func(f *acctState) {
				if f.regionEdited {
					return
				}
				switch f.creds {
				case core.CredProfile, core.CredDefault:
					if f.region == "us-east-1" {
						f.region = ""
					}
				default:
					if f.region == "" {
						f.region = "us-east-1"
					}
				}
			}))
	})
	ui.Show(func() bool { return credsSig.Get() == core.CredStatic }, func() {
		formField(locales.AcctAccessKeyID(), errOf("access"), func() {
			inputBox(accessSig, locales.AcctAccessKeyID(), "AKIA…", inputOpts{
				invalidFn: hasErr("access"),
				mono:      true,
			}).Keyboard(ui.KeyboardASCII).OnChange(storeSet(st, accessSig, func(f *acctState) *string { return &f.access }, nil))
		})
		formField(locales.AcctSecretKey(), errOf("secret"), func() {
			in := inputBox(secretSig, locales.AcctSecretKey(), "", inputOpts{
				invalidFn: hasErr("secret"),
				password:  true,
				focus:     first.missing,
			})
			in.Placeholder(func() string {
				if keepSecret.Get() {
					return locales.AcctKeepSecret()
				}
				return ""
			})
			in.OnChange(storeSet(st, secretSig, func(f *acctState) *string { return &f.secret }, nil))
		})
		formFieldHelp(locales.AcctSessionToken(), locales.AcctSessionTokenHelp(), errOf("session"), func() {
			inputBox(sessionSig, locales.AcctSessionTokenLabel(), "", inputOpts{
				invalidFn: hasErr("session"),
				mono:      true,
			}).Keyboard(ui.KeyboardASCII).OnChange(storeSet(st, sessionSig, func(f *acctState) *string { return &f.session }, nil))
		})
	})
	ui.Show(func() bool { return credsSig.Get() == core.CredProfile }, func() {
		formFieldHelp(locales.AcctProfile(), locales.AcctProfileHelp(), errOf("profile"), func() {
			ui.Show(hasProfiles, func() {
				selectBoxDetailFn(locales.AcctProfile(), profilePickSig, profileChoices.Get, locales.CommonChoose(), 0).OnChange(
					storeSet(st, profilePickSig, func(f *acctState) *string { return &f.profilePick }, func(f *acctState) {
						if f.profilePick == customProfile {
							if f.hasProfile(f.profile) {
								f.profile = ""
							}
						} else {
							f.profile = f.profilePick
						}
					}))
				ui.Show(func() bool { return profilePickSig.Get() == customProfile }, func() {
					inputBox(profileSig, locales.AcctProfileCustom(), "default", inputOpts{
						invalidFn: hasErr("profile"),
						focus:     true,
					}).Keyboard(ui.KeyboardASCII).OnChange(storeSet(st, profileSig, func(f *acctState) *string { return &f.profile }, nil))
				})
			}, func() {
				inputBox(profileSig, locales.AcctProfile(), "default", inputOpts{
					invalidFn: hasErr("profile"),
				}).Keyboard(ui.KeyboardASCII).OnChange(storeSet(st, profileSig, func(f *acctState) *string { return &f.profile }, nil))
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
		st.Update(func(f *acctState) { f.advanced = !f.advanced })
	})
	ui.Show(advancedSig, func() {
		formFieldHelp(locales.AcctRoleARN(), locales.AcctRoleARNHelp(), errOf("role"), func() {
			inputBox(roleARNSig, locales.AcctRoleARN(), "arn:aws:iam::123456789012:role/…", inputOpts{
				invalidFn: hasErr("role"),
				mono:      true,
			}).Keyboard(ui.KeyboardASCII).OnChange(storeSet(st, roleARNSig, func(f *acctState) *string { return &f.roleARN }, nil))
		})
		formFieldHelp(locales.AcctExternalID(), locales.AcctExternalIDHelp(), "", func() {
			inputBox(externalIDSig, locales.AcctExternalID(), "", inputOpts{mono: true}).Keyboard(ui.KeyboardASCII).OnChange(
				storeSet(st, externalIDSig, func(f *acctState) *string { return &f.externalID }, nil))
		})
		formFieldHelp(locales.AcctSessionName(), locales.AcctSessionNameHelp(), "", func() {
			inputBox(roleNameSig, locales.AcctSessionName(), "Pail", inputOpts{}).Keyboard(ui.KeyboardASCII).OnChange(
				storeSet(st, roleNameSig, func(f *acctState) *string { return &f.roleName }, nil))
		})
		formFieldHelp(locales.AcctChecksumMode(), locales.AcctChecksumModeHelp(), "", func() {
			selectBox(locales.AcctChecksumMode(), checksumSig, checksumChoices(), 0).OnChange(
				storeSet(st, checksumSig, func(f *acctState) *string { return &f.checksum }, nil))
		})
		switchRowHelp(locales.AcctSkipTLS(), locales.AcctSkipTLSHelp(), skipTLSSig).OnChange(
			storeSet(st, skipTLSSig, func(f *acctState) *bool { return &f.skipTLS }, nil))
		switchRowHelp(locales.AcctRequesterPays(), locales.AcctRequesterPaysHelp(), reqPaysSig).OnChange(
			storeSet(st, reqPaysSig, func(f *acctState) *bool { return &f.reqPays }, nil))
		formFieldHelp(locales.AcctProxy(), locales.AcctProxyHelp(), errOf("proxy"), func() {
			selectBox(locales.AcctProxy(), proxyModeSig, proxyModeChoices(), 0).OnChange(
				storeSet(st, proxyModeSig, func(f *acctState) *string { return &f.proxyMode }, nil))
			ui.Show(func() bool { return proxyModeSig.Get() == core.ProxyCustom }, func() {
				inputBox(proxyURLSig, locales.AcctProxyAddress(), "socks5://127.0.0.1:1080", inputOpts{
					invalidFn: hasErr("proxy"),
					mono:      true,
				}).Keyboard(ui.KeyboardASCII).OnChange(storeSet(st, proxyURLSig, func(f *acctState) *string { return &f.proxyURL }, nil))
			})
		})
	})
}

// acctLine is what the line above the buttons shows: a save error, or the
// outcome of the test (a result that is about other settings than the form's
// now is not shown).
type acctLine int

const (
	lineNone acctLine = iota
	lineSaveErr
	lineTesting
	lineConnected
	lineTestFailed
)

func (f acctState) line() acctLine {
	test := f.test
	if (test == testOK || test == testFailed) && f.sig() != f.testSig {
		test = testIdle
	}
	switch {
	case f.saveErr != "":
		return lineSaveErr
	case test == testRunning:
		return lineTesting
	case test == testOK:
		return lineConnected
	case test == testFailed:
		return lineTestFailed
	}
	return lineNone
}

func (a *app) accountFooter(st *formStore[acctState]) {
	line := st.Select(func(f *acctState) acctLine { return f.line() })
	saveErr := st.Select(func(f *acctState) string { return f.saveErr })
	testMsg := st.Select(func(f *acctState) string { return f.testMsg })
	noKeychain := st.Select(func(f *acctState) bool { return f.noKeychain && f.saveErr != "" })
	busy := st.Select(func(f *acctState) bool { return f.busy() })
	// Result line: the test outcome, or a save error.
	ui.Dynamic(func() {
		switch line.Get() {
		case lineSaveErr:
			resultLineBound("circle-alert", style.Palette.Danger, saveErr.Get)
		case lineTesting:
			loadingLine(locales.AcctTesting())
		case lineConnected:
			resultLine("check", style.Palette.Success, locales.AcctConnected())
		case lineTestFailed:
			resultLineBound("circle-alert", style.Palette.Danger, testMsg.Get)
		}
	})
	ui.Show(noKeychain, func() {
		ghostButton(icons.Get("lock"), locales.AcctSetupVault(), locales.AcctSetupVaultTip(), false).
			Style(style.AlignSelf(style.Start), style.Margin(0, 0, 0, -8)).OnClick(func() {
			a.setAfOpen(false)
			a.openTool("settings")
			a.askBackend(1)
		})
	})
	ui.Row().Style(style.Gap(8), style.Align(style.Center)).Children(func() {
		secondaryButton(locales.AcctTestConnection(), false).Disabled(busy.Get).OnClick(func() {
			a.testAccount()
		})
		ui.Spacer()
		secondaryButton(locales.CommonCancel(), false).OnClick(func() {
			a.setAfOpen(false)
		})
		primaryButton(locales.CommonSave(), false).Disabled(busy.Get).OnClick(func() {
			a.saveAccount()
		})
	})
}

// resultLine is an icon with a wrapping 12px message.
func resultLine(icon string, col style.Color, msg string) {
	resultLineBound(icon, col, func() string { return msg })
}

// resultLineBound is resultLine whose message is bound.
func resultLineBound(icon string, col style.Color, msg func() string) {
	ui.Row().Style(style.Gap(8), style.Align(style.Start)).Children(func() {
		ui.Icon(icons.Get(icon)).Style(style.FontSize(14), style.TextColor(col), style.NoShrink(true), style.Margin(1, 0, 1, 0))
		ui.Text(msg).Style(style.FontSize(sizeSecondary), style.TextColor(style.Palette.Text), style.Grow(1), style.MinWidth(0))
	})
}
