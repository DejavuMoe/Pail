package main

import (
	"context"
	"strings"
	"time"

	core "github.com/DejavuMoe/Pail/internal/app"
	"github.com/egoist/mygo/ui"
)

// headTimeout is how long one read of an object's details may take.
const headTimeout = 30 * time.Second

// objDetails is the answer of the details read: what the service said of the
// object key of scope.
type objDetails struct {
	scope Scope
	key   string
	info  core.ObjectInfo
}

// headTarget is what the details read asks: the one object that is chosen, in
// the folder the table shows. The zero target (nothing chosen, several, a
// folder, deleted items listed) reads nothing.
type headTarget struct {
	scope Scope
	key   string
}

// headView is what the inspector shows of the details read: how far it has got,
// and the answer for the object it was asked for.
type headView struct {
	phase loadPhase
	d     objDetails
	err   string
}

// headState is the details read of the inspector that is mounted. The read,
// like the inspector, goes when the pane is closed or a tool hides it, and
// with it any request still on its way.
type headState struct {
	read viewRead[objDetails]
	live bool // the inspector is mounted, so read is made
	st   *ui.Store[headView]
	// last is the details the inspector accepted last, for the object they are
	// of (UI thread): a read of that object that fails keeps them on show. It is
	// set where an answer is accepted, never by the request, so an answer that
	// was overtaken cannot put itself back.
	last *objDetails
}

func (h *headState) s() *ui.Store[headView] {
	if h.st == nil {
		h.st = ui.NewStore(headView{})
	}
	return h.st
}

// headSource is the target of the details read, read tracked.
func (a *app) headSource() headTarget {
	sc := a.scopeSig.Get()
	if a.deletedModeSig.Get() {
		return headTarget{}
	}
	ks := a.selectedKeys()
	if len(ks) != 1 || strings.HasSuffix(ks[0], "/") {
		return headTarget{}
	}
	return headTarget{scope: sc, key: ks[0]}
}

// headNow is the target as it stands.
func (a *app) headNow() headTarget { return ui.Untrack(a.headSource) }

// mountHead makes the details read for the inspector being built, and has the
// Headers and Tags forms follow its answers.
func (a *app) mountHead() {
	h := &a.mg.head
	h.last = nil
	fetch := func(ctx context.Context, t headTarget) (objDetails, error) {
		if t.key == "" {
			return objDetails{}, nil
		}
		info, err := a.svc.Head(ctx, t.scope, t.key, "")
		if err != nil {
			return objDetails{}, err
		}
		return objDetails{scope: t.scope, key: t.key, info: info}, nil
	}
	r := viewAsync(a, headTimeout, a.headSource, fetch)
	h.read, h.live = r, true
	st := h.s()
	ui.OnCleanup(func() {
		h.live = false
		h.last = nil
		h.read = viewRead[objDetails]{}
	})
	// The forms are built for the object the moment it is chosen, and take its
	// details as they land.
	ui.Watch(a.headSource, func(t, _ headTarget) {
		phase := loadNone
		if t.key != "" {
			phase = loadBusy
		}
		st.Update(func(v *headView) { *v = headView{phase: phase} })
		a.headCompat(t, phase, objDetails{}, "")
		a.headRetarget(t)
	})
	ui.WatchFunc(func() landed[objDetails] { return r.x.Get() }, func(l, _ landed[objDetails]) {
		a.headLanded(l.val, l.err)
	}, func(x, y landed[objDetails]) bool { return x.n == y.n })
}

// headCompat keeps the plain fields the view-less parts of the app read
// (a.head, a.headKey, a.headState: the idle test, the pathbar) as the read
// leaves them. Wave 3 deletes them.
func (a *app) headCompat(t headTarget, phase loadPhase, d objDetails, err string) {
	a.headKey, a.headState, a.headErr = t.key, phase, err
	if phase == loadReady {
		a.head = d.info
		a.headGen++
	} else if t.key == "" {
		a.head = core.ObjectInfo{}
	}
}

// headRetarget starts the forms over for the object now chosen, so that none
// shows (or saves) what belongs to the one before.
func (a *app) headRetarget(t headTarget) {
	a.mg.props.retarget(a, t)
	a.mg.tags.retarget(t)
}

// headLanded hands the details that landed to the forms of the object they
// describe; an answer for another object is not taken.
func (a *app) headLanded(d objDetails, err error) {
	t := a.headNow()
	if t.key == "" {
		return
	}
	if err != nil {
		// A read that fails keeps the details of the same object on show
		// (refreshHead), and tells of a failure only when there were none.
		p := a.mg.head.last
		if p == nil || p.scope != t.scope || p.key != t.key {
			a.mg.head.s().Update(func(v *headView) { *v = headView{phase: loadFailed, err: humanError(err)} })
			a.headCompat(t, loadFailed, objDetails{}, humanError(err))
			return
		}
		d = *p
	}
	if d.key != t.key || d.scope != t.scope {
		return
	}
	a.mg.head.last = &d
	a.mg.head.s().Update(func(v *headView) { *v = headView{phase: loadReady, d: d} })
	a.headCompat(t, loadReady, d, "")
	a.mg.props.fromHead(a, d)
	a.mg.tags.fromHead(d)
}

// headRetry reads the details again after a failure.
func (a *app) headRetry() {
	h := &a.mg.head
	if !h.live || a.headNow().key == "" {
		return
	}
	h.s().Update(func(v *headView) { *v = headView{phase: loadBusy} })
	h.read.refresh()
}

// resetHead drops what the forms and tabs of the object on show hold, as when
// the folder is left: the next object chosen starts them over.
func (a *app) resetHead() {
	a.mg.props.reset("")
	a.mg.tags.reset()
	a.mg.acl.reset()
	a.mg.vers.reset()
}

// ensureHead is what the shell asks when the choice moves. The details are read
// by the inspector's own read (mountHead), as its key changes.
func (a *app) ensureHead() {}

// headTouched is told that an operation in loc has ended which may have
// changed keys (and what lies under the folder keys among them; all: the whole
// of loc's folder). The details on show are read again only when they are
// those of one of these objects: an operation never reloads, and so never
// resets, the forms of another object chosen while it ran. Unsaved edits of
// the object itself are kept (refreshHead).
func (a *app) headTouched(loc Scope, all bool, keys ...string) {
	if a.headShows(loc, all, keys...) {
		a.refreshHead()
	}
}

// headShows reports whether the details on show are those of one of keys in
// loc (see headTouched).
func (a *app) headShows(loc Scope, all bool, keys ...string) bool {
	t := a.headNow()
	k := t.key
	if !a.mg.head.live || k == "" || loc.AccountID != t.scope.AccountID || loc.Bucket != t.scope.Bucket {
		return false
	}
	if all && strings.HasPrefix(k, loc.Prefix) {
		return true
	}
	for _, x := range keys {
		if x == k || strings.HasSuffix(x, "/") && strings.HasPrefix(k, x) {
			return true
		}
	}
	return false
}

// refreshHead reads the details on show again without starting the forms over:
// when they arrive, the Headers and Tags forms take them as their base and
// keep their edits on top. What has no edits (permissions, versions) loads
// again as after any other change of the object.
func (a *app) refreshHead() {
	h := &a.mg.head
	if !h.live || a.headNow().key == "" {
		return // nothing is read: the first key asks
	}
	h.read.refresh()
	a.mg.acl.again()
	a.mg.vers.again()
}
