package app

import (
	"encoding/json"
	"testing"

	"github.com/DejavuMoe/Pail/internal/storage"
)

// ItemStatus is typed in Go and the same string on the wire: a task's items
// encode and decode as they did when Status was a plain string.
func TestItemStatusWireFormat(t *testing.T) {
	for st, want := range map[ItemStatus]string{
		ItemSucceeded: "succeeded", ItemFailed: "failed", ItemUnknown: "unknown",
		ItemUnprocessed: "unprocessed", ItemSkipped: "skipped",
	} {
		raw, err := json.Marshal(ItemResult{Key: "k", Status: st})
		if err != nil {
			t.Fatal(err)
		}
		if got := `{"Key":"k","VersionID":"","Status":"` + want + `","Err":""}`; string(raw) != got {
			t.Errorf("%s encodes as %s, want %s", st, raw, got)
		}
		var back ItemResult
		if err := json.Unmarshal([]byte(`{"Key":"k","Status":"`+want+`"}`), &back); err != nil || back.Status != st {
			t.Errorf("%q decodes as %q (%v)", want, back.Status, err)
		}
	}
	// The storage layer's delete outcomes carry the same names.
	for _, d := range []storage.DeleteStatus{storage.DeleteSucceeded, storage.DeleteFailed, storage.DeleteUnknown, storage.DeleteUnprocessed} {
		if got := deleteItem(storage.DeleteResult{Key: "k", Status: d}).Status; string(got) != string(d) {
			t.Errorf("delete outcome %q became item status %q", d, got)
		}
	}
}

// A conflict decision is one action, and only the action's own detail is
// read: a skip never sends If-Match, a create-only write has no ETag, and
// an If-Match write is never a skip.
func TestConflictDecisionActions(t *testing.T) {
	for _, c := range []struct {
		name              string
		d                 conflictDecision
		skip, createOnly  bool
		reason, etag, key string
	}{
		{"write", conflictDecision{Key: "k"}, false, false, "", "", "k"},
		{"skip", skipKey("k", "same size"), true, false, "same size", "", "k"},
		{"create only", createOnlyKey("k (1)"), false, true, "", "", "k (1)"},
		{"if match", ifMatchKey("k", `"e"`), false, false, "", `"e"`, "k"},
	} {
		d := c.d
		if d.skip() != c.skip || d.createOnly() != c.createOnly || d.reason() != c.reason || d.ifMatch() != c.etag || d.Key != c.key {
			t.Errorf("%s: skip %v createOnly %v reason %q ifMatch %q key %q", c.name, d.skip(), d.createOnly(), d.reason(), d.ifMatch(), d.Key)
		}
		if d.skip() && (d.ifMatch() != "" || d.createOnly()) {
			t.Errorf("%s: a skip that writes", c.name)
		}
		if d.createOnly() && d.ifMatch() != "" {
			t.Errorf("%s: create-only with If-Match", c.name)
		}
	}
}
