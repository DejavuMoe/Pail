package rules

import (
	"bytes"
	"context"
	"io"
	"testing"
	"time"
)

// writeCounter counts the writes and bytes it receives.
type writeCounter struct{ calls, bytes int }

func (w *writeCounter) Write(p []byte) (int, error) {
	w.calls++
	w.bytes += len(p)
	return len(p), nil
}

// The destination of a compression is a spool file, where every Write is a
// system call: the output arrives in pieces of outputBuffer bytes, not in the
// 250-byte pieces the deflate writer produces.
func TestCompressedOutputArrivesInLargeWrites(t *testing.T) {
	data := benchCorpus(1<<20, false)
	ctx := context.Background()
	for name, compress := range map[string]func(io.Writer) (int64, error){
		"gzip": func(w io.Writer) (int64, error) { return CompressGZIP(ctx, w, bytes.NewReader(data), -1) },
		"zip": func(w io.Writer) (int64, error) {
			return CompressZIP(ctx, w, bytes.NewReader(data), "f.txt", time.Time{}, -1)
		},
		"aes-zip": func(w io.Writer) (int64, error) {
			return CompressAES256ZIP(ctx, w, bytes.NewReader(data), "f.txt", time.Time{}, -1, "ref", benchPassword{})
		},
	} {
		var w writeCounter
		n, err := compress(&w)
		if err != nil || n != int64(len(data)) {
			t.Fatalf("%s: n=%d err=%v", name, n, err)
		}
		if w.bytes < 4*outputBuffer || w.bytes >= len(data) {
			t.Fatalf("%s: %d bytes of output for %d of input", name, w.bytes, len(data))
		}
		if most := w.bytes/outputBuffer + 2; w.calls > most {
			t.Errorf("%s: %d bytes arrived in %d writes, want at most %d", name, w.bytes, w.calls, most)
		}
	}
}
