package app

// Redacted diagnostic logging (opt-in through Settings.LogToFile).
//
// Every record goes through one pipeline: slog text handler -> redact
// (ReplaceAttr + string scrubber, applied again to the finished line) ->
// bounded channel -> one writer goroutine -> size-rotating file. Callers never
// touch the disk: when the channel is full the record is dropped and counted,
// so a slow disk can neither stall the UI nor task progress.
//
// The writer goroutine hands the file whatever the channel holds in one write
// and flushes as soon as the channel is empty, so a record is in the file as
// soon as the writer has caught up with it; a burst costs one system call per
// logFlushBytes, not one per record.
//
// Operation errors are logged from classify, which has no Service; they are
// broadcast to every Service that currently has logging enabled (an
// application has exactly one).

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/DejavuMoe/Pail/internal/storage"
	"github.com/aws/smithy-go"
)

const (
	logFileName   = "pail.log"
	logMaxBytes   = 5 << 20
	logKeepFiles  = 3
	logQueueLen   = 1024
	logFlushBytes = 32 << 10 // the writer hands the file at most this much at once
	logCloseWait  = 3 * time.Second
	logMaxMessage = 300
	redacted      = "[REDACTED]"
)

// ---- redaction ---------------------------------------------------------------

var (
	// A URL: everything after "?" (and any fragment) is removed.
	reURL = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://[^\s"'<>?#\\]*)[?#][^\s"'<>]*`)
	// Authorization headers and raw SigV4 header values, up to end of line.
	reAuth = regexp.MustCompile(`(?i)(authorization["']?\s*[:=]\s*)[^\r\n]*|\bAWS4-HMAC-SHA256\b[^\r\n]*`)
	// Labelled values: key=value, key: value, "key":"value".
	reLabel = regexp.MustCompile(`(?i)(x-amz-(?:security-token|signature|credential|algorithm|server-side-encryption-customer-key(?:-md5)?)|secret[_ -]?access[_ -]?key|secretaccesskey|session[_ -]?token|sse-?c[_ -]?key|customer[_ -]?key|zip[_ -]?password|password|passwd|pwd|secret|token|signature|credential)(\\?["']?\s*[:=]\s*(?:\\?["'])?)[^\s&"',;\\]+`)
)

var lgSecretVals struct {
	sync.RWMutex
	list []string
	held map[string]int // secrets redacted while a call holds them, and how many calls do
}

// lgAddSecret registers a literal secret value (keyring contents, secrets that
// were typed in) so that it is removed even where no label gives it away.
func lgAddSecret(v string) {
	if len(v) < 6 {
		return
	}
	lgSecretVals.Lock()
	defer lgSecretVals.Unlock()
	for _, x := range lgSecretVals.list {
		if x == v {
			return
		}
	}
	if len(lgSecretVals.list) >= 256 {
		lgSecretVals.list = lgSecretVals.list[1:]
	}
	lgSecretVals.list = append(lgSecretVals.list, v)
}

// lgHoldSecret redacts v until the returned function is called: for a secret
// that only matters while an operation handles it, such as the vault's master
// password (or any password typed in a failed attempt), which must not stay in
// the process-wide list for as long as the app runs. Holds count, and never
// release what lgAddSecret registered.
func lgHoldSecret(v string) (release func()) {
	if len(v) < 6 {
		return func() {}
	}
	lgSecretVals.Lock()
	if lgSecretVals.held == nil {
		lgSecretVals.held = map[string]int{}
	}
	lgSecretVals.held[v]++
	lgSecretVals.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			lgSecretVals.Lock()
			defer lgSecretVals.Unlock()
			if lgSecretVals.held[v]--; lgSecretVals.held[v] <= 0 {
				delete(lgSecretVals.held, v)
			}
		})
	}
}

// lgFoldAt reports whether lit, which is lower case, may start at s[i] in any
// letter case. It never misses a match (a control character can pass for a
// digit or a "-", which only costs the caller a regular expression).
func lgFoldAt(s string, i int, lit string) bool {
	if len(s)-i < len(lit) {
		return false
	}
	for j := 1; j < len(lit); j++ { // the caller matched lit[0]
		if s[i+j]|0x20 != lit[j] {
			return false
		}
	}
	return true
}

// lgSuspects reports which of the three expressions can match in s at all:
// each needs a literal (reURL "://", reAuth "authorization" or
// "aws4-hmac-sha256", reLabel the start of one of its labels followed
// somewhere by ":" or "="), and looking for those in one pass is some hundred
// times cheaper than running the case-insensitive expressions over a line
// that has none of them, which is nearly every line. It errs on the side of
// running an expression: the long s and the Kelvin sign, which fold to "s"
// and "k" under (?i), turn all three on.
func lgSuspects(s string) (url, auth, label bool) {
	first := -1 // where the first label literal starts
	for i := 0; i < len(s); i++ {
		hit := false
		switch s[i] | 0x20 {
		case ':':
			url = url || strings.HasPrefix(s[i:], "://")
		case 'a':
			auth = auth || lgFoldAt(s, i, "authorization") || lgFoldAt(s, i, "aws4-hmac-sha256")
		case 'x':
			hit = lgFoldAt(s, i, "x-amz-")
		case 's':
			hit = lgFoldAt(s, i, "secret") || lgFoldAt(s, i, "signature") || lgFoldAt(s, i, "ssec") || lgFoldAt(s, i, "sse-c")
		case 't':
			hit = lgFoldAt(s, i, "token")
		case 'c':
			hit = lgFoldAt(s, i, "customer") || lgFoldAt(s, i, "credential")
		case 'p':
			hit = lgFoldAt(s, i, "passw") || lgFoldAt(s, i, "pwd")
		case 0xc5 | 0x20, 0xe2: // U+017F is c5 bf, U+212A is e2 84 aa
			if strings.HasPrefix(s[i:], "\u017f") || strings.HasPrefix(s[i:], "\u212a") {
				return true, true, true
			}
		}
		if hit && first < 0 {
			first = i
		}
	}
	label = first >= 0 && strings.ContainsAny(s[first:], ":=")
	return url, auth, label
}

// redact is the single string scrubber.
func redact(s string) string {
	if s == "" {
		return s
	}
	// An expression that changed s runs the ones after it whatever lgSuspects
	// said: it looked at the text before the change.
	url, auth, label := lgSuspects(s)
	if url {
		if r := reURL.ReplaceAllString(s, "$1"); r != s {
			s, auth, label = r, true, true
		}
	}
	if auth {
		r := reAuth.ReplaceAllStringFunc(s, func(m string) string {
			if i := strings.IndexAny(m, ":="); i >= 0 && strings.HasPrefix(strings.ToLower(m), "authorization") {
				return m[:i+1] + " " + redacted
			}
			return "Authorization: " + redacted
		})
		if r != s {
			s, label = r, true
		}
	}
	if label {
		s = reLabel.ReplaceAllString(s, "${1}${2}"+redacted)
	}
	lgSecretVals.RLock()
	for _, v := range lgSecretVals.list {
		if strings.Contains(s, v) {
			s = strings.ReplaceAll(s, v, redacted)
		}
	}
	for v := range lgSecretVals.held {
		if strings.Contains(s, v) {
			s = strings.ReplaceAll(s, v, redacted)
		}
	}
	lgSecretVals.RUnlock()
	return s
}

func lgSensitiveKey(k string) bool {
	k = strings.ToLower(k)
	for _, w := range []string{"secret", "password", "passwd", "token", "authorization", "sse", "signature", "credential", "body"} {
		if strings.Contains(k, w) {
			return true
		}
	}
	return false
}

// redactAttr is the slog ReplaceAttr of every log handler.
func redactAttr(_ []string, a slog.Attr) slog.Attr {
	if a.Key == slog.TimeKey || a.Key == slog.LevelKey {
		return a
	}
	if a.Key != slog.MessageKey && lgSensitiveKey(a.Key) {
		return slog.String(a.Key, redacted)
	}
	v := a.Value.Resolve()
	var str string
	switch v.Kind() {
	case slog.KindString:
		str = v.String()
	case slog.KindAny:
		switch x := v.Any().(type) {
		case error:
			str = x.Error()
		case fmt.Stringer:
			str = x.String()
		default:
			str = fmt.Sprint(x)
		}
	default:
		return slog.Attr{Key: a.Key, Value: v}
	}
	lk := strings.ToLower(a.Key)
	if strings.HasSuffix(lk, "url") || strings.HasSuffix(lk, "uri") || strings.HasSuffix(lk, "endpoint") {
		if i := strings.IndexAny(str, "?#"); i >= 0 {
			str = str[:i]
		}
	}
	return slog.String(a.Key, redact(str))
}

// ---- rotating file -----------------------------------------------------------

// lgRotator is the log file. It collects what it is given and writes it at
// Flush, at Close, before it rotates and when logFlushBytes have gathered;
// size counts the collected bytes too, so a file rotates at the same record
// as if each had been written on its own.
type lgRotator struct {
	path string
	max  int64
	keep int
	f    *os.File
	size int64
	buf  []byte
}

func (r *lgRotator) open() error {
	if err := os.MkdirAll(filepath.Dir(r.path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(r.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_ = f.Chmod(0o600)
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	r.f, r.size = f, st.Size()
	return nil
}

// rotName returns "pail.N.log" for "pail.log".
func (r *lgRotator) rotName(n int) string {
	ext := filepath.Ext(r.path)
	return strings.TrimSuffix(r.path, ext) + "." + strconv.Itoa(n) + ext
}

func (r *lgRotator) rotate() error {
	if r.f != nil {
		r.Flush()
		r.f.Close()
		r.f = nil
	}
	os.Remove(r.rotName(r.keep - 1))
	for i := r.keep - 2; i >= 1; i-- {
		os.Rename(r.rotName(i), r.rotName(i+1))
	}
	if r.keep > 1 {
		os.Rename(r.path, r.rotName(1))
	} else {
		os.Remove(r.path)
	}
	return r.open()
}

func (r *lgRotator) Write(p []byte) (int, error) {
	if r.f == nil {
		if err := r.open(); err != nil {
			return 0, err
		}
	}
	if r.size > 0 && r.size+int64(len(p)) > r.max {
		if err := r.rotate(); err != nil {
			return 0, err
		}
	}
	r.buf = append(r.buf, p...)
	r.size += int64(len(p))
	if len(r.buf) >= logFlushBytes {
		return len(p), r.Flush()
	}
	return len(p), nil
}

// Flush writes what Write collected.
func (r *lgRotator) Flush() error {
	if r.f == nil || len(r.buf) == 0 {
		return nil
	}
	_, err := r.f.Write(r.buf)
	r.buf = r.buf[:0]
	return err
}

func (r *lgRotator) Close() error {
	if r.f == nil {
		return nil
	}
	err := r.Flush()
	if e := r.f.Close(); err == nil {
		err = e
	}
	r.f = nil
	return err
}

// ---- sink --------------------------------------------------------------------

// lgSink owns the bounded queue and the writer goroutine.
type lgSink struct {
	log   *slog.Logger
	ch    chan []byte
	done  chan struct{}
	w     io.Writer
	mu    sync.RWMutex // guards closed vs. sends
	shut  bool
	drops atomic.Int64
}

// newLgSink starts a sink writing to w (closed when the sink is closed, if it
// is an io.Closer). queue is the channel capacity.
func newLgSink(w io.Writer, queue int) *lgSink {
	k := &lgSink{ch: make(chan []byte, queue), done: make(chan struct{}), w: w}
	k.log = slog.New(slog.NewTextHandler(lgChanWriter{k}, &slog.HandlerOptions{Level: slog.LevelInfo, ReplaceAttr: redactAttr}))
	go k.loop()
	return k
}

type lgChanWriter struct{ k *lgSink }

// Write is called by the slog handler once per record; it never blocks.
func (c lgChanWriter) Write(p []byte) (int, error) {
	line := []byte(redact(string(p))) // belt and braces: scrub the finished line too
	k := c.k
	k.mu.RLock()
	defer k.mu.RUnlock()
	if k.shut {
		return len(p), nil
	}
	select {
	case k.ch <- line:
	default:
		k.drops.Add(1)
	}
	return len(p), nil
}

func (k *lgSink) loop() {
	defer close(k.done)
	var reported int64
	notice := func() {
		if d := k.drops.Load(); d > reported {
			fmt.Fprintf(k.w, "time=%s level=WARN msg=\"log records dropped\" count=%d\n", time.Now().Format(time.RFC3339Nano), d-reported)
			reported = d
		}
	}
	fl, _ := k.w.(interface{ Flush() error })
	for b := range k.ch {
		notice()
		k.w.Write(b)
		if fl != nil && len(k.ch) == 0 {
			fl.Flush() // caught up: nothing waits in memory for the next record
		}
	}
	notice()
	if c, ok := k.w.(io.Closer); ok {
		c.Close()
	}
}

// close stops accepting records, flushes the queue and closes the writer. It
// gives up waiting after wait (a hung disk must not hang Shutdown); the writer
// goroutine then finishes in the background. It reports whether it flushed.
func (k *lgSink) close(wait time.Duration) bool {
	k.mu.Lock()
	if !k.shut {
		k.shut = true
		close(k.ch)
	}
	k.mu.Unlock()
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-k.done:
		return true
	case <-t.C:
		return false
	}
}

// ---- Service integration -------------------------------------------------------

// lgHolder is embedded in Service: the current sink, nil when logging is off.
type lgHolder struct {
	p atomic.Pointer[lgSink]
	// active are the holders with a sink, for logging from classify.
}

var lgActive struct {
	sync.Mutex
	list []*lgHolder
}

func lgRegister(h *lgHolder, on bool) {
	lgActive.Lock()
	defer lgActive.Unlock()
	for i, x := range lgActive.list {
		if x == h {
			if !on {
				lgActive.list = append(lgActive.list[:i:i], lgActive.list[i+1:]...)
			}
			return
		}
	}
	if on {
		lgActive.list = append(lgActive.list, h)
	}
}

// lgSet installs k (nil = off) and returns the previous sink.
func (h *lgHolder) set(k *lgSink) *lgSink {
	old := h.p.Swap(k)
	lgRegister(h, k != nil)
	return old
}

func (h *lgHolder) emit(level slog.Level, msg string, args []any) {
	if k := h.p.Load(); k != nil {
		k.log.Log(context.Background(), level, msg, args...)
	}
}

// emitAttrs is emit for the records of the task queue, one or two per task:
// typed attributes are not boxed one by one as the values of args are.
func (h *lgHolder) emitAttrs(level slog.Level, msg string, attrs ...slog.Attr) {
	if k := h.p.Load(); k != nil {
		k.log.LogAttrs(context.Background(), level, msg, attrs...)
	}
}

// LogDir returns the absolute path of the directory that holds the log files.
func (s *Service) LogDir() string {
	d := filepath.Join(s.dir, "logs")
	if a, err := filepath.Abs(d); err == nil {
		return a
	}
	return d
}

func (s *Service) lgInfo(msg string, args ...any) { s.lg.emit(slog.LevelInfo, msg, args) }

// applyLogging opens or closes the log file to match on. Failure to open the
// file is reported once through the returned error but never blocks callers.
func (s *Service) applyLogging(on bool) error {
	s.lgMu.Lock()
	defer s.lgMu.Unlock()
	if on == (s.lg.p.Load() != nil) {
		return nil
	}
	if !on {
		s.lgInfo("logging disabled")
		if old := s.lg.set(nil); old != nil {
			old.close(logCloseWait)
		}
		return nil
	}
	dir := s.LogDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	k := newLgSink(&lgRotator{path: filepath.Join(dir, logFileName), max: logMaxBytes, keep: logKeepFiles}, logQueueLen)
	s.lg.set(k)
	s.lgInfo("logging enabled", lgBuildAttrs()...)
	return nil
}

// closeLogging flushes and closes the log (Shutdown).
func (s *Service) closeLogging() {
	s.lgMu.Lock()
	defer s.lgMu.Unlock()
	if s.lg.p.Load() == nil {
		return
	}
	s.lgInfo("service shutdown")
	if old := s.lg.set(nil); old != nil {
		old.close(logCloseWait)
	}
}

func lgBuildAttrs() []any {
	a := []any{"goos", runtime.GOOS, "goarch", runtime.GOARCH, "go", runtime.Version()}
	if bi, ok := debug.ReadBuildInfo(); ok {
		if bi.Main.Version != "" {
			a = append(a, "version", bi.Main.Version)
		}
		for _, kv := range bi.Settings {
			switch kv.Key {
			case "vcs.revision":
				if len(kv.Value) > 12 {
					kv.Value = kv.Value[:12]
				}
				a = append(a, "revision", kv.Value)
			case "vcs.modified":
				a = append(a, "modified", kv.Value)
			}
		}
	}
	return a
}

// lgAccountAttrs identifies an account without any credential material.
func lgAccountAttrs(a Account) []any {
	host := ""
	if a.Endpoint != "" {
		if u, err := url.Parse(a.Endpoint); err == nil {
			host = u.Host
		}
		if host == "" {
			host = "(unparsed)"
		}
	}
	return []any{"account", a.ID, "name", a.Name, "provider", a.Provider, "endpoint_host", host}
}

// lgShorten redacts msg and then cuts it to logMaxMessage bytes at a character
// boundary. Redacting first matters: a secret that straddles the cut would no
// longer match as a whole and its first bytes would reach the log.
func lgShorten(msg string) string {
	msg = redact(msg)
	if len(msg) <= logMaxMessage {
		return msg
	}
	cut := logMaxMessage
	for cut > 0 && !utf8.RuneStart(msg[cut]) {
		cut--
	}
	return msg[:cut] + "..."
}

// lgErrFields extracts kind, code, status and request id from err.
func lgErrFields(err error) []any {
	if err == nil {
		return nil
	}
	var kind ErrKind
	var code, rid string
	status := 0
	var oe *OpError
	if errors.As(err, &oe) {
		kind, code, rid = oe.Kind, oe.Code, oe.RequestID
	} else {
		switch {
		case errors.Is(err, context.Canceled):
			kind = ErrCanceled
		case errors.Is(err, context.DeadlineExceeded):
			kind = ErrNetwork
		}
	}
	var api smithy.APIError
	if code == "" && errors.As(err, &api) {
		code = api.ErrorCode()
	}
	var ri interface{ ServiceRequestID() string }
	if rid == "" && errors.As(err, &ri) {
		rid = ri.ServiceRequestID()
	}
	var hs interface{ HTTPStatusCode() int }
	if errors.As(err, &hs) {
		status = hs.HTTPStatusCode()
	}
	if oe == nil && kind == ErrOther {
		if k, ok := kindFromCode(code); ok {
			kind = k
		} else if k, ok := kindFromStatus(status); ok {
			kind = k
		} else if isNetworkError(err) {
			kind = ErrNetwork
		}
	}
	msg := lgShorten(err.Error())
	return []any{"error_kind", kind.String(), "error_code", code, "http_status", status, "request_id", rid, "error", msg}
}

// lgOpError logs an operation error created by classify to every active log.
func lgOpError(oe *OpError, status int) {
	if oe.Kind == ErrCanceled || oe.Kind == ErrNotFound || oe.Kind == ErrInvalid || oe.Kind == ErrLocked {
		return // expected outcomes, not diagnostics
	}
	msg := lgShorten(oe.Message)
	lgActive.Lock()
	hs := append([]*lgHolder(nil), lgActive.list...)
	lgActive.Unlock()
	fields := []any{"op", oe.Op, "error_kind", oe.Kind.String(),
		"http_status", status, "error_code", oe.Code, "request_id", oe.RequestID, "error", msg}
	var op *smithy.OperationError
	if errors.As(oe, &op) {
		fields = append(fields, "sdk_operation", op.OperationName)
	}
	var part *storage.UploadPartError
	if errors.As(oe, &part) {
		fields = append(fields, "part_number", part.Number, "part_bytes", part.Size)
	}
	var stall *storage.StallError
	switch {
	case errors.As(oe, &stall):
		fields = append(fields, "timeout_stage", "body_stall")
	case errors.Is(oe, context.DeadlineExceeded):
		stage := "deadline"
		// net/http has no exported error type for its response header timeout.
		if strings.Contains(oe.err.Error(), "timeout awaiting response headers") {
			stage = "response_headers"
		}
		fields = append(fields, "timeout_stage", stage)
	}
	for _, h := range hs {
		h.emit(slog.LevelWarn, "operation failed", fields)
	}
}

// lgTaskDone logs the final state of t. Caller holds q.mu.
func (s *Service) lgTaskDone(t *task) {
	if s.lg.p.Load() == nil {
		return
	}
	a := lgTaskAttrs(t.snapshot())
	if t.err != nil {
		f := lgErrFields(t.err) // key, value, key, value ...
		for i := 0; i+1 < len(f); i += 2 {
			a = append(a, slog.Any(f[i].(string), f[i+1]))
		}
	} else if t.pub.Err != "" {
		a = append(a, slog.String("error", t.pub.Err))
	}
	level := slog.LevelInfo
	if t.pub.Status == StatusFailed || t.pub.Status == StatusPartiallyFailed {
		level = slog.LevelWarn
	}
	s.lg.emitAttrs(level, "task finished", a...)
}

// lgTaskAttrs describes a task in a log record.
func lgTaskAttrs(t Task) []slog.Attr {
	a := make([]slog.Attr, 0, 16)
	a = append(a, slog.String("task", t.ID), slog.String("kind", t.Kind.String()), slog.String("title", t.Title),
		slog.String("status", t.Status.String()), slog.Int64("bytes", t.BytesDone), slog.Int64("bytes_total", t.BytesTotal),
		slog.Int("items", t.Items), slog.Int("items_done", t.ItemsDone), slog.Int("items_failed", t.ItemsFailed))
	if !t.Started.IsZero() && !t.Finished.IsZero() {
		a = append(a, slog.String("duration", t.Finished.Sub(t.Started).Round(time.Millisecond).String()))
	}
	return a
}
