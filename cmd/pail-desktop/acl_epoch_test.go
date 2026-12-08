package main

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/DejavuMoe/Pail/internal/s3test"
)

// aclGate holds responses to ACL reads after the server made them: what a
// slow answer carries is the ACL from when the server answered, not from when
// it arrives. The nth read (1-based) in holds is held until its channel closes;
// its taken channel closes once it is held.
type aclGate struct {
	mu    sync.Mutex
	gets  int
	puts  int
	holds map[int]*aclHold
}

type aclHold struct {
	taken   chan struct{}
	release chan struct{}
	once    sync.Once
}

func newAclHold() *aclHold {
	return &aclHold{taken: make(chan struct{}), release: make(chan struct{})}
}

func (h *aclHold) free() { h.once.Do(func() { close(h.release) }) }

func (g *aclGate) count() (gets, puts int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.gets, g.puts
}

func (g *aclGate) fault(r *http.Request) *s3test.Fault {
	if !strings.Contains(r.URL.RawQuery, "acl") {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	switch r.Method {
	case http.MethodPut:
		g.puts++
	case http.MethodGet:
		g.gets++
		if hold := g.holds[g.gets]; hold != nil {
			return &s3test.Fault{AfterHandle: func() {
				close(hold.taken)
				<-hold.release
			}}
		}
	}
	return nil
}

// install puts the gate on the server and has the test free what it holds.
func (g *aclGate) install(h *harness) {
	h.t.Helper()
	h.env.Srv.Inject(g.fault)
	h.t.Cleanup(func() {
		h.env.Srv.Inject(nil)
		for _, hold := range g.holds {
			hold.free() // a failure does not leave the server waiting
		}
	})
}

// A read of the permissions that began before a change of the ACL landed may
// answer with the ACL from before it: its answer is not taken, and the tab
// reads again (aclForm.ep). The old ACL is captured by the server before the
// change, and its response is delayed until after; the read that follows is
// held too, and the tab shows the saved ACL while it is on its way.
func TestACLReadOvertakenByAChangeIsReadAgain(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.mustClick("manifest.json")
	h.mustClick("Permissions")
	f := &h.a.mg.acl
	h.waitFor("acl loaded", func() bool { return f.data().phase == loadReady })
	if f.data().canned != "private" {
		t.Fatalf("the object starts as %q, want private", f.data().canned)
	}

	stale, refresh := newAclHold(), newAclHold()
	// GET 1 is the tab's read (private when the server makes it), GET 2 the
	// change's own read, GET 3 the tab's read again.
	g := &aclGate{holds: map[int]*aclHold{1: stale, 3: refresh}}
	g.install(h)

	f.again()
	h.waitFor("the stale answer is held", func() bool {
		select {
		case <-stale.taken:
			return true
		default:
			return false
		}
	})
	sc := h.a.scopeSig.Peek()
	target := aclTarget{scope: sc, key: "manifest.json"}
	h.a.applyCanned(sc, "manifest.json", "public-read")
	h.waitFor("the change landed", func() bool {
		gets, puts := g.count()
		return gets == 2 && puts == 1 && !f.saving(target) && f.data().canned == "public-read"
	})
	if !f.ep.stale() {
		t.Fatal("the read on its way is not fenced by the change")
	}

	// The stale answer arrives; the tab reads again, and that read is held.
	// Whatever the tab shows meanwhile is the saved ACL, never the old one.
	flashed := ""
	watch := func() {
		if d := f.data(); d.phase != loadReady || d.canned != "public-read" || !hasGroupGrant(d.acl, groupAllUsers, "READ") {
			flashed = fmt.Sprintf("%q (phase %d)", d.canned, d.phase)
		}
	}
	stale.free()
	h.waitFor("the tab's read again is held", func() bool {
		watch()
		select {
		case <-refresh.taken:
			return true
		default:
			return false
		}
	})
	h.turn()
	watch()
	if flashed != "" {
		t.Fatalf("the tab showed %q while the stale answer landed and the refresh was pending", flashed)
	}
	if gets, _ := g.count(); gets != 3 {
		t.Fatalf("%d reads of the ACL; want the tab's, the change's and the tab's again", gets)
	}

	refresh.free()
	h.settle()
	watch()
	if flashed != "" {
		t.Fatalf("the tab showed %q after the refresh", flashed)
	}
	if d := f.data(); d.phase != loadReady || d.canned != "public-read" {
		t.Fatalf("after the change: %+v", d)
	}
}

// A save that is still on its way when the Permissions tab is left and made
// again keeps the tab busy, and a second save of the object that lands first
// is not overwritten by the first one's older answer.
func TestACLSaveOnItsWaySurvivesRemountAndNewerSaveWins(t *testing.T) {
	t.Parallel()
	h := newHarness(t, "light")
	h.mustClick("manifest.json")
	h.mustClick("Permissions")
	f := &h.a.mg.acl
	h.waitFor("acl loaded", func() bool { return f.data().phase == loadReady })

	// The first save's own read of the ACL (GET 1) is held: its answer is the
	// ACL it saved, and it arrives last.
	older := newAclHold()
	g := &aclGate{holds: map[int]*aclHold{1: older}}
	g.install(h)

	sc := h.a.scopeSig.Peek()
	target := aclTarget{scope: sc, key: "manifest.json"}
	h.a.applyCanned(sc, "manifest.json", "authenticated-read")
	h.waitFor("the first save's answer is held", func() bool {
		select {
		case <-older.taken:
			return true
		default:
			return false
		}
	})
	if !f.saving(target) {
		t.Fatal("the save on its way is not recorded")
	}

	// Leave the tab and make it again.
	for _, tab := range []string{"Overview", "Permissions"} {
		h.tt.Frame()
		if err := h.tt.Click(tab); err != nil {
			t.Fatalf("click %q: %v", tab, err)
		}
		h.turn()
	}
	if !f.live {
		t.Fatal("the tab was not made again")
	}
	h.waitFor("the tab reads again", func() bool { return f.data().phase == loadReady })
	if !f.saving(target) {
		t.Fatal("the tab made again forgot that its save is on its way")
	}
	// A choice made now is refused: the save is not done.
	h.a.chooseCanned("public-read")
	if _, puts := g.count(); puts != 1 || h.a.confirmOpenSig.Peek() {
		t.Fatalf("a second save began while the first was on its way: %d puts", puts)
	}

	// A second save, begun as it would be by a confirmation asked for earlier,
	// lands first.
	h.a.applyCanned(sc, "manifest.json", "public-read")
	h.waitFor("the newer save landed", func() bool {
		_, puts := g.count()
		return puts == 2 && f.data().canned == "public-read" && hasGroupGrant(f.data().acl, groupAllUsers, "READ")
	})
	if !f.saving(target) {
		t.Fatal("the tab is idle while the older save is still on its way")
	}

	// The older answer lands now: it must not put its ACL on the tab.
	older.free()
	h.waitFor("the older save landed", func() bool { return !f.saving(target) })
	h.settle()
	d := f.data()
	if d.phase != loadReady || d.canned != "public-read" || !hasGroupGrant(d.acl, groupAllUsers, "READ") || hasGroupGrant(d.acl, groupAuthUsers, "READ") {
		t.Fatalf("the older save overwrote the newer: %+v", d)
	}
	if acl := h.aclOf(bkt, "manifest.json"); cannedOf(acl) != "public-read" {
		t.Fatalf("the object is %q, want public-read", cannedOf(acl))
	}
}
