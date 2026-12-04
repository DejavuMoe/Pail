package app

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// lgRedactAll is redact as it was before lgSuspects: every expression runs
// over every string.
func lgRedactAll(s string) string {
	if s == "" {
		return s
	}
	s = reURL.ReplaceAllString(s, "$1")
	s = reAuth.ReplaceAllStringFunc(s, func(m string) string {
		if i := strings.IndexAny(m, ":="); i >= 0 && strings.HasPrefix(strings.ToLower(m), "authorization") {
			return m[:i+1] + " " + redacted
		}
		return "Authorization: " + redacted
	})
	s = reLabel.ReplaceAllString(s, "${1}${2}"+redacted)
	lgSecretVals.RLock()
	for _, v := range lgSecretVals.list {
		if strings.Contains(s, v) {
			s = strings.ReplaceAll(s, v, redacted)
		}
	}
	lgSecretVals.RUnlock()
	return s
}

// lgPieces are what the strings of TestRedactPrecheckNeverSkipsAMatch are
// made of: every label of reLabel in several spellings, the literals of the
// other two expressions, the separators and quotes around them, text that
// only looks like a label, and the two letters that fold to "s" and "k".
var lgPieces = []string{
	"secret", "SECRET", "Secret_Access_Key", "secret access key", "secret-access-key", "secretaccesskey", "SecretAccessKey",
	"session token", "sessionToken", "SESSION_TOKEN", "token", "Token", "TOKEN",
	"sse-c key", "ssec_key", "SSE-C-KEY", "sseckey", "sse", "ssekey", "sse-", "customer key", "customer_key", "CustomerKey", "customer",
	"zip password", "zip_password", "password", "PASSWORD", "passwd", "pwd", "PWD", "pass", "signature", "Signature", "credential", "CREDENTIAL",
	"x-amz-security-token", "X-Amz-Signature", "x-amz-credential", "X-AMZ-ALGORITHM", "x-amz-server-side-encryption-customer-key",
	"x-amz-server-side-encryption-customer-key-md5", "x-amz-", "x-amz-date", "x-amz",
	"authorization", "Authorization", "AUTHORIZATION", "authorizatio", "AWS4-HMAC-SHA256", "aws4-hmac-sha256", "AWS4-HMAC-SHA25",
	"https://h.example/a/b", "s3://bucket/key", "http://", "://", ":/", "?", "#", "?X-Amz-Signature=abc&x=1", "ftp+x.y-z://u",
	":", "=", ": ", " = ", "\":\"", "\\\"", "'", "\"", " ", "  ", "\t", "\n", "\r", "\r\n", "&", ",", ";", "<", ">", "\\", "/", "-", "_", ".",
	"value123", "AKIAEXAMPLE", "report.pdf", "passed", "classes", "tokens.txt", "my secrets", "photo", "kind=upload", "status=succeeded",
	"\u017fecret", "to\u212aen", "pa\u017f\u017fword", "\u017f", "\u212a", "\u00e9t\u00e9", "\u6587\u4ef6", "\u2013", "\u00c5", "\u00e5",
	"\x00", "\x1a//", "\x0dssec", "\xc5", "\xe2\x84", "\xff",
	"bareLiteralSecret987",
}

// Skipping an expression must never change what redact returns: lgSuspects
// may only say "cannot match" when that is so.
func TestRedactPrecheckNeverSkipsAMatch(t *testing.T) {
	lgAddSecret("bareLiteralSecret987")
	check := func(s string) {
		t.Helper()
		if got, want := redact(s), lgRedactAll(s); got != want {
			t.Fatalf("redact(%q) = %q, every expression gives %q", s, got, want)
		}
	}
	for _, a := range lgPieces {
		check(a)
		for _, b := range lgPieces {
			check(a + b)
			check(a + "=" + b)
			check(a + ": " + b)
		}
	}
	r := rand.New(rand.NewPCG(1, 2))
	n := 150_000
	if testing.Short() {
		n = 20_000
	}
	var sb strings.Builder
	for i := 0; i < n; i++ {
		sb.Reset()
		for k := 1 + r.IntN(7); k > 0; k-- {
			sb.WriteString(lgPieces[r.IntN(len(lgPieces))])
		}
		check(sb.String())
	}
	// The records the queue writes for a task, as the text handler builds them.
	for _, title := range []string{"Upload IMG_0001.jpg", "Download my secret tokens.txt", "Copy password=hunter2 here", "Delete 3 items"} {
		check(`time=2026-01-02T03:04:05.000+00:00 level=INFO msg="task finished" task=t12 kind=upload title="` + title +
			`" status=succeeded bytes=10 bytes_total=10 items=1 items_done=1 items_failed=0 duration=12ms`)
	}
}

// A line with nothing to redact, which is nearly every line, costs no
// expression and no allocation.
func TestRedactPlainLineAllocatesNothing(t *testing.T) {
	line := `time=2026-01-02T03:04:05.000+00:00 level=INFO msg="task finished" task=t12 kind=upload title="Upload IMG_0001.jpg" status=succeeded bytes=2097152 bytes_total=2097152 items=1 items_done=1 items_failed=0 duration=12ms`
	if url, auth, label := lgSuspects(line); url || auth || label {
		t.Fatalf("lgSuspects = %v %v %v for a plain task record", url, auth, label)
	}
	if n := testing.AllocsPerRun(100, func() {
		if redact(line) != line {
			t.Fatal("changed")
		}
	}); n != 0 {
		t.Errorf("%v allocations", n)
	}
}

// The typed attributes of the task records print exactly what the key-value
// arguments printed.
func TestLogTaskRecordFormat(t *testing.T) {
	format := func(log func(l *slog.Logger)) string {
		var buf bytes.Buffer
		log(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo, ReplaceAttr: func(g []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey {
				return slog.Attr{}
			}
			return redactAttr(g, a)
		}})))
		return buf.String()
	}
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	tasks := []Task{
		{ID: "t7", Kind: KindUpload, Title: "Upload a b.txt", Status: StatusSucceeded, BytesDone: 5 << 30, BytesTotal: 5 << 30, Items: 1, ItemsDone: 1,
			Started: start, Finished: start.Add(1234567 * time.Microsecond)},
		{ID: "t8", Kind: KindOther, Title: "Delete 3 items", Status: StatusPartiallyFailed, Items: 300, ItemsDone: 300, ItemsFailed: 2},
		{ID: "t9", Kind: KindDownload, Title: `Download "q".bin`, Status: StatusFailed, Started: start, Finished: start},
	}
	errs := []error{nil, nil, &lgAPIError{"slow down please, token=abc"}}
	for i, tk := range tasks {
		// As the record was built before.
		old := []any{"task", tk.ID, "kind", tk.Kind.String(), "title", tk.Title, "status", tk.Status.String(),
			"bytes", tk.BytesDone, "bytes_total", tk.BytesTotal, "items", tk.Items, "items_done", tk.ItemsDone, "items_failed", tk.ItemsFailed}
		if !tk.Started.IsZero() && !tk.Finished.IsZero() {
			old = append(old, "duration", tk.Finished.Sub(tk.Started).Round(time.Millisecond).String())
		}
		if errs[i] != nil {
			old = append(old, lgErrFields(errs[i])...)
		}
		want := format(func(l *slog.Logger) { l.Log(context.Background(), slog.LevelWarn, "task finished", old...) })

		a := lgTaskAttrs(tk)
		if errs[i] != nil {
			f := lgErrFields(errs[i])
			for j := 0; j+1 < len(f); j += 2 {
				a = append(a, slog.Any(f[j].(string), f[j+1]))
			}
		}
		got := format(func(l *slog.Logger) { l.LogAttrs(context.Background(), slog.LevelWarn, "task finished", a...) })
		if got != want {
			t.Errorf("task %s:\n got %s\nwant %s", tk.ID, got, want)
		}
	}
	old := format(func(l *slog.Logger) {
		l.Log(context.Background(), slog.LevelInfo, "task started", "task", "t7", "kind", KindUpload.String(), "title", "Upload a b.txt")
	})
	now := format(func(l *slog.Logger) {
		l.LogAttrs(context.Background(), slog.LevelInfo, "task started",
			slog.String("task", "t7"), slog.String("kind", KindUpload.String()), slog.String("title", "Upload a b.txt"))
	})
	if old != now {
		t.Errorf("task started:\n got %s\nwant %s", now, old)
	}
}

// A record is in the file once the writer has caught up, without a close.
func TestLogRecordReachesFileWhileLoggingStaysOn(t *testing.T) {
	s := lgLogOn(t)
	path := filepath.Join(s.LogDir(), logFileName)
	for i := 0; i < 3; i++ {
		mark := fmt.Sprintf("marker-%d", i)
		s.lgInfo("note", "mark", mark)
		eventually(t, mark+" in the file", func() bool {
			b, _ := os.ReadFile(path)
			return strings.Contains(string(b), mark)
		})
	}
}

// The file rotates at the same record whether records are written one by one
// (as before) or collected, and no record is lost or reordered across the
// collected writes and the rotations.
func TestLogRotationMatchesUnbufferedWrites(t *testing.T) {
	const max, keep = 5000, 3
	dir := t.TempDir()
	r := &lgRotator{path: filepath.Join(dir, logFileName), max: max, keep: keep}
	rnd := rand.New(rand.NewPCG(3, 4))
	files := [][]byte{nil} // the rule, one record at a time: files[0] is pail.log
	for i := 0; i < 3000; i++ {
		line := []byte(fmt.Sprintf("record %05d %s\n", i, strings.Repeat("x", rnd.IntN(120))))
		if len(files[0]) > 0 && len(files[0])+len(line) > max {
			files = append([][]byte{nil}, files...)
			if len(files) > keep {
				files = files[:keep]
			}
		}
		files[0] = append(files[0], line...)
		if n, err := r.Write(line); err != nil || n != len(line) {
			t.Fatalf("write %d: %d %v", i, n, err)
		}
		if i%700 == 0 {
			if err := r.Flush(); err != nil { // as the writer does when it has caught up
				t.Fatal(err)
			}
			if b, _ := os.ReadFile(r.path); !bytes.Equal(b, files[0]) {
				t.Fatalf("after a flush at record %d the file is %d bytes, want %d", i, len(b), len(files[0]))
			}
		}
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"pail.log", "pail.1.log", "pail.2.log"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(b, files[i]) {
			t.Errorf("%s: %d bytes, want %d (written one by one)", name, len(b), len(files[i]))
		}
	}
}

// A burst far larger than one flush arrives whole and in order.
func TestLogBurstKeepsEveryRecordInOrder(t *testing.T) {
	dir := t.TempDir()
	k := newLgSink(&lgRotator{path: filepath.Join(dir, logFileName), max: logMaxBytes, keep: logKeepFiles}, logQueueLen)
	const n = 20000
	sent := 0
	for i := 0; i < n; i++ {
		before := k.drops.Load()
		k.log.Info("burst", "n", i, "pad", strings.Repeat("p", 80))
		if k.drops.Load() == before {
			sent++
		}
	}
	if !k.close(10 * time.Second) {
		t.Fatal("the sink did not flush")
	}
	b, err := os.ReadFile(filepath.Join(dir, logFileName))
	if err != nil {
		t.Fatal(err)
	}
	last, got := -1, 0
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if strings.Contains(line, "log records dropped") {
			continue
		}
		var i int
		at := strings.Index(line, " n=")
		if at < 0 {
			t.Fatalf("unexpected line %q", line)
		}
		if _, err := fmt.Sscanf(line[at:], " n=%d", &i); err != nil || i <= last {
			t.Fatalf("record %d follows %d (%v): %q", i, last, err, line)
		}
		last, got = i, got+1
	}
	if got != sent || got+int(k.drops.Load()) != n {
		t.Fatalf("%d records in the file, %d accepted, %d dropped of %d", got, sent, k.drops.Load(), n)
	}
}
