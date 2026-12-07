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

// formStore is the state of a form, a dialog or a tool: a ui.Store holding a
// *T, edited in place. ui.Store compares what a pointer to a flat value points
// to, and wakes on every Update for the rest, as it does for a T, so it reads
// and wakes as a ui.Store[T] would. Every formStore shares the one ui.Store
// of pointers (Go makes one body for all pointer types), instead of a
// ui.Store and its reactive machinery for each form, some 10 KB of program
// each.
type formStore[T any] struct{ s *ui.Store[*T] }

// newForm returns a form store holding v.
func newForm[T any](v T) *formStore[T] { return &formStore[T]{s: ui.NewStore(&v)} }

// Get returns the form, tracked.
func (f *formStore[T]) Get() T { return *f.s.Get() }

// Peek returns the form, untracked.
func (f *formStore[T]) Peek() T { return *f.s.Peek() }

// Update edits the form in place, waking the readers of what changed.
func (f *formStore[T]) Update(fn func(v *T)) { f.s.Update(func(p **T) { fn(*p) }) }

// Set replaces the form.
func (f *formStore[T]) Set(v T) { f.Update(func(p *T) { *p = v }) }

// Select is ui.Store's Select over the form.
func (f *formStore[T]) Select[V comparable](fn func(v *T) V) *ui.Memo[V] {
	return f.s.Select(func(p **T) V { return fn(*p) })
}

// SelectFunc is ui.Store's SelectFunc over the form.
func (f *formStore[T]) SelectFunc[V any](fn func(v *T) V, equal func(a, b V) bool) *ui.Memo[V] {
	return f.s.SelectFunc(func(p **T) V { return fn(*p) }, equal)
}

// Field is ui.Store's Field over the form: a part readers follow alone.
func (f *formStore[T]) Field[E any](fn func(v *T) *E) *ui.Store[E] {
	return f.s.Field(func(p **T) *E { return fn(*p) })
}

// storeSig is the signal of a control (a text field, a select, a switch) over
// one value of a form store: it starts with the value, follows the store when
// the store changes it (a reset, a failed save put back), and the control's
// OnChange writes the store again through storeSet. Call it in a view: the
// follow is a watch.
func storeSig[T any, V comparable](st *formStore[T], field func(*T) *V) *ui.Signal[V] {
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
func storeSet[T any, V comparable](st *formStore[T], sig *ui.Signal[V], field func(*T) *V, more func(*T)) func() {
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
