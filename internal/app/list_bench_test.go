package app

// Listing benchmarks. The client side is measured against replayHTTP, an
// aws.HTTPClient that answers ListObjectsV2 without a socket and without
// allocating per key: what a benchmark then reports (allocs, bytes, CPU
// profile) is the client alone (SDK middleware stack, signing, XML decoding,
// Pail's conversion), and with replayHTTP.delay what the round trips cost.
//
//	PAIL_BENCH_SIZES=10000,100000,1000000 go test ./internal/app -run '^$' -bench 'List|FolderSize|PageSDK' -benchmem

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/DejavuMoe/Pail/internal/s3test"
	"github.com/DejavuMoe/Pail/internal/storage"
)

// ---- replay transport ------------------------------------------------------

const (
	rpBucket = "bench"
	rpPrefix = "data/"
)

// Key styles of the replayed bucket.
const (
	rpPlain  = iota // only characters S3 leaves alone under encoding-type=url
	rpEscape        // spaces, parentheses and a non-ASCII letter: every key needs decoding
)

// replayHTTP is an in-memory S3 that only lists. Keys are a pure function of
// their index, so a page is rendered on request into a pooled buffer.
type replayHTTP struct {
	n      int // objects
	perDir int // objects per folder below rpPrefix; 0 = all directly in rpPrefix
	style  int
	extras bool          // per object ChecksumAlgorithm and ChecksumType, as AWS sends since 2025
	slash  bool          // encode "/" as %2F, as internal/s3test does (AWS and MinIO do not)
	delay  time.Duration // per request, to model the round trip

	reqs atomic.Int64
	wire atomic.Int64
	pool sync.Pool
}

type replayBody struct {
	rp  *replayHTTP
	buf []byte
	off int
}

func (b *replayBody) Read(p []byte) (int, error) {
	if b.off >= len(b.buf) {
		return 0, io.EOF
	}
	n := copy(p, b.buf[b.off:])
	b.off += n
	return n, nil
}

func (b *replayBody) Close() error {
	if b.rp != nil {
		rp := b.rp
		b.rp = nil
		rp.pool.Put(b)
	}
	return nil
}

var replayHeader = http.Header{"Content-Type": {"application/xml"}, "X-Amz-Request-Id": {"REPLAY"}}

func (r *replayHTTP) dirs() int {
	if r.perDir <= 0 {
		return 0
	}
	return (r.n + r.perDir - 1) / r.perDir
}

func appendPad(dst []byte, v, width int) []byte {
	var tmp [20]byte
	s := strconv.AppendInt(tmp[:0], int64(v), 10)
	for i := len(s); i < width; i++ {
		dst = append(dst, '0')
	}
	return append(dst, s...)
}

// appendKey appends the key of object i as it travels in the XML.
func (r *replayHTTP) appendKey(dst []byte, i int) []byte {
	sl := "/"
	if r.slash {
		sl = "%2F"
	}
	dst = append(dst, "data"...)
	dst = append(dst, sl...)
	if r.perDir > 0 {
		dst = append(dst, 'd')
		dst = appendPad(dst, i/r.perDir, 4)
		dst = append(dst, sl...)
	}
	if r.style == rpEscape {
		dst = append(dst, "My+Report+%28final%29+"...)
		dst = appendPad(dst, i, 9)
		dst = append(dst, "+%C3%BC.parquet"...)
		return dst
	}
	dst = append(dst, "report-2024-"...)
	dst = appendPad(dst, i, 9)
	return append(dst, ".parquet"...)
}

// key is the decoded key of object i.
func (r *replayHTTP) key(i int) string {
	k, err := url.QueryUnescape(string(r.appendKey(nil, i)))
	if err != nil {
		panic(err)
	}
	return k
}

const hexDigits = "0123456789abcdef"

func (r *replayHTTP) appendObject(dst []byte, i int) []byte {
	dst = append(dst, "<Contents><Key>"...)
	dst = r.appendKey(dst, i)
	dst = append(dst, "</Key><LastModified>2024-05-"...)
	dst = appendPad(dst, 1+i%28, 2)
	dst = append(dst, 'T')
	dst = appendPad(dst, i/3600%24, 2)
	dst = append(dst, ':')
	dst = appendPad(dst, i/60%60, 2)
	dst = append(dst, ':')
	dst = appendPad(dst, i%60, 2)
	dst = append(dst, ".000Z</LastModified><ETag>&quot;"...)
	h := uint64(i)*0x9E3779B97F4A7C15 + 0x1234567
	for j := 0; j < 32; j++ {
		dst = append(dst, hexDigits[h&15])
		h = h>>4 | h<<60
		if j == 15 {
			h *= 0xD6E8FEB86659FD93
		}
	}
	dst = append(dst, "&quot;</ETag>"...)
	if r.extras {
		dst = append(dst, "<ChecksumAlgorithm>CRC64NVME</ChecksumAlgorithm><ChecksumType>FULL_OBJECT</ChecksumType>"...)
	}
	dst = append(dst, "<Size>"...)
	dst = strconv.AppendInt(dst, int64(i)*7919%50_000_000, 10)
	return append(dst, "</Size><StorageClass>STANDARD</StorageClass></Contents>"...)
}

// Do answers GET /bench?list-type=2. The continuation token is the index of
// the next entry.
func (r *replayHTTP) Do(req *http.Request) (*http.Response, error) {
	if r.delay > 0 {
		select {
		case <-time.After(r.delay):
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
	}
	r.reqs.Add(1)
	q := req.URL.Query()
	if q.Get("list-type") != "2" {
		return nil, fmt.Errorf("replay: unexpected request %s %s", req.Method, req.URL)
	}
	prefix, delim := q.Get("prefix"), q.Get("delimiter")
	max := 1000
	if v := q.Get("max-keys"); v != "" {
		if m, err := strconv.Atoi(v); err == nil && m < max {
			max = m
		}
	}
	from := 0
	if t := q.Get("continuation-token"); t != "" {
		from, _ = strconv.Atoi(t)
	}
	b, _ := r.pool.Get().(*replayBody)
	if b == nil {
		b = &replayBody{}
	}
	b.rp, b.off = r, 0
	dst := b.buf[:0]
	dst = append(dst, `<?xml version="1.0" encoding="UTF-8"?>`+"\n"+`<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>bench</Name><Prefix>`...)
	dst = append(dst, strings.ReplaceAll(url.QueryEscape(prefix), "%2F", "/")...)
	dst = append(dst, "</Prefix>"...)

	// The entries of this listing are the half-open index range [lo, hi): objects,
	// or, for a delimiter listing above the folders, the folders themselves.
	lo, hi, folders := 0, r.n, false
	switch {
	case prefix == rpPrefix && delim == "/" && r.perDir > 0:
		hi, folders = r.dirs(), true
	case prefix == rpPrefix || prefix == "":
	case r.perDir > 0 && strings.HasPrefix(prefix, rpPrefix+"d") && strings.HasSuffix(prefix, "/"):
		d, err := strconv.Atoi(prefix[len(rpPrefix)+1 : len(prefix)-1])
		if err != nil {
			return nil, fmt.Errorf("replay: bad prefix %q", prefix)
		}
		lo, hi = d*r.perDir, min((d+1)*r.perDir, r.n)
	default:
		lo, hi = 0, 0
	}
	if from < lo {
		from = lo
	}
	to := min(from+max, hi)
	dst = append(dst, "<KeyCount>"...)
	dst = strconv.AppendInt(dst, int64(max0(to-from)), 10)
	dst = append(dst, "</KeyCount><MaxKeys>1000</MaxKeys>"...)
	if delim != "" {
		dst = append(dst, "<Delimiter>/</Delimiter>"...)
	}
	dst = append(dst, "<EncodingType>url</EncodingType><IsTruncated>"...)
	if to < hi {
		dst = append(dst, "true</IsTruncated><NextContinuationToken>"...)
		dst = strconv.AppendInt(dst, int64(to), 10)
		dst = append(dst, "</NextContinuationToken>"...)
	} else {
		dst = append(dst, "false</IsTruncated>"...)
	}
	for i := from; i < to; i++ {
		if folders {
			dst = append(dst, "<CommonPrefixes><Prefix>data/d"...)
			dst = appendPad(dst, i, 4)
			dst = append(dst, "/</Prefix></CommonPrefixes>"...)
			continue
		}
		dst = r.appendObject(dst, i)
	}
	dst = append(dst, "</ListBucketResult>"...)
	b.buf = dst
	r.wire.Add(int64(len(dst)))
	return &http.Response{
		Status: "200 OK", StatusCode: 200, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: replayHeader, Body: b, ContentLength: int64(len(dst)), Request: req,
	}, nil
}

func max0(v int) int {
	if v < 0 {
		return 0
	}
	return v
}

// ---- environment ---------------------------------------------------------------

// replayEnv is a Service whose one account talks to hc instead of a socket.
func replayEnv(tb testing.TB, hc aws.HTTPClient) (*Service, Location, *storage.Client) {
	tb.Helper()
	s := newTestService(tb, nil)
	acc, err := s.SaveAccount(staticAccount("replay", "http://replay.invalid"), &Secrets{SecretAccessKey: "sk"})
	if err != nil {
		tb.Fatal(err)
	}
	ctx := context.Background()
	e, err := s.entry(ctx, acc.ID)
	if err != nil {
		tb.Fatal(err)
	}
	cfg := e.cfg
	cfg.HTTPClient = hc
	c, err := storage.New(ctx, cfg)
	if err != nil {
		tb.Fatal(err)
	}
	e.mu.Lock()
	e.st = c
	e.mu.Unlock()
	return s, Location{AccountID: acc.ID, Bucket: rpBucket, Prefix: rpPrefix}, c
}

func benchSizes() []int {
	v := os.Getenv("PAIL_BENCH_SIZES")
	if v == "" {
		v = "10000,100000"
	}
	var out []int
	for _, f := range strings.Split(v, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(f))
		if err != nil {
			panic(err)
		}
		out = append(out, n)
	}
	return out
}

func sizeName(n int) string {
	switch {
	case n >= 1_000_000 && n%1_000_000 == 0:
		return fmt.Sprintf("%dM", n/1_000_000)
	case n >= 1000 && n%1000 == 0:
		return fmt.Sprintf("%dk", n/1000)
	}
	return strconv.Itoa(n)
}

// perKey reports the per-key figures of a benchmark that handled keys keys per
// iteration: time, mallocs and bytes allocated (process wide).
type perKey struct {
	b      *testing.B
	m0     runtime.MemStats
	keys   int
	reqs   func() int64
	wire   func() int64
	r0, w0 int64
}

func startPerKey(b *testing.B, keys int, rp *replayHTTP) *perKey {
	p := &perKey{b: b, keys: keys}
	if rp != nil {
		p.reqs, p.wire = rp.reqs.Load, rp.wire.Load
		p.r0, p.w0 = p.reqs(), p.wire()
	}
	b.ReportAllocs()
	runtime.GC()
	runtime.ReadMemStats(&p.m0)
	b.ResetTimer()
	return p
}

func (p *perKey) stop() {
	p.b.StopTimer()
	var m1 runtime.MemStats
	runtime.ReadMemStats(&m1)
	keys := float64(p.b.N) * float64(p.keys)
	p.b.ReportMetric(float64(p.b.Elapsed().Nanoseconds())/keys, "ns/key")
	p.b.ReportMetric(float64(m1.Mallocs-p.m0.Mallocs)/keys, "allocs/key")
	p.b.ReportMetric(float64(m1.TotalAlloc-p.m0.TotalAlloc)/keys, "B/key")
	if p.reqs != nil {
		p.b.ReportMetric(float64(p.reqs()-p.r0)/float64(p.b.N), "requests/op")
		p.b.ReportMetric(float64(p.wire()-p.w0)/keys, "wireB/key")
	}
}

// listAll pages through List and returns how many entries came back.
func listAll(tb testing.TB, s *Service, loc Location, flat bool) int {
	ctx := context.Background()
	tok, got := "", 0
	for {
		page, err := s.List(ctx, loc, ListOptions{Flat: flat, Token: tok})
		if err != nil {
			tb.Fatal(err)
		}
		got += len(page.Entries)
		if page.NextToken == "" {
			return got
		}
		tok = page.NextToken
	}
}

// ---- end to end: Service.List, FolderSize ---------------------------------------

// BenchmarkListFlat is `pail ls -r` and the desktop's flat view without their
// output: every page of a prefix through Service.List.
func BenchmarkListFlat(b *testing.B) {
	for _, n := range benchSizes() {
		b.Run(sizeName(n), func(b *testing.B) {
			rp := &replayHTTP{n: n}
			s, loc, _ := replayEnv(b, rp)
			p := startPerKey(b, n, rp)
			for b.Loop() {
				if got := listAll(b, s, loc, true); got != n {
					b.Fatalf("listed %d of %d", got, n)
				}
			}
			p.stop()
		})
	}
}

// BenchmarkListFlatVariants shows what the shape of the response costs: keys
// that need URL decoding, the per-object checksum elements of AWS, and the
// "%2F" that only the test fixture sends.
func BenchmarkListFlatVariants(b *testing.B) {
	const n = 10000
	for _, v := range []struct {
		name string
		rp   *replayHTTP
	}{
		{"plain", &replayHTTP{n: n}},
		{"escaped-keys", &replayHTTP{n: n, style: rpEscape}},
		{"aws-checksums", &replayHTTP{n: n, extras: true}},
		{"slash-as-%2F", &replayHTTP{n: n, slash: true}},
	} {
		b.Run(v.name, func(b *testing.B) {
			s, loc, _ := replayEnv(b, v.rp)
			p := startPerKey(b, n, v.rp)
			for b.Loop() {
				if got := listAll(b, s, loc, true); got != n {
					b.Fatalf("listed %d of %d", got, n)
				}
			}
			p.stop()
		})
	}
}

// BenchmarkListFolder is the desktop's folder view of one folder with n
// objects directly in it (delimiter "/").
func BenchmarkListFolder(b *testing.B) {
	for _, n := range benchSizes() {
		b.Run(sizeName(n), func(b *testing.B) {
			rp := &replayHTTP{n: n}
			s, loc, _ := replayEnv(b, rp)
			p := startPerKey(b, n, rp)
			for b.Loop() {
				if got := listAll(b, s, loc, false); got != n {
					b.Fatalf("listed %d of %d", got, n)
				}
			}
			p.stop()
		})
	}
}

// BenchmarkFolderSize is `pail du` and the desktop's "Calculate size".
func BenchmarkFolderSize(b *testing.B) {
	for _, n := range benchSizes() {
		b.Run(sizeName(n), func(b *testing.B) {
			rp := &replayHTTP{n: n}
			s, loc, _ := replayEnv(b, rp)
			p := startPerKey(b, n, rp)
			for b.Loop() {
				est, err := s.FolderSize(context.Background(), loc, nil)
				if err != nil || est.Objects != n {
					b.Fatalf("%+v %v", est, err)
				}
			}
			p.stop()
		})
	}
}

// BenchmarkFolderSizeLatency is FolderSize of 100,000 objects when a request
// takes 20ms, as on a link to a distant region: all in one folder ("flat"),
// or in sub-folders of the given size. With one bulk worker every request
// follows the one before; with more, a few large sub-folders are listed at
// the same time. requests/op is what the speed costs.
//
//	go test ./internal/app -run '^$' -bench FolderSizeLatency -benchtime 1x
func BenchmarkFolderSizeLatency(b *testing.B) {
	const n = 100_000
	for _, perDir := range []int{0, 50_000, 10_000, 3125, 1000, 500, 100, 10} {
		for _, workers := range []int{1, 8} {
			name := "flat"
			if perDir > 0 {
				name = fmt.Sprintf("%dx%d", n/perDir, perDir)
			}
			b.Run(fmt.Sprintf("%s/workers=%d", name, workers), func(b *testing.B) {
				rp := &replayHTTP{n: n, perDir: perDir, delay: 20 * time.Millisecond}
				s, loc, _ := replayEnv(b, rp)
				st := s.Settings()
				st.BulkWorkers = workers
				if err := s.SaveSettings(st); err != nil {
					b.Fatal(err)
				}
				p := startPerKey(b, n, rp)
				for b.Loop() {
					est, err := s.FolderSize(context.Background(), loc, nil)
					if err != nil || est.Objects != n {
						b.Fatalf("%+v %v", est, err)
					}
				}
				p.stop()
			})
		}
	}
}

// BenchmarkSyncListRemote is the remote side of a sync preview.
func BenchmarkSyncListRemote(b *testing.B) {
	for _, n := range benchSizes() {
		b.Run(sizeName(n), func(b *testing.B) {
			rp := &replayHTTP{n: n}
			_, loc, c := replayEnv(b, rp)
			p := startPerKey(b, n, rp)
			for b.Loop() {
				out, err := syListRemote(context.Background(), c, loc)
				if err != nil || len(out) != n {
					b.Fatalf("%d %v", len(out), err)
				}
			}
			p.stop()
		})
	}
}

// BenchmarkPageSDK is one ListObjectsV2 call of 1,000 keys as Service.List
// makes it, and one of a single key: what a request costs before any key is
// decoded. BenchmarkListPage of internal/storage holds the same call against
// the SDK's own decoder.
func BenchmarkPageSDK(b *testing.B) {
	for _, n := range []int{1, 1000} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			rp := &replayHTTP{n: n}
			_, _, c := replayEnv(b, rp)
			in := &s3.ListObjectsV2Input{Bucket: aws.String(rpBucket), Prefix: aws.String(rpPrefix), MaxKeys: aws.Int32(1000), EncodingType: types.EncodingTypeUrl}
			p := startPerKey(b, n, rp)
			for b.Loop() {
				out, err := c.S3().ListObjectsV2(context.Background(), in, storage.FastList)
				if err != nil || len(out.Contents) != n {
					b.Fatal(err)
				}
			}
			p.stop()
		})
	}
}

// ---- sanity ----------------------------------------------------------------------

// TestReplayMatchesFixture pins that the replay transport and the fixture give
// Service.List the same entries for the same keys (sizes, times and ETags are
// the transport's own).
func TestReplayMatchesFixture(t *testing.T) {
	for _, style := range []int{rpPlain, rpEscape} {
		rp := &replayHTTP{n: 2500, style: style}
		s, loc, _ := replayEnv(t, rp)
		srv := s3test.New()
		t.Cleanup(srv.Close)
		acc, err := s.SaveAccount(staticAccount("mem", srv.URL), &Secrets{SecretAccessKey: "sk"})
		if err != nil {
			t.Fatal(err)
		}
		srv.CreateBucket(rpBucket, false)
		for i := 0; i < rp.n; i++ {
			srv.PutObject(rpBucket, rp.key(i), nil, "", nil)
		}
		floc := Location{AccountID: acc.ID, Bucket: rpBucket, Prefix: rpPrefix}
		for _, flat := range []bool{true, false} {
			var a, f []Entry
			for _, x := range []struct {
				loc Location
				dst *[]Entry
			}{{loc, &a}, {floc, &f}} {
				tok := ""
				for {
					pg, err := s.List(context.Background(), x.loc, ListOptions{Flat: flat, Token: tok})
					if err != nil {
						t.Fatal(err)
					}
					*x.dst = append(*x.dst, pg.Entries...)
					if tok = pg.NextToken; tok == "" {
						break
					}
				}
			}
			if len(a) != rp.n || len(f) != rp.n {
				t.Fatalf("style %d flat %t: replay %d, fixture %d entries", style, flat, len(a), len(f))
			}
			for i := range a {
				if a[i].Key != f[i].Key || a[i].Name != f[i].Name || a[i].Folder != f[i].Folder || a[i].StorageClass != f[i].StorageClass {
					t.Fatalf("style %d flat %t entry %d: replay %+v, fixture %+v", style, flat, i, a[i], f[i])
				}
				if a[i].Modified.IsZero() || len(a[i].ETag) != 34 || a[i].ETag[0] != '"' {
					t.Fatalf("entry %d: %+v", i, a[i])
				}
			}
		}
	}
}
