package storage

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/aws/smithy-go/middleware"
	smithytime "github.com/aws/smithy-go/time"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

// Listing a large bucket is almost entirely the cost of decoding the XML of
// its pages: the SDK reads them with encoding/xml, at about 55 allocations
// per key (BenchmarkListPage). This file decodes the two listing responses,
// ListObjectsV2 and ListObjectVersions, with a scanner written for them, into
// the SDK's own output types. Requests, signing, retries and errors stay the
// SDK's.
//
// The scanner accepts a strict subset of XML: an optional UTF-8 declaration,
// elements with plain ASCII names, simple attributes, text, the five
// predefined entities and numeric character references. For every document of
// that subset it produces what the SDK's deserializer produces. Anything else
// (a comment, CDATA, a processing instruction, a carriage return, a name with
// a prefix, a number or a time it does not read at a glance, a document that
// ends early) makes it give up, and the SDK's deserializer then decodes the
// same bytes: an unusual response costs what it costs today and yields what
// it yields today, error text included. The tests hold the two decoders
// against each other, on recorded responses, on edge cases and by fuzzing.

// FastList is an option of one ListObjectsV2 or ListObjectVersions call (or
// of a whole client) that decodes the response with this file's decoder. It
// does nothing for other operations, and nothing when given twice.
func FastList(o *s3.Options) {
	o.APIOptions = append(o.APIOptions, addListDecoder)
}

// addListDecoder is an s3.Options.APIOptions entry: it puts listDeserializer
// in the place of the SDK's deserializer of the two listing operations.
func addListDecoder(stack *middleware.Stack) error {
	var decode func(body []byte, resp *smithyhttp.Response) (any, bool)
	switch stack.ID() {
	case "ListObjectsV2":
		decode = listObjectsV2Result
	case "ListObjectVersions":
		decode = listObjectVersionsResult
	default:
		return nil
	}
	const id = "OperationDeserializer"
	sdk, ok := stack.Deserialize.Get(id)
	if !ok {
		return nil
	}
	if _, done := sdk.(*listDeserializer); done {
		return nil
	}
	_, err := stack.Deserialize.Swap(id, &listDeserializer{sdk: sdk, decode: decode})
	return err
}

func listObjectsV2Result(body []byte, resp *smithyhttp.Response) (any, bool) {
	out := &s3.ListObjectsV2Output{}
	if !decodeListObjectsV2(body, out) {
		return nil, false
	}
	out.RequestCharged = requestCharged(resp)
	return out, true
}

func listObjectVersionsResult(body []byte, resp *smithyhttp.Response) (any, bool) {
	out := &s3.ListObjectVersionsOutput{}
	if !decodeListObjectVersions(body, out) {
		return nil, false
	}
	out.RequestCharged = requestCharged(resp)
	return out, true
}

// requestCharged is the one header the two outputs carry. Like the SDK it
// trims the header value in place.
func requestCharged(resp *smithyhttp.Response) types.RequestCharged {
	if v := resp.Header.Values("x-amz-request-charged"); len(v) != 0 {
		v[0] = strings.TrimSpace(v[0])
		return types.RequestCharged(v[0])
	}
	return ""
}

// listDeserializer stands where the SDK's deserializer of a listing operation
// stood, under the same ID, and keeps that deserializer for everything it
// does not decode itself.
type listDeserializer struct {
	sdk    middleware.DeserializeMiddleware
	decode func(body []byte, resp *smithyhttp.Response) (result any, ok bool)
}

func (m *listDeserializer) ID() string { return m.sdk.ID() }

func (m *listDeserializer) HandleDeserialize(ctx context.Context, in middleware.DeserializeInput, next middleware.DeserializeHandler) (middleware.DeserializeOutput, middleware.Metadata, error) {
	out, metadata, err := next.HandleDeserialize(ctx, in)
	resp, ok := out.RawResponse.(*smithyhttp.Response)
	if err == nil && ok && resp.Body != nil {
		// Whatever reads the body, this decoder or the SDK's (a page it streams,
		// or an error response it buffers), reads at most the limit of it.
		limit := int64(listWireLimit)
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			limit = int64(listErrorLimit)
		}
		if resp.ContentLength > limit {
			resp.Body.Close()
			return out, metadata, &smithy.DeserializationError{Err: tooLarge(limit)}
		}
		resp.Body = &cappedBody{ReadCloser: resp.Body, left: limit, limit: limit}
	}
	if err != nil || !ok || resp.Body == nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// A failed request or an error response: the SDK's, untouched.
		return m.sdk.HandleDeserialize(ctx, in, answered{out, metadata, err})
	}

	buf := listBufPool.Get().(*[]byte)
	body, complete, rerr := readListBody(resp.Body, (*buf)[:0], resp.ContentLength)
	if complete {
		if result, ok := m.decode(body, resp); ok {
			out.Result = result
			smithyhttp.CloseResponseBody(ctx, resp, false, nil)
			// Nothing of the result points into body: every string is a copy.
			if cap(body) <= listBufKeep {
				*buf = body[:0]
				listBufPool.Put(buf)
			}
			return out, metadata, nil
		}
	}

	// The SDK decodes what was read, followed by what reading ended with: the
	// end of the body, the read error, or the rest of an oversized body.
	var replay io.Reader = bytes.NewReader(body)
	switch {
	case rerr != nil:
		replay = io.MultiReader(replay, failingReader{rerr})
	case !complete:
		replay = io.MultiReader(replay, resp.Body)
	}
	resp.Body = replayBody{Reader: replay, Closer: resp.Body}
	return m.sdk.HandleDeserialize(ctx, in, answered{out, metadata, nil})
}

// answered is the rest of the stack for the SDK's deserializer when the
// request has already been made: it returns that answer.
type answered struct {
	out      middleware.DeserializeOutput
	metadata middleware.Metadata
	err      error
}

func (a answered) HandleDeserialize(context.Context, middleware.DeserializeInput) (middleware.DeserializeOutput, middleware.Metadata, error) {
	return a.out, a.metadata, a.err
}

// replayBody reads the bytes already taken from a response body and closes
// the body itself.
type replayBody struct {
	io.Reader
	io.Closer
}

type failingReader struct{ err error }

func (r failingReader) Read([]byte) (int, error) { return 0, r.err }

// listBodyLimit is the largest response the decoder holds in memory; a page
// of 1,000 keys of the maximum length is under 5 MiB. A larger one is
// streamed by the SDK. Tests lower it.
var listBodyLimit = 16 << 20

// listWireLimit is the most a listing response may send, however it is read:
// more is an error, so that a gateway that never stops cannot fill the memory
// (the SDK would stream it into the result). A page of 1,000 keys is a few
// MiB, so no listing, however many pages it takes, comes near it: the limit is
// per response. listErrorLimit is the same for an error response, which the SDK
// buffers whole. Tests lower them.
var (
	listWireLimit  = 64 << 20
	listErrorLimit = 1 << 20
)

func tooLarge(limit int64) error {
	return fmt.Errorf("storage: listing response is larger than %d bytes", limit)
}

// cappedBody reads its body up to limit bytes and then fails, rather than end
// the body early as io.LimitReader would: a cut page must not read as a whole one.
type cappedBody struct {
	io.ReadCloser
	left, limit int64
	over        bool
}

func (b *cappedBody) Read(p []byte) (int, error) {
	if b.over {
		return 0, tooLarge(b.limit)
	}
	if int64(len(p)) > b.left+1 {
		p = p[:b.left+1] // one byte beyond the limit shows there is more
	}
	n, err := b.ReadCloser.Read(p)
	if int64(n) > b.left {
		n, b.left, b.over = int(b.left), 0, true
		return n, tooLarge(b.limit)
	}
	b.left -= int64(n)
	return n, err
}

// listBufKeep is the largest buffer kept for the next response.
const listBufKeep = 4 << 20

// listBufPool holds the buffers response bodies are read into.
var listBufPool = sync.Pool{New: func() any {
	b := make([]byte, 0, 64<<10)
	return &b
}}

// readListBody reads r to its end into buf. size is the announced length, or
// negative. complete is false when reading failed (err) or stopped at
// listBodyLimit with more to come (err is nil).
func readListBody(r io.Reader, buf []byte, size int64) (body []byte, complete bool, err error) {
	if size >= int64(cap(buf)) && size < int64(listBodyLimit) {
		// One more byte, to see the end without growing, and rounded up so
		// that the next page, a little longer, fits the same buffer.
		const round = 64 << 10
		buf = make([]byte, 0, (size+round)/round*round)
	}
	for {
		if len(buf) == cap(buf) {
			if len(buf) >= listBodyLimit {
				return buf, false, nil
			}
			buf = append(buf, 0)[:len(buf)]
		}
		n, err := r.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		if err == io.EOF {
			return buf, true, nil
		}
		if err != nil {
			return buf, false, err
		}
	}
}

// ---- scanner -----------------------------------------------------------------

// Classes of the bytes of character data.
const (
	xcText = iota // an ordinary ASCII character
	xcLT          // '<' ends the text
	xcAmp         // '&' starts a reference
	xcGT          // '>' must not end "]]>"
	xcHigh        // part of a multi-byte character
	xcBad         // '\r' (XML rewrites it) and characters XML does not allow
)

var xmlClass = func() (t [256]uint8) {
	for c := range t {
		switch {
		case c == '<':
			t[c] = xcLT
		case c == '&':
			t[c] = xcAmp
		case c == '>':
			t[c] = xcGT
		case c >= 0x80:
			t[c] = xcHigh
		case c < 0x20 && c != '\t' && c != '\n':
			t[c] = xcBad
		}
	}
	return t
}()

// xmlScanner reads the subset of XML described at the top of this file from
// b. Every method reports with its last result whether it understood what it
// read; after a false the scanner is not used again.
type xmlScanner struct {
	b       []byte
	i       int
	scratch []byte // the text of a value that had to be rewritten
}

func isNameStart(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || c == '_'
}

func isNameByte(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '_' || c == '.' || c == '-'
}

func isXMLSpace(c byte) bool { return c == ' ' || c == '\n' || c == '\t' }

// inCharRange is the Char production of XML, as encoding/xml checks it.
func inCharRange(r rune) bool {
	return r == 0x09 || r == 0x0A || r == 0x0D ||
		r >= 0x20 && r <= 0xD7FF ||
		r >= 0xE000 && r <= 0xFFFD ||
		r >= 0x10000 && r <= 0x10FFFF
}

// declaration skips an XML declaration at the very start: version 1.0,
// encoding UTF-8, standalone, each at most once.
func (s *xmlScanner) declaration() bool {
	b := s.b
	if !bytes.HasPrefix(b, []byte("<?xml")) {
		return true
	}
	i := len("<?xml")
	var seen [3]bool
	for {
		j := i
		for i < len(b) && isXMLSpace(b[i]) {
			i++
		}
		if i+1 < len(b) && b[i] == '?' && b[i+1] == '>' {
			s.i = i + 2
			return true
		}
		if i == j {
			return false // an attribute needs a space before it
		}
		k := i
		for i < len(b) && 'a' <= b[i] && b[i] <= 'z' {
			i++
		}
		name := b[k:i]
		if i+1 >= len(b) || b[i] != '=' || b[i+1] != '"' && b[i+1] != '\'' {
			return false
		}
		quote := b[i+1]
		i += 2
		k = i
		for i < len(b) && (isNameByte(b[i])) {
			i++
		}
		if i >= len(b) || b[i] != quote {
			return false
		}
		value := b[k:i]
		i++
		var n int
		switch {
		case string(name) == "version" && string(value) == "1.0":
			n = 0
		case string(name) == "encoding" && foldEqual(value, "utf-8"):
			n = 1
		case string(name) == "standalone" && (string(value) == "yes" || string(value) == "no"):
			n = 2
		default:
			return false
		}
		if seen[n] {
			return false
		}
		seen[n] = true
	}
}

// root reads up to and including the start tag of the document element.
func (s *xmlScanner) root() (name []byte, empty, ok bool) {
	if !s.declaration() {
		return nil, false, false
	}
	b, i := s.b, s.i
	for i < len(b) && isXMLSpace(b[i]) {
		i++
	}
	s.i = i
	return s.startTag()
}

// startTag reads the start tag at s.i. empty reports a self-closing tag.
func (s *xmlScanner) startTag() (name []byte, empty, ok bool) {
	b, i := s.b, s.i
	if i+1 >= len(b) || b[i] != '<' || !isNameStart(b[i+1]) {
		return nil, false, false
	}
	start := i + 1
	i += 2
	for i < len(b) && isNameByte(b[i]) {
		i++
	}
	name = b[start:i]
	for {
		for i < len(b) && isXMLSpace(b[i]) {
			i++
		}
		if i >= len(b) {
			return nil, false, false
		}
		switch {
		case b[i] == '>':
			s.i = i + 1
			return name, false, true
		case b[i] == '/':
			if i+1 < len(b) && b[i+1] == '>' {
				s.i = i + 2
				return name, true, true
			}
			return nil, false, false
		}
		// An attribute: name, or prefix:name, then ="value" or ='value'
		// where value is printable ASCII without markup.
		if !isNameStart(b[i]) {
			return nil, false, false
		}
		for i++; i < len(b) && isNameByte(b[i]); i++ {
		}
		if i+1 < len(b) && b[i] == ':' && isNameStart(b[i+1]) {
			for i += 2; i < len(b) && isNameByte(b[i]); i++ {
			}
		}
		for i < len(b) && isXMLSpace(b[i]) {
			i++
		}
		if i >= len(b) || b[i] != '=' {
			return nil, false, false
		}
		for i++; i < len(b) && isXMLSpace(b[i]); i++ {
		}
		if i >= len(b) || b[i] != '"' && b[i] != '\'' {
			return nil, false, false
		}
		quote := b[i]
		for i++; i < len(b) && b[i] != quote; i++ {
			if c := b[i]; c < 0x20 || c > 0x7e || c == '<' || c == '&' {
				return nil, false, false
			}
		}
		if i >= len(b) {
			return nil, false, false
		}
		i++
	}
}

// endTag reads "</name>" at s.i, spelled as the start tag was.
func (s *xmlScanner) endTag(name []byte) bool {
	b, i, n := s.b, s.i, len(name)
	if len(b)-i < n+3 || b[i] != '<' || b[i+1] != '/' || b[i+2+n] != '>' || string(b[i+2:i+2+n]) != string(name) {
		return false
	}
	s.i = i + n + 3
	return true
}

// text reads character data up to the next '<', which it leaves unread, with
// its references replaced. The result is valid until the next call.
func (s *xmlScanner) text() ([]byte, bool) {
	b, i := s.b, s.i
	start := i
	for i < len(b) && xmlClass[b[i]] == xcText {
		i++
	}
	if i < len(b) && b[i] == '<' {
		s.i = i
		return b[start:i], true
	}
	out := append(s.scratch[:0], b[start:i]...)
	for i < len(b) {
		c := b[i]
		switch xmlClass[c] {
		case xcText:
			out = append(out, c)
			i++
		case xcLT:
			s.i, s.scratch = i, out
			return out, true
		case xcGT:
			// "]]>" is an error in text unless a reference interrupts it.
			if i-start >= 2 && b[i-1] == ']' && b[i-2] == ']' {
				return nil, false
			}
			out = append(out, c)
			i++
		case xcAmp:
			r, n := xmlReference(b[i:])
			if n == 0 {
				return nil, false
			}
			out = utf8.AppendRune(out, r)
			i += n
		case xcHigh:
			r, n := utf8.DecodeRune(b[i:])
			if r == utf8.RuneError && n == 1 || !inCharRange(r) {
				return nil, false
			}
			out = append(out, b[i:i+n]...)
			i += n
		default:
			return nil, false
		}
	}
	return nil, false // the document ends inside the text
}

// xmlReference reads the reference at the start of b ("&..."): one of the
// five predefined entities, or a decimal or hexadecimal character reference
// to a character XML allows. n is its length, 0 when it is anything else.
func xmlReference(b []byte) (r rune, n int) {
	switch {
	case bytes.HasPrefix(b, []byte("&quot;")):
		return '"', 6
	case bytes.HasPrefix(b, []byte("&amp;")):
		return '&', 5
	case bytes.HasPrefix(b, []byte("&lt;")):
		return '<', 4
	case bytes.HasPrefix(b, []byte("&gt;")):
		return '>', 4
	case bytes.HasPrefix(b, []byte("&apos;")):
		return '\'', 6
	}
	if len(b) < 4 || b[1] != '#' {
		return 0, 0
	}
	i, base := 2, rune(10)
	if b[2] == 'x' {
		i, base = 3, 16
	}
	start := i
	for ; i < len(b) && i-start < 8; i++ {
		var d rune
		switch c := b[i]; {
		case '0' <= c && c <= '9':
			d = rune(c - '0')
		case base == 16 && 'a' <= c && c <= 'f':
			d = rune(c-'a') + 10
		case base == 16 && 'A' <= c && c <= 'F':
			d = rune(c-'A') + 10
		default:
			d = -1
		}
		if d < 0 {
			break
		}
		if r = r*base + d; r > utf8.MaxRune {
			return 0, 0
		}
	}
	if i == start || i >= len(b) || b[i] != ';' || !inCharRange(r) {
		return 0, 0
	}
	return r, i + 1
}

// child reads on to the next child element of the element named parent, over
// white space. done reports that the end tag of parent was read instead.
func (s *xmlScanner) child(parent []byte) (name []byte, empty, done, ok bool) {
	b, i := s.b, s.i
	for i < len(b) && isXMLSpace(b[i]) {
		i++
	}
	s.i = i
	if i+1 < len(b) && b[i] == '<' && b[i+1] == '/' {
		return nil, false, true, s.endTag(parent)
	}
	name, empty, ok = s.startTag()
	return name, empty, false, ok
}

// value reads the content of an element that holds text only, and its end
// tag. An empty element holds "".
func (s *xmlScanner) value(name []byte, empty bool) ([]byte, bool) {
	if empty {
		return nil, true
	}
	v, ok := s.text()
	if !ok || !s.endTag(name) {
		return nil, false
	}
	return v, true
}

// skip reads past the content and the end tag of an element the caller has
// no use for, checking that it is well formed.
func (s *xmlScanner) skip(name []byte, empty bool) bool {
	if empty {
		return true
	}
	var open [16][]byte
	open[0] = name
	depth := 1
	for {
		if _, ok := s.text(); !ok {
			return false
		}
		if s.i+1 < len(s.b) && s.b[s.i+1] == '/' {
			if !s.endTag(open[depth-1]) {
				return false
			}
			if depth--; depth == 0 {
				return true
			}
			continue
		}
		n, e, ok := s.startTag()
		if !ok {
			return false
		}
		if !e {
			if depth == len(open) {
				return false
			}
			open[depth] = n
			depth++
		}
	}
}

// foldEqual reports whether the ASCII name is want but for the case of its
// letters. For such names that is the SDK's strings.EqualFold.
func foldEqual(name []byte, want string) bool {
	if len(name) != len(want) {
		return false
	}
	for i := 0; i < len(want); i++ {
		a, b := name[i], want[i]
		if 'A' <= a && a <= 'Z' {
			a += 'a' - 'A'
		}
		if 'A' <= b && b <= 'Z' {
			b += 'a' - 'A'
		}
		if a != b {
			return false
		}
	}
	return true
}

// field is the index in names of an element name, or -1.
func field(name []byte, names []string) int {
	for i, n := range names {
		if string(name) == n {
			return i
		}
	}
	for i, n := range names {
		if foldEqual(name, n) {
			return i
		}
	}
	return -1
}

// ---- values --------------------------------------------------------------------

// listInt is strconv.ParseInt(v, 10, 64).
func listInt(v []byte) (int64, bool) {
	if n := len(v); n > 0 && n <= 18 {
		var x int64
		for _, c := range v {
			if c < '0' || c > '9' {
				x = -1
				break
			}
			x = x*10 + int64(c-'0')
		}
		if x >= 0 {
			return x, true
		}
	}
	x, err := strconv.ParseInt(string(v), 10, 64)
	return x, err == nil
}

// listBool is strconv.ParseBool(v).
func listBool(v []byte) (bool, bool) {
	switch string(v) {
	case "true":
		return true, true
	case "false":
		return false, true
	}
	x, err := strconv.ParseBool(string(v))
	return x, err == nil
}

// listTime is the SDK's smithytime.ParseDateTime(v). The form every service
// sends, "2006-01-02T15:04:05Z" with up to nine digits of a fraction, is read
// here; any other goes to that function.
func listTime(v []byte) (time.Time, bool) {
	if t, ok := fastTime(v); ok {
		return t, true
	}
	t, err := smithytime.ParseDateTime(string(v))
	return t, err == nil
}

func fastTime(v []byte) (time.Time, bool) {
	n := len(v)
	if n < 20 || n == 21 || n > 30 || v[4] != '-' || v[7] != '-' || v[10] != 'T' || v[13] != ':' || v[16] != ':' || v[n-1] != 'Z' {
		return time.Time{}, false
	}
	bad := false
	num := func(from, to int) int {
		x := 0
		for _, c := range v[from:to] {
			if c < '0' || c > '9' {
				bad = true
			}
			x = x*10 + int(c-'0')
		}
		return x
	}
	year, month, day := num(0, 4), num(5, 7), num(8, 10)
	hour, min, sec := num(11, 13), num(14, 16), num(17, 19)
	nsec := 0
	if n > 20 {
		if v[19] != '.' {
			return time.Time{}, false
		}
		nsec = num(20, n-1)
		for i := n - 21; i < 9; i++ {
			nsec *= 10
		}
	}
	if bad || month < 1 || month > 12 || day < 1 || day > daysIn(month, year) || hour > 23 || min > 59 || sec > 59 {
		return time.Time{}, false
	}
	return time.Date(year, time.Month(month), day, hour, min, sec, nsec, time.UTC), true
}

func daysIn(month, year int) int {
	switch month {
	case 2:
		if year%4 == 0 && (year%100 != 0 || year%400 == 0) {
			return 29
		}
		return 28
	case 4, 6, 9, 11:
		return 30
	}
	return 31
}

// ---- documents -------------------------------------------------------------------

// listDecoder decodes one listing response.
type listDecoder struct {
	xmlScanner
	// Values that repeat from one entry to the next are stored once.
	storageClass, checksumType, checksumAlg, ownerID, ownerName string
	// What the pointers of the entries point to is allocated in runs, not
	// value by value.
	owners      []ownerSlot
	algs        []types.ChecksumAlgorithm
	prefixSlots []string
	nOwners     int
	nAlgs       int
	// entries and prefixes are how many entries and common prefixes the
	// document seems to hold, known once the first of them has been read.
	entries, prefixes int
}

type ownerSlot struct {
	owner    types.Owner
	id, name string
}

// maxEstimate bounds estimate: a page has at most 1,000 entries.
const maxEstimate = 1024

// estimate is how many elements the size of the one read from start to here
// fit in the rest of the document, itself included.
func (d *listDecoder) estimate(start int) int {
	return min(1+(len(d.b)-d.i)/max(d.i-start, 1), maxEstimate)
}

// run is the length of the next run of slots when used are taken and want
// are expected in all: the rest of them, or as many again as there are.
func run(used, want int) int {
	if used < want {
		return want - used
	}
	return max(used, 16)
}

// nextSlot returns the next free element of *slots, from a new run of size
// elements when the current one is used up. Earlier runs stay where they are:
// pointers into them remain valid.
func nextSlot[T any](slots *[]T, size int) *T {
	if len(*slots) == cap(*slots) {
		*slots = make([]T, 0, size)
	}
	*slots = (*slots)[:len(*slots)+1]
	return &(*slots)[len(*slots)-1]
}

// repeated returns v as a string, the one in *last when it spells the same.
func repeated(last *string, v []byte) string {
	if string(v) != *last {
		*last = string(v)
	}
	return *last
}

func (d *listDecoder) str(name []byte, empty bool) (string, bool) {
	v, ok := d.value(name, empty)
	return string(v), ok
}

func (d *listDecoder) strPtr(dst **string, name []byte, empty bool) bool {
	v, ok := d.value(name, empty)
	if ok {
		s := string(v)
		*dst = &s
	}
	return ok
}

func (d *listDecoder) boolPtr(dst **bool, name []byte, empty bool) bool {
	v, ok := d.value(name, empty)
	if !ok {
		return false
	}
	x, ok := listBool(v)
	if ok {
		*dst = &x
	}
	return ok
}

func (d *listDecoder) int32Ptr(dst **int32, name []byte, empty bool) bool {
	v, ok := d.value(name, empty)
	if !ok {
		return false
	}
	x, ok := listInt(v)
	// A number past 32 bits is left to the SDK, which truncates it.
	if !ok || x < math.MinInt32 || x > math.MaxInt32 {
		return false
	}
	y := int32(x)
	*dst = &y
	return true
}

func (d *listDecoder) repeatedStr(last *string, name []byte, empty bool) (string, bool) {
	v, ok := d.value(name, empty)
	if !ok {
		return "", false
	}
	return repeated(last, v), true
}

func (d *listDecoder) int64Value(name []byte, empty bool) (int64, bool) {
	v, ok := d.value(name, empty)
	if !ok {
		return 0, false
	}
	return listInt(v)
}

func (d *listDecoder) boolValue(name []byte, empty bool) (bool, bool) {
	v, ok := d.value(name, empty)
	if !ok {
		return false, false
	}
	return listBool(v)
}

func (d *listDecoder) timeValue(name []byte, empty bool) (time.Time, bool) {
	v, ok := d.value(name, empty)
	if !ok {
		return time.Time{}, false
	}
	return listTime(v)
}

const (
	ownerID = iota
	ownerDisplayName
)

var ownerNames = []string{ownerID: "ID", ownerDisplayName: "DisplayName"}

func (d *listDecoder) owner(dst **types.Owner, name []byte, empty bool) bool {
	// A second Owner element of one entry adds to the first, as in the SDK;
	// it has no slot of its own.
	var sl *ownerSlot
	if *dst == nil {
		sl = nextSlot(&d.owners, run(d.nOwners, d.entries))
		d.nOwners++
		*dst = &sl.owner
	}
	if empty {
		return true
	}
	o := *dst
	for {
		child, e, done, ok := d.child(name)
		if !ok || done {
			return ok
		}
		switch field(child, ownerNames) {
		case ownerID:
			v, ok := d.repeatedStr(&d.ownerID, child, e)
			if !ok {
				return false
			}
			if sl == nil {
				id := v // a variable of its own: v must not escape for every owner
				o.ID = &id
			} else {
				sl.id = v
				o.ID = &sl.id
			}
		case ownerDisplayName:
			v, ok := d.repeatedStr(&d.ownerName, child, e)
			if !ok {
				return false
			}
			if sl == nil {
				name := v
				o.DisplayName = &name
			} else {
				sl.name = v
				o.DisplayName = &sl.name
			}
		default:
			if !d.skip(child, e) {
				return false
			}
		}
	}
}

const (
	restoreInProgress = iota
	restoreExpiryDate
)

var restoreNames = []string{restoreInProgress: "IsRestoreInProgress", restoreExpiryDate: "RestoreExpiryDate"}

func (d *listDecoder) restoreStatus(dst **types.RestoreStatus, name []byte, empty bool) bool {
	if *dst == nil {
		*dst = &types.RestoreStatus{}
	}
	if empty {
		return true
	}
	r := *dst
	for {
		child, e, done, ok := d.child(name)
		if !ok || done {
			return ok
		}
		switch field(child, restoreNames) {
		case restoreInProgress:
			if !d.boolPtr(&r.IsRestoreInProgress, child, e) {
				return false
			}
		case restoreExpiryDate:
			t, ok := d.timeValue(child, e)
			if !ok {
				return false
			}
			r.RestoreExpiryDate = &t
		default:
			if !d.skip(child, e) {
				return false
			}
		}
	}
}

func (d *listDecoder) checksumAlgorithm(dst *[]types.ChecksumAlgorithm, name []byte, empty bool) bool {
	v, ok := d.repeatedStr(&d.checksumAlg, name, empty)
	if !ok {
		return false
	}
	if *dst != nil {
		*dst = append(*dst, types.ChecksumAlgorithm(v))
		return true
	}
	// The first algorithm of an entry, for most the only one, is a slice of
	// one element of a run. Its capacity is one: appending to it copies.
	if len(d.algs) == cap(d.algs) {
		d.algs = make([]types.ChecksumAlgorithm, 0, run(d.nAlgs, d.entries))
	}
	n := len(d.algs)
	d.algs = append(d.algs, types.ChecksumAlgorithm(v))
	d.nAlgs++
	*dst = d.algs[n : n+1 : n+1]
	return true
}

var prefixNames = []string{"Prefix"}

// commonPrefix decodes the CommonPrefixes element that began at start.
func (d *listDecoder) commonPrefix(dst *[]types.CommonPrefix, start int, name []byte, empty bool) bool {
	var p types.CommonPrefix
	for !empty {
		child, e, done, ok := d.child(name)
		if !ok {
			return false
		}
		if done {
			break
		}
		if field(child, prefixNames) != 0 {
			if !d.skip(child, e) {
				return false
			}
			continue
		}
		v, ok := d.str(child, e)
		if !ok {
			return false
		}
		if p.Prefix == nil {
			p.Prefix = nextSlot(&d.prefixSlots, run(len(*dst), d.prefixes))
		}
		*p.Prefix = v
	}
	if *dst == nil {
		d.prefixes = d.estimate(start)
		*dst = make([]types.CommonPrefix, 0, d.prefixes)
	}
	*dst = append(*dst, p)
	return true
}

const (
	objKey = iota
	objLastModified
	objETag
	objSize
	objStorageClass
	objChecksumAlgorithm
	objChecksumType
	objOwner
	objRestoreStatus
	objVersionID
	objIsLatest
)

// The elements of an entry, the frequent ones first. Contents has the first
// nine, Version all of them.
var objectNames = []string{
	objKey: "Key", objLastModified: "LastModified", objETag: "ETag", objSize: "Size", objStorageClass: "StorageClass",
	objChecksumAlgorithm: "ChecksumAlgorithm", objChecksumType: "ChecksumType", objOwner: "Owner", objRestoreStatus: "RestoreStatus",
	objVersionID: "VersionId", objIsLatest: "IsLatest",
}

// objectSlot holds what the pointers of one Contents entry point to.
type objectSlot struct {
	key, etag string
	size      int64
	modified  time.Time
}

func (d *listDecoder) object(o *types.Object, sl *objectSlot, name []byte) bool {
	for {
		child, e, done, ok := d.child(name)
		if !ok || done {
			return ok
		}
		switch field(child, objectNames[:objRestoreStatus+1]) {
		case objKey:
			if sl.key, ok = d.str(child, e); ok {
				o.Key = &sl.key
			}
		case objLastModified:
			if sl.modified, ok = d.timeValue(child, e); ok {
				o.LastModified = &sl.modified
			}
		case objETag:
			if sl.etag, ok = d.str(child, e); ok {
				o.ETag = &sl.etag
			}
		case objSize:
			if sl.size, ok = d.int64Value(child, e); ok {
				o.Size = &sl.size
			}
		case objStorageClass:
			var v string
			v, ok = d.repeatedStr(&d.storageClass, child, e)
			o.StorageClass = types.ObjectStorageClass(v)
		case objChecksumAlgorithm:
			ok = d.checksumAlgorithm(&o.ChecksumAlgorithm, child, e)
		case objChecksumType:
			var v string
			v, ok = d.repeatedStr(&d.checksumType, child, e)
			o.ChecksumType = types.ChecksumType(v)
		case objOwner:
			ok = d.owner(&o.Owner, child, e)
		case objRestoreStatus:
			ok = d.restoreStatus(&o.RestoreStatus, child, e)
		default:
			ok = d.skip(child, e)
		}
		if !ok {
			return false
		}
	}
}

const (
	v2Contents = iota
	v2CommonPrefixes
	v2Name
	v2Prefix
	v2KeyCount
	v2MaxKeys
	v2Delimiter
	v2EncodingType
	v2IsTruncated
	v2NextContinuationToken
	v2ContinuationToken
	v2StartAfter
)

var v2Names = []string{
	v2Contents: "Contents", v2CommonPrefixes: "CommonPrefixes", v2Name: "Name", v2Prefix: "Prefix", v2KeyCount: "KeyCount",
	v2MaxKeys: "MaxKeys", v2Delimiter: "Delimiter", v2EncodingType: "EncodingType", v2IsTruncated: "IsTruncated",
	v2NextContinuationToken: "NextContinuationToken", v2ContinuationToken: "ContinuationToken", v2StartAfter: "StartAfter",
}

// decodeListObjectsV2 decodes a ListObjectsV2 response body into out, which
// must be empty. It returns false, with out in no particular state, for a
// document outside the subset this file reads.
func decodeListObjectsV2(body []byte, out *s3.ListObjectsV2Output) bool {
	d := listDecoder{xmlScanner: xmlScanner{b: body}, storageClass: string(types.ObjectStorageClassStandard)}
	root, empty, ok := d.root()
	if !ok || empty {
		return ok
	}
	var slots []objectSlot
	for {
		start := d.i
		child, e, done, ok := d.child(root)
		if !ok || done {
			// Like the SDK, nothing is read after the end of the document element.
			return ok
		}
		switch field(child, v2Names) {
		case v2Contents:
			var o types.Object
			if !e {
				ok = d.object(&o, nextSlot(&slots, run(len(out.Contents), d.entries)), child)
			}
			if out.Contents == nil {
				d.entries = d.estimate(start)
				out.Contents = make([]types.Object, 0, d.entries)
			}
			out.Contents = append(out.Contents, o)
		case v2CommonPrefixes:
			ok = d.commonPrefix(&out.CommonPrefixes, start, child, e)
		case v2Name:
			ok = d.strPtr(&out.Name, child, e)
		case v2Prefix:
			ok = d.strPtr(&out.Prefix, child, e)
		case v2KeyCount:
			ok = d.int32Ptr(&out.KeyCount, child, e)
		case v2MaxKeys:
			ok = d.int32Ptr(&out.MaxKeys, child, e)
		case v2Delimiter:
			ok = d.strPtr(&out.Delimiter, child, e)
		case v2EncodingType:
			var v string
			v, ok = d.str(child, e)
			out.EncodingType = types.EncodingType(v)
		case v2IsTruncated:
			ok = d.boolPtr(&out.IsTruncated, child, e)
		case v2NextContinuationToken:
			ok = d.strPtr(&out.NextContinuationToken, child, e)
		case v2ContinuationToken:
			ok = d.strPtr(&out.ContinuationToken, child, e)
		case v2StartAfter:
			ok = d.strPtr(&out.StartAfter, child, e)
		default:
			ok = d.skip(child, e)
		}
		if !ok {
			return false
		}
	}
}

// versionSlot holds what the pointers of one Version entry point to, and
// markerSlot those of a DeleteMarker.
type versionSlot struct {
	key, etag, versionID string
	size                 int64
	modified             time.Time
	latest               bool
}

type markerSlot struct {
	key, versionID string
	modified       time.Time
	latest         bool
}

func (d *listDecoder) version(o *types.ObjectVersion, sl *versionSlot, name []byte) bool {
	for {
		child, e, done, ok := d.child(name)
		if !ok || done {
			return ok
		}
		switch field(child, objectNames) {
		case objKey:
			if sl.key, ok = d.str(child, e); ok {
				o.Key = &sl.key
			}
		case objVersionID:
			if sl.versionID, ok = d.str(child, e); ok {
				o.VersionId = &sl.versionID
			}
		case objIsLatest:
			if sl.latest, ok = d.boolValue(child, e); ok {
				o.IsLatest = &sl.latest
			}
		case objLastModified:
			if sl.modified, ok = d.timeValue(child, e); ok {
				o.LastModified = &sl.modified
			}
		case objETag:
			if sl.etag, ok = d.str(child, e); ok {
				o.ETag = &sl.etag
			}
		case objSize:
			if sl.size, ok = d.int64Value(child, e); ok {
				o.Size = &sl.size
			}
		case objStorageClass:
			var v string
			v, ok = d.repeatedStr(&d.storageClass, child, e)
			o.StorageClass = types.ObjectVersionStorageClass(v)
		case objChecksumAlgorithm:
			ok = d.checksumAlgorithm(&o.ChecksumAlgorithm, child, e)
		case objChecksumType:
			var v string
			v, ok = d.repeatedStr(&d.checksumType, child, e)
			o.ChecksumType = types.ChecksumType(v)
		case objOwner:
			ok = d.owner(&o.Owner, child, e)
		case objRestoreStatus:
			ok = d.restoreStatus(&o.RestoreStatus, child, e)
		default:
			ok = d.skip(child, e)
		}
		if !ok {
			return false
		}
	}
}

func (d *listDecoder) deleteMarker(o *types.DeleteMarkerEntry, sl *markerSlot, name []byte) bool {
	for {
		child, e, done, ok := d.child(name)
		if !ok || done {
			return ok
		}
		switch field(child, objectNames) {
		case objKey:
			if sl.key, ok = d.str(child, e); ok {
				o.Key = &sl.key
			}
		case objVersionID:
			if sl.versionID, ok = d.str(child, e); ok {
				o.VersionId = &sl.versionID
			}
		case objIsLatest:
			if sl.latest, ok = d.boolValue(child, e); ok {
				o.IsLatest = &sl.latest
			}
		case objLastModified:
			if sl.modified, ok = d.timeValue(child, e); ok {
				o.LastModified = &sl.modified
			}
		case objOwner:
			ok = d.owner(&o.Owner, child, e)
		default:
			ok = d.skip(child, e)
		}
		if !ok {
			return false
		}
	}
}

const (
	lvVersion = iota
	lvDeleteMarker
	lvCommonPrefixes
	lvName
	lvPrefix
	lvKeyMarker
	lvVersionIDMarker
	lvNextKeyMarker
	lvNextVersionIDMarker
	lvMaxKeys
	lvDelimiter
	lvEncodingType
	lvIsTruncated
)

var lvNames = []string{
	lvVersion: "Version", lvDeleteMarker: "DeleteMarker", lvCommonPrefixes: "CommonPrefixes", lvName: "Name", lvPrefix: "Prefix",
	lvKeyMarker: "KeyMarker", lvVersionIDMarker: "VersionIdMarker", lvNextKeyMarker: "NextKeyMarker",
	lvNextVersionIDMarker: "NextVersionIdMarker", lvMaxKeys: "MaxKeys", lvDelimiter: "Delimiter",
	lvEncodingType: "EncodingType", lvIsTruncated: "IsTruncated",
}

// decodeListObjectVersions is decodeListObjectsV2 for ListObjectVersions.
func decodeListObjectVersions(body []byte, out *s3.ListObjectVersionsOutput) bool {
	d := listDecoder{xmlScanner: xmlScanner{b: body}, storageClass: string(types.ObjectVersionStorageClassStandard)}
	root, empty, ok := d.root()
	if !ok || empty {
		return ok
	}
	var slots []versionSlot
	var markerSlots []markerSlot
	for {
		start := d.i
		child, e, done, ok := d.child(root)
		if !ok || done {
			return ok
		}
		switch field(child, lvNames) {
		case lvVersion:
			var o types.ObjectVersion
			if !e {
				ok = d.version(&o, nextSlot(&slots, run(len(out.Versions), d.entries)), child)
			}
			if out.Versions == nil {
				d.entries = d.estimate(start)
				out.Versions = make([]types.ObjectVersion, 0, d.entries)
			}
			out.Versions = append(out.Versions, o)
		case lvDeleteMarker:
			// How many of the entries are delete markers is anyone's guess:
			// their slice and their slots grow as they come.
			var o types.DeleteMarkerEntry
			if !e {
				ok = d.deleteMarker(&o, nextSlot(&markerSlots, run(len(out.DeleteMarkers), 0)), child)
			}
			if out.DeleteMarkers == nil {
				out.DeleteMarkers = make([]types.DeleteMarkerEntry, 0, 16)
			}
			out.DeleteMarkers = append(out.DeleteMarkers, o)
		case lvCommonPrefixes:
			ok = d.commonPrefix(&out.CommonPrefixes, start, child, e)
		case lvName:
			ok = d.strPtr(&out.Name, child, e)
		case lvPrefix:
			ok = d.strPtr(&out.Prefix, child, e)
		case lvKeyMarker:
			ok = d.strPtr(&out.KeyMarker, child, e)
		case lvVersionIDMarker:
			ok = d.strPtr(&out.VersionIdMarker, child, e)
		case lvNextKeyMarker:
			ok = d.strPtr(&out.NextKeyMarker, child, e)
		case lvNextVersionIDMarker:
			ok = d.strPtr(&out.NextVersionIdMarker, child, e)
		case lvMaxKeys:
			ok = d.int32Ptr(&out.MaxKeys, child, e)
		case lvDelimiter:
			ok = d.strPtr(&out.Delimiter, child, e)
		case lvEncodingType:
			var v string
			v, ok = d.str(child, e)
			out.EncodingType = types.EncodingType(v)
		case lvIsTruncated:
			ok = d.boolPtr(&out.IsTruncated, child, e)
		default:
			ok = d.skip(child, e)
		}
		if !ok {
			return false
		}
	}
}
