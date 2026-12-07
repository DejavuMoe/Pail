package main

import (
	"github.com/egoist/mygo/ui"
)

// What a dialog's form is: one *ui.Store holding its fields, its busy flag and
// its error, and a form id that says which opening of the dialog it is. A write
// that comes back from the service carries the id it started with and applies
// only while the store still holds it: a dialog closed and opened again is a
// new form, and the answer of the old one must not touch it.

// formIDs numbers the openings of every dialog (UI thread): each is unique, so
// an answer cannot match another form's id by chance.
var formIDs int

// nextFormID returns the id of a new opening of a dialog.
func nextFormID() int {
	formIDs++
	return formIDs
}

// storeSig is the signal of a control (a text field, a select, a switch) over
// one value of a form store: it starts with the value, follows the store when
// the store changes it (a reset, a failed save put back), and the control's
// OnChange writes the store again through storeSet. Call it in a view: the
// follow is a watch.
func storeSig[T any, V comparable](st *ui.Store[T], field func(*T) *V) *ui.Signal[V] {
	read := func(t *T) V { return *field(t) }
	cur := st.Peek()
	sig := ui.NewSignal(read(&cur))
	m := st.Select(read)
	ui.Watch(m.Get, func(v, _ V) {
		if sig.Peek() != v {
			sig.Set(v)
		}
	})
	return sig
}

// storeSet is the OnChange of a control made by storeSig: it writes what the
// control holds into the store, and runs more (clearing an error, say) in the
// same Update, so readers wake once.
func storeSet[T any, V comparable](st *ui.Store[T], sig *ui.Signal[V], field func(*T) *V, more func(*T)) func() {
	return func() {
		v := sig.Peek()
		st.Update(func(t *T) {
			*field(t) = v
			if more != nil {
				more(t)
			}
		})
	}
}

// openFlag is whether a dialog is open: one signal, made on first use, that
// the dialog shows, Escape and its backdrop write, and modalOpen reads.
type openFlag struct {
	openSig *ui.Signal[bool]
}

// sig is the dialog's open signal.
func (o *openFlag) sig() *ui.Signal[bool] {
	if o.openSig == nil {
		o.openSig = ui.NewSignal(false)
	}
	return o.openSig
}

// setOpen shows or hides the dialog.
func (o *openFlag) setOpen(on bool) { o.sig().Set(on) }

// isOpen reports whether the dialog shows, for handlers (untracked).
func (o *openFlag) isOpen() bool { return o.openSig != nil && o.openSig.Peek() }
