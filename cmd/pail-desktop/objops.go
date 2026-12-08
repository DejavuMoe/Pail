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

// objOpsState holds the state of the object-operation features: the storage class and
// encryption dialogs, the bucket copy / move dialog, the signed URL dialog and
// the flat listing. It is the one field the app struct carries for them.
type objOpsState struct {
	rw dlgForm[rewriteData]
	bc dlgForm[bucketCopyData]
	sg dlgForm[signedData]
	ar dlgForm[archiveData]
}

// objOpsModalOpen reports whether one of these dialogs holds the keyboard.
func (a *app) objOpsModalOpen() bool {
	m := &a.objOps
	return m.rw.isOpen() || m.bc.isOpen() || m.sg.isOpen() || m.ar.isOpen()
}

// objOpsDialogs draws the object-operation dialogs.
func (a *app) objOpsDialogs() {
	a.rewriteDialog()
	a.bucketCopyDialog()
	a.signedDialog()
	a.archiveDialog()
}

// ---- scope counts ------------------------------------------------------------------------------

// countPhase is where the count of a destructive dialog stands: the delete
// and empty confirmations, and the scope counts of the object operations
// (estState). The empty dialog waits for its count before it can be sent, and
// its sending is a phase of the count, not a flag beside it: it cannot be
// sending while it still counts, and while it sends it shows the count it had.
type countPhase uint8

const (
	countPending    countPhase = iota // "Counting…": the count is on its way
	countReady                        // est holds the count
	countFailed                       // the count failed: "Count unavailable"
	countReadyBusy                    // countReady, and the confirmed action is on its way
	countFailedBusy                   // countFailed, and the confirmed action is on its way
)

// counting reports whether the count is still on its way.
func (p countPhase) counting() bool { return p == countPending }

// busy reports whether the confirmed action is on its way.
func (p countPhase) busy() bool { return p == countReadyBusy || p == countFailedBusy }

// counted is the count the phase shows: a busy phase shows the one it had,
// and goes back to it once the action has its answer.
func (p countPhase) counted() countPhase {
	switch p {
	case countReadyBusy:
		return countReady
	case countFailedBusy:
		return countFailed
	}
	return p
}

// send is the phase as the confirmed action starts; ok is false while the
// count is on its way or an action already is.
func (p countPhase) send() (next countPhase, ok bool) {
	switch p {
	case countReady:
		return countReadyBusy, true
	case countFailed:
		return countFailedBusy, true
	}
	return p, false
}

// landCount is the phase once a count lands on p: ready or failed, and still
// busy when the confirmed action was on its way.
func landCount(p countPhase, ok bool) countPhase {
	next := countFailed
	if ok {
		next = countReady
	}
	if p.busy() {
		next, _ = next.send()
	}
	return next
}

// estState is the count shown in a confirmation: "Counting…" while the service
// walks the scope, then "N objects · size".
type estState struct {
	state countPhase // countPending, countReady or countFailed
	est   core.Estimate
	err   string
}

// summary is the one-line count; "at least" when the walk stopped early.
func (e estState) summary() string {
	switch e.state.counted() {
	case countPending:
		return locales.ScopeCountCounting()
	case countFailed:
		return locales.ScopeCountCountUnavailable()
	}
	n, size := locales.CommonObjects(e.est.Objects), humanBytes(e.est.Bytes)
	if e.est.Truncated {
		return locales.ScopeCountSummaryAtLeast(n, size)
	}
	return locales.ScopeCountSummary(n, size)
}

// estSeq numbers the counts of every dialog (UI thread only): an answer is
// taken only by the count that asked for it, whichever dialog opening, or
// reopening, started it.
var estSeq uint64

// estCounter is the count a dialog has on its way.
type estCounter struct {
	id     uint64
	cancel context.CancelFunc
}

// stop drops a count still on its way: its request is canceled, and its answer
// is not taken.
func (c *estCounter) stop() {
	c.id = 0
	if c.cancel != nil {
		c.cancel()
		c.cancel = nil
	}
}

// countScope starts counting sel; the states it goes through are handed to set.
// known, when not nil, is an answer the caller already has (a selection of
// listed objects), which needs no request. A count the counter had on its way
// is canceled first.
func (a *app) countScope(c *estCounter, sel core.Selection, known *core.Estimate, set func(estState)) {
	c.stop()
	if known != nil {
		set(estState{est: *known, state: countReady})
		return
	}
	set(estState{state: countPending})
	estSeq++
	id := estSeq
	c.id = id
	ctx, cancel := a.timeout(2 * time.Minute)
	c.cancel = cancel
	a.bg(func() func() {
		defer cancel()
		est, err := a.svc.Estimate(ctx, sel)
		return func() {
			if c.id != id {
				return
			}
			if err != nil {
				set(estState{state: countFailed, err: humanError(err)})
				return
			}
			set(estState{est: est, state: countReady})
		}
	})
}

// countRow draws the summary line with its spinner while counting; est is read
// in the bindings, so the line follows it and the language.
func countRow(est func() estState) {
	countLineBound(func() bool { return est().state.counting() }, func() string { return est().summary() })
}

// countLine is a count summary in 13px / 500, after a 12px Spinner while counting.
func countLine(counting bool, summary string) {
	countLineBound(func() bool { return counting }, lit(summary))
}

// countLineBound is countLine whose parts are bindings.
func countLineBound(counting func() bool, summary func() string) {
	ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
		ui.Show(counting, func() {
			ui.Spinner().Style(s.Width(12), s.Height(12))
		})
		ui.Text(summary).Style(s.FontSize(sizeBody), s.FontWeight(500), s.TextColor(s.Palette.Text))
	})
}

// selectionEstimate answers the count of the selected keys from the listing
// when they are all objects; folders need the service (nil).
func (a *app) selectionEstimate(keys []string) *core.Estimate {
	est := core.Estimate{}
	for _, k := range keys {
		if isFolderKey(k) {
			return nil
		}
		i, ok := a.byKey[k]
		if !ok {
			return nil
		}
		est.Objects++
		est.Bytes += a.rowsSig.Peek()[i].Size
	}
	return &est
}

// ---- shared dialog parts -------------------------------------------------------------------------

// boundFieldRow is a line of the scope grid (fieldRow) whose label follows the
// language.
func boundFieldRow(label func() string, value string, monospace bool) {
	ui.Row().Style(s.Gap(12), s.Align(s.Center)).Children(func() {
		ui.Text(label).Style(secondaryText, s.Width(64), s.NoShrink(true))
		sz := sizeBody
		if monospace {
			sz = sizeSecondary
		}
		v := tipIfCut(ui.Text(value).Style(s.FontSize(sz), s.TextColor(s.Palette.Text), s.Grow(1), s.MinWidth(0), s.SingleLine(true)), value)
		if monospace {
			mono(v)
		}
	})
}

// boundField is a form field (formFieldHelp) whose label, help and message
// follow the language and the form. help may be nil.
func boundField(label, help, err func() string, control func()) {
	ui.Column().Style(s.Gap(4)).Children(func() {
		lbl := func() ui.Element {
			return ui.Text(label).Style(s.FontSize(sizeSecondary), s.FontWeight(500), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
		}
		if help != nil {
			boundLabelHelp(help, lbl)
		} else {
			lbl()
		}
		control()
		if err != nil {
			ui.Show(func() bool { return err() != "" }, func() {
				ui.Text(err).Style(s.FontSize(sizeSecondary), s.TextColor(s.Palette.Danger))
			})
		}
	})
}

// boundConfirm is confirmButtons whose action label follows the language.
func boundConfirm(solid func(string, bool) ui.Element, action func() string, off func() bool, cancel, submit func()) {
	buttonRow(func() {
		c := secondaryButton(locales.CommonCancel(), false)
		c.Label(locales.CommonCancel)
		c.OnClick(cancel)
		b := solid(action(), false)
		b.Label(action)
		b.Disabled(off).OnClick(submit)
	})
}

// keyListBlock is the dialog's list of keys: Sidebar fill, 12px mono, five
// lines and then "and N more".
func keyListBlock(keys []string) {
	well(ui.Column().Style(s.Gap(2), s.Padding(8, 10))).Children(func() {
		for i, key := range keys {
			if i == 5 {
				ui.Text(locales.ScopeCountMore(groupInt(len(keys) - 5))).Style(secondaryText)
				break
			}
			mono(tipIfCut(ui.Text(key).Key(i).Style(s.FontSize(sizeSecondary), s.TextColor(s.Palette.Text), s.SingleLine(true)).TruncateStart(), key))
		}
	})
}

// endpointHTTPS reports whether the account sends its requests over https:
// AWS accounts without a custom endpoint always do.
func endpointHTTPS(ac Account) bool {
	ep := strings.TrimSpace(ac.Endpoint)
	if ep == "" {
		return true
	}
	return strings.HasPrefix(strings.ToLower(ep), "https://")
}

// bucketRoot is where a bucket opens and what its whole-bucket actions cover:
// the bucket root, or the folder the account names for it, since the key may
// not see the rest of the bucket.
func (a *app) bucketRoot(name string) Scope {
	return Scope{AccountID: a.accountIDSig.Peek(), Bucket: name, Prefix: a.namedFolder(name)}
}
