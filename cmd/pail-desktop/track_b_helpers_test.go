package main

import "strconv"

// Test accessors for the forms of the inspector: the tests read and edit a form
// the way the rows and the buttons do, through its store.

func (p *propsForm) dirty() bool       { d := p.data(); return d.dirty() }
func (p *propsForm) saving() bool      { return p.data().saving }
func (p *propsForm) hdrSet(i int) bool { return p.data().hdr[i].set }
func (p *propsForm) hdrVal(i int) string {
	return p.data().hdr[i].val
}

// setHdr types v into the i-th standard header, as a committed edit.
func (p *propsForm) setHdr(i int, v string) {
	p.update(func(d *propsData) { d.hdr[i].set, d.hdr[i].val = true, v })
}

// addMeta adds a metadata pair, as the Add button and the typed key and value do.
func (p *propsForm) addMeta(key, val string) int {
	id := newKVID()
	p.update(func(d *propsData) {
		d.meta = append(d.meta, kvItem{id: id, key: key, val: val, isNew: true, touched: true})
	})
	return id
}

func (t *tagsForm) dirty() bool { d := t.data(); return d.dirty() }

// setItems replaces the pairs of the form.
func (t *tagsForm) setItems(items ...kvItem) {
	for i := range items {
		if items[i].id == 0 {
			items[i].id = newKVID()
		}
	}
	t.update(func(d *tagsData) { d.items = items })
}

// addItem adds a pair, as the Add button and the typed key and value do, and
// returns its id.
func (t *tagsForm) addItem(key, val string) int {
	id := newKVID()
	t.update(func(d *tagsData) {
		d.items = append(d.items, kvItem{id: id, key: key, val: val, isNew: true, touched: true})
	})
	return id
}

// tagEditID is the id of the inline editor of the value of pair id.
func tagEditID(id int) string { return "t" + strconv.Itoa(id) }

// result is the tag set the form describes.
func (t *tagsForm) result() map[string]string { d := t.data(); return d.result() }
