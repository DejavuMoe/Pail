package clicmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// lsEntry is one line of ls for the tests of its output.
type lsEntry struct {
	key, rel, class, etag string
	folder                bool
	size                  int64
	modified              time.Time
}

// lsPlain writes the entries as ls printed them before pageOutput: one
// formatted write per entry. It is what pageOutput is held against.
func lsPlain(w io.Writer, asJSON bool, entries []lsEntry) {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	for _, e := range entries {
		switch {
		case e.folder && asJSON:
			enc.Encode(map[string]any{"type": "folder", "key": e.key})
		case e.folder:
			fmt.Fprintf(w, "%s  PRE %s\n", strings.Repeat(" ", 30), e.rel)
		case asJSON:
			enc.Encode(map[string]any{"type": "object", "key": e.key, "size": e.size, "modified": e.modified,
				"storageClass": e.class, "etag": e.etag})
		default:
			fmt.Fprintf(w, "%s %12s  %s\n", fmtTime(e.modified), humanSize(e.size), e.rel)
		}
	}
}

func lsPaged(w io.Writer, asJSON bool, entries []lsEntry) *cli {
	c := &cli{io: IO{Stdout: w}}
	c.g.json = asJSON
	out := c.pageOutput()
	for _, e := range entries {
		if e.folder {
			out.lsFolder(e.key, e.rel)
		} else {
			out.lsObject(e.key, e.rel, e.size, e.modified, e.class, e.etag)
		}
	}
	out.flush()
	return c
}

func lsSamples() []lsEntry {
	local := time.FixedZone("x", 5*3600+1800)
	entries := []lsEntry{
		{key: "dir/", rel: "dir/", folder: true},
		{key: "p/ü \"q\" <b> &amp; \\ \n\t\x01\u2028/", rel: "ü \"q\" <b> &amp; \\ \n\t\x01\u2028/", folder: true},
		{key: "", rel: "", folder: true},
		{key: "p/a.txt", rel: "a.txt", class: "STANDARD", etag: `"d41d8cd98f00b204e9800998ecf8427e"`, modified: time.Date(2024, 5, 1, 10, 11, 12, 0, time.UTC)},
		{key: "p/zero-time", rel: "zero-time", size: 5},
		{key: "p/local-zone", rel: "local-zone", size: 1, modified: time.Date(2024, 12, 31, 23, 59, 59, 987654321, local)},
		{key: "p/ü \"q\" <b> &amp; \\ \n\t\x01\u2028\xff", rel: "ü \"q\" <b> &amp; \\ \n\t\x01\u2028\xff", class: "COLD & <slow>", etag: "\"a\"-\xfe", size: 77},
		{key: "p/year-1", rel: "year-1", modified: time.Date(1, 1, 1, 0, 0, 1, 0, time.UTC)},
		{key: "p/negative", rel: "negative", size: -5},
	}
	for _, size := range []int64{0, 1, 1023, 1024, 1025, 1536, 10239, 10240, 1048575, 1048576, 1073741823, 1073741824, 5368709120,
		1099511627776, 1125899906842624, 1152921504606846976, 9223372036854775807, 999999, 104805171, 1048524, 1048525} {
		entries = append(entries, lsEntry{key: fmt.Sprintf("p/size-%d", size), rel: fmt.Sprintf("size-%d", size), size: size,
			class: "GLACIER", etag: `"x"`, modified: time.Date(2000, 2, 29, 0, 0, 0, 0, time.UTC)})
	}
	return entries
}

// ls prints through pageOutput exactly what it printed entry by entry.
func TestLsOutputIsUnchanged(t *testing.T) {
	entries := lsSamples()
	for _, asJSON := range []bool{false, true} {
		var want, got bytes.Buffer
		lsPlain(&want, asJSON, entries)
		if c := lsPaged(&got, asJSON, entries); c.outputErr != nil {
			t.Fatal(c.outputErr)
		}
		if want.String() != got.String() {
			w, g := strings.Split(want.String(), "\n"), strings.Split(got.String(), "\n")
			for i := range min(len(w), len(g)) {
				if w[i] != g[i] {
					t.Fatalf("json=%t line %d:\n was %q\n now %q", asJSON, i, w[i], g[i])
				}
			}
			t.Fatalf("json=%t: %d lines, were %d", asJSON, len(g), len(w))
		}
	}
}

func TestAppendHumanSize(t *testing.T) {
	check := func(n int64) {
		if got, want := string(appendHumanSize(nil, n)), humanSize(n); got != want {
			t.Fatalf("appendHumanSize(%d) = %q, humanSize: %q", n, got, want)
		}
	}
	for shift := 0; shift < 63; shift++ {
		for _, d := range []int64{-3, -1, 0, 1, 3} {
			check(int64(1)<<shift + d)
			check((int64(1)<<shift)*3/2 + d)
			// Values that round at the first decimal.
			check((int64(1)<<shift)*1949/1000 + d)
			check((int64(1)<<shift)*1951/1000 + d)
		}
	}
	for n := int64(-10); n < 5000; n++ {
		check(n)
	}
	check(9223372036854775807)
}

// countingWriter counts the writes it receives.
type countingWriter struct {
	bytes.Buffer
	writes int
}

func (w *countingWriter) Write(p []byte) (int, error) {
	w.writes++
	return w.Buffer.Write(p)
}

// A listing reaches stdout in a few writes per page, each page before the
// next is requested, and in full.
func TestLsWritesAPageAtATime(t *testing.T) {
	h := newHarness(t)
	const n = 2300
	for i := range n {
		h.srv.PutObject("bkt", fmt.Sprintf("many/%05d.txt", i), []byte("x"), "text/plain", nil)
	}
	for _, args := range [][]string{{"ls", "-r", "s3://bkt/many/"}, {"--json", "ls", "s3://bkt/many/"}, {"ls", "s3://bkt/many/"}} {
		var out countingWriter
		var errb bytes.Buffer
		code := run(context.Background(), append([]string{"--config-dir", h.dir}, args...), IO{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errb, Keyring: h.kr})
		if code != 0 {
			t.Fatalf("%v: exit %d: %s", args, code, errb.String())
		}
		lines := strings.Count(out.String(), "\n")
		wantLines := n
		if args[0] == "--json" {
			wantLines++ // the summary
		}
		if lines != wantLines {
			t.Fatalf("%v: %d lines, want %d", args, lines, wantLines)
		}
		// Three pages of at most 64 KiB to a write, and the summary.
		if out.writes > 12 {
			t.Fatalf("%v: %d writes for %d lines", args, out.writes, lines)
		}
		if !strings.Contains(out.String(), "02299.txt") || !strings.Contains(out.String(), "00000.txt") {
			t.Fatalf("%v: entries are missing", args)
		}
	}
}

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }

// A JSON listing that cannot be written fails as it did with one write per
// record; a plain one, as before, does not.
func TestLsReportsFailedJSONOutput(t *testing.T) {
	h := newHarness(t)
	h.srv.PutObject("bkt", "a.txt", []byte("x"), "text/plain", nil)
	for _, c := range []struct {
		args []string
		code int
	}{
		{[]string{"--json", "ls", "s3://bkt/"}, exitFailure},
		{[]string{"--json", "versions", "s3://bkt/"}, exitFailure},
		{[]string{"ls", "s3://bkt/"}, exitOK},
	} {
		var errb bytes.Buffer
		code := run(context.Background(), append([]string{"--config-dir", h.dir}, c.args...),
			IO{Stdin: strings.NewReader(""), Stdout: failingWriter{errors.New("pipe closed")}, Stderr: &errb, Keyring: h.kr})
		if code != c.code {
			t.Fatalf("%v: exit %d, want %d: %s", c.args, code, c.code, errb.String())
		}
		if c.code != exitOK && !strings.Contains(errb.String(), "write JSON output: pipe closed") {
			t.Fatalf("%v: stderr %q", c.args, errb.String())
		}
	}
}

// BenchmarkLsOutput is what printing a page of 1,000 keys costs: as it was,
// one formatted write per entry, and through pageOutput. "file" writes to a
// real file, where every write is a system call.
//
//	go test ./internal/clicmd -run '^$' -bench LsOutput -benchmem
func BenchmarkLsOutput(b *testing.B) {
	entries := make([]lsEntry, 1000)
	for i := range entries {
		k := fmt.Sprintf("data/report-2024-%09d.parquet", i)
		entries[i] = lsEntry{key: k, rel: k[len("data/"):], class: "STANDARD", etag: `"d41d8cd98f00b204e9800998ecf8427e"`,
			size: int64(i) * 7919 % 50_000_000, modified: time.Date(2024, 5, 1+i%28, i/3600%24, i/60%60, i%60, 0, time.UTC)}
	}
	for _, asJSON := range []bool{false, true} {
		for _, dest := range []string{"discard", "file"} {
			for _, paged := range []bool{false, true} {
				name := fmt.Sprintf("json=%t/%s/paged=%t", asJSON, dest, paged)
				b.Run(name, func(b *testing.B) {
					var w io.Writer = io.Discard
					if dest == "file" {
						f, err := os.Create(filepath.Join(b.TempDir(), "out"))
						if err != nil {
							b.Fatal(err)
						}
						defer f.Close()
						w = f
					}
					b.ReportAllocs()
					for b.Loop() {
						if paged {
							lsPaged(w, asJSON, entries)
						} else {
							lsPlain(w, asJSON, entries)
						}
					}
					b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/float64(len(entries)), "ns/key")
				})
			}
		}
	}
}
