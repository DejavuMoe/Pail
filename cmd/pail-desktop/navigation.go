package main

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
)

// refreshAccounts re-reads the saved accounts and keeps the selection valid.
func (a *app) refreshAccounts() {
	if acs := a.svc.Accounts(); !sameAccounts(acs, a.accountsSig.Peek()) {
		a.setAccounts(acs)
	}
	if a.account().ID == "" {
		a.selectAccount("")
		if len(a.accountsSig.Peek()) > 0 {
			a.selectAccount(a.accountsSig.Peek()[0].ID)
		}
	}
}

// selectAccount makes id the current account and loads its buckets.
func (a *app) selectAccount(id string) {
	if id == a.accountIDSig.Peek() && id != "" {
		return
	}
	a.openAccount(id)
}

// reloadAccount opens the current account anew: its settings changed, so its
// client was rebuilt and what was listed with the old one goes.
func (a *app) reloadAccount() { a.openAccount(a.accountIDSig.Peek()) }

// openAccount shows account id from its bucket list, which it loads again.
func (a *app) openAccount(id string) {
	a.setAccountID(id)
	a.setScope(Scope{AccountID: id})
	a.setNavSel("")
	a.setTool("")
	a.setBuckets(nil)
	a.setBucketsErr("")
	a.mg.del = deletedMode{} // deleted items are of a bucket of the account left
	a.deletedModeSig.Set(false)
	a.accountSwitched()
	a.clearListing()
	a.stopBuckets()
	a.setBucketsLoad(false)
	if id != "" {
		a.loadBuckets(true)
	}
}

// ---- buckets -------------------------------------------------------------------------

func (a *app) loadBuckets(openFirst bool) {
	id := a.accountIDSig.Peek()
	if id == "" {
		return
	}
	a.stopBuckets()
	gen := a.bucketsGen
	a.bucketsFix = fixRetry
	if a.account().SecretMissing { // nothing to connect with until the secret is entered
		a.bucketsFix = fixSecret
		a.setBucketsLoad(false)
		a.setBuckets(nil) // none of them can be opened without it
		a.setBucketsErr(locales.StateBucketsSecretMissing())
		return
	}
	// The buckets shown stay while they load again: an answer that brings the
	// same ones changes nothing on screen but the busy mark.
	a.setBucketsLoad(true)
	a.setBucketsErr("")
	// Of the app's context: closing the app ends it too.
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
	a.cancelBuckets = cancel
	began, acct := time.Now(), a.account()
	a.bg(func() func() {
		defer cancel()
		bs, err := a.svc.Buckets(ctx, id)
		took := time.Since(began)
		return func() {
			if gen != a.bucketsGen {
				return
			}
			a.cancelBuckets = nil
			a.setBucketsLoad(false)
			op := opEntry{what: tookBuckets, ran: true, d: took, account: id, accountName: acct.Name}
			if err != nil {
				msg := a.noteErr(err, "buckets", func() {
					if a.accountIDSig.Peek() == id {
						a.loadBuckets(openFirst)
					}
				})
				switch {
				case isLocked(err):
					a.bucketsFix = fixUnlock
				case cannotListBuckets(err) && len(acct.Buckets) == 0:
					a.bucketsFix = fixNameBuckets // the key may not list buckets: offer to name them
				}
				a.setBucketsErr(msg)
				op.state, op.err = opFailed, msg
				a.noteOp(op)
				return
			}
			if !sameBuckets(bs, a.bucketsSig.Peek()) {
				a.setBuckets(bs)
			}
			a.noteOp(op)
			if openFirst && len(bs) > 0 && a.scopeSig.Peek().Bucket == "" && a.toolSig.Peek() == "" {
				a.openBucket(bs[0].Name)
			}
		}
	})
}

// stopBuckets drops the bucket list request on its way, as the account is
// left or opened anew: the request is canceled and its answer not taken.
func (a *app) stopBuckets() {
	a.bucketsGen++
	if a.cancelBuckets != nil {
		a.cancelBuckets()
		a.cancelBuckets = nil
	}
}

func (a *app) clearListing() {
	if a.cancelList != nil {
		a.cancelList()
	}
	a.listGen++
	a.setRaw(nil, nil, false)
	a.srt = sortedCache{}
	a.rawGen++
	a.byKey = nil // what setRows compares against: the empty rows are installed anew
	a.setRows(nil, nil)
	a.rawSig.Set(rawShown{gen: a.rawGen})
	a.setLoading(false)
	a.setListErr("")
	a.rowsDirty = false
	a.selectAfter = ""
	a.selSet.Clear()
	a.cursor = -1
	a.resetHead()
}

// cannotListBuckets reports the refusal a key without s3:ListAllMyBuckets gets
// from ListBuckets. Other refusals (a wrong key, an expired token) carry their
// own codes, and naming buckets would not help them.
func cannotListBuckets(err error) bool {
	var oe *core.OpError
	return errors.As(err, &oe) && oe.Code == "AccessDenied"
}

// namedFolder is the folder the account names for a bucket (Account.Buckets):
// where the bucket opens. "" is the root, as for every bucket the service lists.
func (a *app) namedFolder(name string) string {
	for _, b := range a.account().Buckets {
		if b.Name == name {
			return b.Prefix
		}
	}
	return ""
}

// homeFolder is the top of what the window shows of the current bucket: the
// folder the account names for it while the scope is in or below that folder,
// else the bucket root. The key may not see above it, so the breadcrumb starts
// there and Up stops there.
func (a *app) homeFolder() string {
	if h := a.namedFolder(a.scopeSig.Peek().Bucket); h != "" && strings.HasPrefix(a.scopeSig.Peek().Prefix, h) {
		return h
	}
	return ""
}

// leaveBucket shows the current account with no bucket open, as after the
// open bucket was deleted.
func (a *app) leaveBucket() {
	a.setScope(Scope{AccountID: a.accountIDSig.Peek()})
	a.setNavSel("")
	a.setTool("")
	a.clearListing()
}

func (a *app) openBucket(name string) {
	a.setTool("")
	a.flatSig.Set(false)
	a.flatSig.Set(false)
	a.setNavSel("b:" + name)
	a.openScope(a.bucketRoot(name))
}

// openScope navigates to scope (a folder or the bucket root).
func (a *app) openScope(s Scope) {
	a.setScope(s)
	a.setSearch("")
	a.clearListing()
	a.listScope()
}

func (a *app) openPrefix(prefix string) {
	s := a.scopeSig.Peek()
	s.Prefix = prefix
	a.openScope(s)
}

// canGoUp reports whether there is a parent folder to go to: false at the
// bucket root, and at the folder the account names for the bucket.
func (a *app) canGoUp() bool { return a.scopeSig.Peek().Prefix != a.homeFolder() }

// up goes to the parent folder; false where canGoUp is false.
func (a *app) up() bool {
	if !a.canGoUp() {
		return false
	}
	parts := splitPrefix(a.scopeSig.Peek().Prefix)
	if len(parts) == 0 {
		return false
	}
	p := ""
	if parent := parts[:len(parts)-1]; len(parent) > 0 {
		p = strings.Join(parent, "/") + "/"
	}
	a.openPrefix(p)
	return true
}
