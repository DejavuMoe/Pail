package main

import (
	"context"
	"strings"
	"time"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// cannedChoices are the canned ACLs a user can pick, labelled in the language
// the app shows.
func cannedChoices() []choice {
	return []choice{
		{"private", locales.EditAclPrivate()},
		{"public-read", locales.EditAclPublicRead()},
		{"public-read-write", locales.EditAclPublicReadWrite()},
		{"authenticated-read", locales.EditAclAuthenticatedRead()},
		{"bucket-owner-full-control", locales.EditAclBucketOwnerFullControl()},
	}
}

const (
	groupAllUsers  = "http://acs.amazonaws.com/groups/global/AllUsers"
	groupAuthUsers = "http://acs.amazonaws.com/groups/global/AuthenticatedUsers"
	groupLogs      = "http://acs.amazonaws.com/groups/s3/LogDelivery"
)

// cannedOf names the canned ACL the grants amount to, or "" for custom grants.
func cannedOf(acl core.ACL) string {
	var all, auth []string
	other := 0
	owner := false
	for _, g := range acl.Grants {
		switch {
		case g.Type == "Group" && g.Grantee == groupAllUsers:
			all = append(all, g.Permission)
		case g.Type == "Group" && g.Grantee == groupAuthUsers:
			auth = append(auth, g.Permission)
		case g.Type == "CanonicalUser" && g.Grantee == acl.Owner && g.Permission == "FULL_CONTROL":
			owner = true
		default:
			other++
		}
	}
	if other > 0 || !owner {
		return ""
	}
	has := func(l []string, p string) bool {
		for _, x := range l {
			if x == p {
				return true
			}
		}
		return false
	}
	switch {
	case len(all) == 0 && len(auth) == 0:
		return "private"
	case len(auth) == 0 && len(all) == 1 && has(all, "READ"):
		return "public-read"
	case len(auth) == 0 && len(all) == 2 && has(all, "READ") && has(all, "WRITE"):
		return "public-read-write"
	case len(all) == 0 && len(auth) == 1 && has(auth, "READ"):
		return "authenticated-read"
	}
	return ""
}

func granteeLabel(g core.Grant, owner string) string {
	switch {
	case g.Type == "Group" && g.Grantee == groupAllUsers:
		return locales.EditAclEveryone()
	case g.Type == "Group" && g.Grantee == groupAuthUsers:
		return locales.EditAclAuthUsers()
	case g.Type == "Group" && g.Grantee == groupLogs:
		return locales.EditAclLogDelivery()
	case g.Type == "CanonicalUser" && g.Grantee == owner:
		return locales.EditAclOwner()
	case g.Type == "Group":
		return g.Grantee[strings.LastIndexByte(g.Grantee, '/')+1:]
	}
	return g.Grantee
}

func permissionLabel(p string) string {
	switch p {
	case "READ":
		return locales.EditAclRead()
	case "WRITE":
		return locales.EditAclWrite()
	case "READ_ACP":
		return locales.EditAclReadPermissions()
	case "WRITE_ACP":
		return locales.EditAclWritePermissions()
	case "FULL_CONTROL":
		return locales.EditAclFullControl()
	}
	return p
}

// aclTarget is what the permissions read asks: the one object that is chosen,
// in the folder the table shows. The zero target (nothing chosen, several, a
// folder, deleted items listed) reads nothing.
type aclTarget struct {
	scope Scope
	key   string
}

// aclAnswer is what the read brings: the ACL of key of scope.
type aclAnswer struct {
	target aclTarget
	acl    core.ACL
}

// aclData is what the Permissions tab shows: the permissions of key once ready,
// or why they could not be read (failed); until either they are on their way.
// key is "" while no single object is chosen.
type aclData struct {
	key      string
	ready    bool
	failed   bool
	acl      core.ACL
	err      string
	unsupp   bool // the bucket or provider has no ACLs
	canned   string
	applying bool
}

// aclSource is the target of the permissions read, read tracked.
func (a *app) aclSource() aclTarget {
	sc := a.scopeSig.Get()
	if a.deletedModeSig.Get() || len(a.selectedKeys()) != 1 {
		return aclTarget{}
	}
	ks := a.selectedKeys()
	if len(ks) != 1 || strings.HasSuffix(ks[0], "/") {
		return aclTarget{}
	}
	return aclTarget{scope: sc, key: ks[0]}
}

// aclForm is the Permissions tab of a single object. The read goes with the
// tab: it is made when the tab is built and ends, with any request on its
// way, when the tab goes.
type aclForm struct {
	st        *ui.Store[aclData]
	cannedSig *ui.Signal[string]
	read      viewRead[aclAnswer]
	live      bool
}

func (f *aclForm) s() *ui.Store[aclData] {
	if f.st == nil {
		f.st = ui.NewStore(aclData{})
	}
	return f.st
}

func (f *aclForm) update(fn func(d *aclData)) {
	f.s().Update(fn)
	if f.cannedSig != nil {
		f.cannedSig.Set(f.st.Peek().canned)
	}
}

func (f *aclForm) data() aclData { return f.s().Peek() }

// reset empties the tab, as when the folder is left.
func (f *aclForm) reset() { f.update(func(d *aclData) { *d = aclData{} }) }

// again reads the permissions anew, keeping what is on show until they land.
func (f *aclForm) again() {
	if !f.live || f.data().key == "" {
		return
	}
	f.read.refresh()
}

// mount makes the permissions read for the tab being built, and has the tab
// follow it: it starts over for each object chosen, at once, and takes the
// answer as it lands.
func (f *aclForm) mount(a *app) {
	f.cannedSig = ui.NewSignal(f.data().canned)
	r := viewAsync(a, 30*time.Second, a.aclSource, func(ctx context.Context, t aclTarget) (aclAnswer, error) {
		if t.key == "" {
			return aclAnswer{}, nil
		}
		acl, err := a.svc.ACL(ctx, t.scope, core.ObjectRef{Key: t.key})
		return aclAnswer{target: t, acl: acl}, err
	})
	f.read, f.live = r, true
	ui.OnCleanup(func() {
		f.live = false
		f.read = viewRead[aclAnswer]{}
		f.cannedSig = nil
	})
	ui.Watch(a.aclSource, func(t, _ aclTarget) {
		f.update(func(d *aclData) {
			*d = aclData{key: t.key}
		})
	})
	ui.WatchFunc(func() landed[aclAnswer] { return r.x.Get() }, func(l, _ landed[aclAnswer]) {
		cur := ui.Untrack(a.aclSource)
		if cur.key == "" || (l.err == nil && l.val.target != cur) {
			return // an answer for an object that is not the one chosen now
		}
		if l.err != nil {
			f.update(func(d *aclData) {
				d.ready, d.failed, d.unsupp = false, true, core.KindOf(l.err) == core.ErrUnsupported
				d.err = plainError(l.err, locales.EditAclReadWhat())
			})
			return
		}
		f.update(func(d *aclData) {
			d.ready, d.failed, d.acl, d.canned, d.err, d.unsupp = true, false, l.val.acl, cannedOf(l.val.acl), "", false
		})
	}, func(x, y landed[aclAnswer]) bool { return x.n == y.n })
}

// permissionsTab is the Permissions tab: owner, grants and the canned ACL.
func (a *app) permissionsTab() {
	f := &a.mg.acl
	f.mount(a)
	st := f.s()
	// shape is which of its three the tab shows: on its way, failed, or read.
	type shape struct{ ready, failed bool }
	sh := st.Select(func(d *aclData) shape { return shape{d.ready, d.failed} })
	ui.DynamicOn(sh.Get, func(k shape) {
		switch {
		case k.failed:
			ui.Show(st.Select(func(d *aclData) bool { return d.unsupp }), func() {
				emptyBound("shield", locales.EditAclDisabled, 200)
			}, func() {
				errorLine(st.Select(func(d *aclData) string { return d.err }).Get)
				retry := ghostButton(iconOf("refresh-cw"), locales.CommonRetry(), locales.CommonRetry(), false).Style(s.AlignSelf(s.Start))
				retry.Label(locales.CommonRetry)
				retry.Tooltip(locales.CommonRetry)
				retry.OnClick(func() {
					f.update(func(d *aclData) { d.failed = false })
					f.read.refresh()
				})
			})
		case !k.ready:
			loadingLine(locales.EditAclLoading)
		default:
			a.aclBody(f)
		}
	})
}

// aclBody is the permissions once read.
func (a *app) aclBody(f *aclForm) {
	st := f.s()
	owner := st.Select(func(d *aclData) string { return d.acl.Owner })
	custom := st.Select(func(d *aclData) bool { return cannedOf(d.acl) == "" })
	ui.Column().Style(s.Gap(16)).Children(func() {
		ui.Column().Style(s.Gap(8)).Children(func() {
			sectionTitle(locales.EditAclAccess).Style(s.FontSize(sizeBody))
			ui.Column().Key("field:canned").Style(s.Gap(4)).Children(func() {
				boundLabelHelp(locales.EditAclCannedHelp, func() ui.Element {
					return ui.Text(locales.EditAclCanned).Style(s.FontSize(sizeSecondary), s.FontWeight(500), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
				})
				box := selectBoxDetailFn(locales.EditAclCanned(), f.cannedSig, func() []choiceDetail {
					out := make([]choiceDetail, 0, 6)
					if custom.Get() {
						out = append(out, choiceDetail{Value: "", Label: locales.EditAclCustom()})
					}
					for _, c := range cannedChoices() {
						out = append(out, choiceDetail{Value: c.Value, Label: c.Label})
					}
					return out
				}, "", 0)
				box.Label(locales.EditAclCanned)
				box.OnChange(func() {
					canned := f.cannedSig.Peek()
					f.update(func(d *aclData) { d.canned = canned })
					a.chooseCanned(canned)
				})
			})
			ui.Show(func() bool { return st.Select(func(d *aclData) bool { return d.err != "" }).Get() }, func() {
				errorLine(st.Select(func(d *aclData) string { return d.err }).Get)
			})
		})
		ui.Column().Style(s.Gap(8)).Children(func() {
			sectionTitle(locales.EditAclGrants).Style(s.FontSize(sizeBody))
			kvRow(locales.EditAclOwner, owner.Get, true, kvCopy{locales.EditAclCopyOwnerId, locales.EditAclOwnerCopied})
			grants := st.Field(func(d *aclData) *[]core.Grant { return &d.acl.Grants })
			ui.Show(grants.Select(func(g *[]core.Grant) bool { return len(*g) == 0 }), func() {
				mutedText(locales.CommonNone)
			})
			ui.ForStore(grants, grantID, func(g *ui.Store[core.Grant]) {
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text(func() string { return granteeLabel(g.Get(), owner.Get()) }).Style(s.FontSize(sizeBody), s.TextColor(s.Palette.Text), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
					ui.Text(func() string { return permissionLabel(g.Get().Permission) }).Style(secondaryText, s.SingleLine(true), s.NoShrink(true))
				})
			})
		})
	})
}

// grantID tells grants apart: a grantee holds each permission once.
func grantID(g core.Grant) string { return g.Type + "|" + g.Grantee + "|" + g.Permission }

// chooseCanned applies a canned ACL. Making the object public asks first.
func (a *app) chooseCanned(canned string) {
	f := &a.mg.acl
	t := ui.Untrack(a.aclSource)
	if canned == "" || f.data().applying || t.key == "" {
		return
	}
	loc, key := t.scope, t.key
	apply := func() { a.applyCanned(loc, key, canned) }
	if canned == "public-read" || canned == "public-read-write" {
		msg := locales.EditAclPublicReadMsg()
		if canned == "public-read-write" {
			msg = locales.EditAclPublicRWMsg()
		}
		rows := append(a.scopeRows(loc), KV{locales.EditAclObject(), key})
		a.askConfirm(confirmState{title: locales.EditAclMakePublicTitle(), rows: rows, message: msg, action: locales.EditAclMakePublic(), run: apply})
		// Show what the ACL is until the user confirms.
		f.update(func(d *aclData) { d.canned = cannedOf(d.acl) })
		return
	}
	apply()
}

func (a *app) applyCanned(loc Scope, key, canned string) {
	f := &a.mg.acl
	f.update(func(d *aclData) { d.applying, d.err = true, "" })
	target := aclTarget{scope: loc, key: key}
	a.bg(func() func() {
		ctx, cancel := a.shortCtx()
		defer cancel()
		err := a.svc.SetACL(ctx, loc, core.ObjectRef{Key: key}, core.ACL{Canned: canned})
		var acl core.ACL
		var rerr error
		if err == nil {
			acl, rerr = a.svc.ACL(ctx, loc, core.ObjectRef{Key: key})
		}
		return func() {
			f.update(func(d *aclData) { d.applying = false })
			if ui.Untrack(a.aclSource) != target || !f.live {
				if err == nil {
					a.toast(locales.EditAclUpdated())
				}
				return // the tab is for another object now (or gone)
			}
			if err != nil {
				f.update(func(d *aclData) {
					d.err = plainError(err, locales.EditAclChangeWhat())
					d.canned = cannedOf(d.acl)
				})
				return
			}
			if rerr == nil {
				f.update(func(d *aclData) { d.acl, d.canned = acl, cannedOf(acl) })
			}
			a.toast(locales.EditAclUpdated())
		}
	})
}
