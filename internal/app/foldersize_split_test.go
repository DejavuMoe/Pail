package app

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DejavuMoe/Pail/internal/s3test"
)

// sizeRequests counts the listing requests the fixture saw: all of them, and
// those with a delimiter.
func sizeRequests(e *s3Env) (all, delimited int) {
	for _, r := range e.srv.Requests() {
		q, _ := url.ParseQuery(r.RawQuery)
		if q.Get("list-type") != "2" {
			continue
		}
		all++
		if q.Get("delimiter") != "" {
			delimited++
		}
	}
	return all, delimited
}

// goroutineName is "goroutine N " of the caller.
func goroutineName() string {
	b := make([]byte, 64)
	b = b[:runtime.Stack(b, false)]
	return string(b[:bytes.IndexByte(b, '[')])
}

// sizeTree fills bucket b with a folder "big/" of a few large sub-folders,
// and returns what FolderSize must find below it.
func sizeTree(e *s3Env) (want Estimate) {
	e.srv.CreateBucket("b", false)
	put := func(key string, n int) {
		e.srv.PutObject("b", key, make([]byte, n), "", nil)
		if strings.HasPrefix(key, "big/") {
			want.Objects++
			want.Bytes += int64(n)
		}
	}
	put("big/", 0)
	put("big/readme.txt", 5)
	put("big/zz last", 7)
	for _, f := range []string{"2021", "2022", "ü ñ+%", "z"} {
		for i := range 35 {
			put(fmt.Sprintf("big/%s/%03d.bin", f, i), i+1)
		}
	}
	put("big/2022/deep/", 0)
	put("big/2022/deep/er/x", 100)
	put("big", 3)
	put("bigger/outside", 999)
	return want
}

// A folder whose first page lies in one of a few sub-folders is listed
// sub-folder by sub-folder: the same total, reported page by page on the
// calling goroutine, for a bounded number of requests more.
func TestFolderSizeListsLargeSubfoldersTogether(t *testing.T) {
	e := newS3Env(t)
	want := sizeTree(e)
	bkSetPage(t, 10)
	sequential := (want.Objects + 9) / 10

	e.srv.ResetRequests()
	self := goroutineName()
	var steps []Estimate
	est, err := e.s.FolderSize(testCtx(t), e.loc("b", "big/"), func(p Estimate) {
		if g := goroutineName(); g != self {
			t.Errorf("progress on %s, FolderSize was called on %s", g, self)
		}
		steps = append(steps, p)
	})
	if err != nil || est != want {
		t.Fatalf("FolderSize = %+v, %v; want %+v", est, err, want)
	}
	for i := 1; i < len(steps); i++ {
		if steps[i].Objects <= steps[i-1].Objects || steps[i].Bytes < steps[i-1].Bytes {
			t.Fatalf("progress goes back: %+v", steps)
		}
	}
	if len(steps) < 4 || steps[len(steps)-1] != est {
		t.Fatalf("progress %+v", steps)
	}
	all, delimited := sizeRequests(e)
	if delimited != 1 {
		t.Fatalf("%d delimiter listings, want 1", delimited)
	}
	// The first page, the sub-folders, and a last page for each of the four.
	if all <= sequential || all > sequential+2+4 {
		t.Fatalf("%d requests, one after another takes %d", all, sequential)
	}

	// With one bulk worker nothing changes: a request after another.
	bkWorkersSetting(t, e, 1)
	e.srv.ResetRequests()
	if est, err := e.s.FolderSize(testCtx(t), e.loc("b", "big/"), nil); err != nil || est != want {
		t.Fatalf("one worker: %+v, %v", est, err)
	}
	if all, delimited := sizeRequests(e); all != sequential || delimited != 0 {
		t.Fatalf("one worker: %d requests, %d with a delimiter; want %d, 0", all, delimited, sequential)
	}
}

// Folders that would cost many requests to list on their own are listed as
// before: many small sub-folders without one request more, and more than
// folderSizeSplit sub-folders or a folder of plain objects with one.
func TestFolderSizeKeepsToOneListing(t *testing.T) {
	for _, c := range []struct {
		name  string
		key   func(i int) string
		n     int
		extra int
	}{
		{"small sub-folders", func(i int) string { return fmt.Sprintf("f/%03d/%d", i/3, i) }, 120, 0},
		{"too many sub-folders", func(i int) string { return fmt.Sprintf("f/%03d/%03d", i/12, i) }, 12 * (folderSizeSplit + 1), 1},
		{"one sub-folder", func(i int) string { return fmt.Sprintf("f/only/%03d", i) }, 45, 1},
		{"no sub-folders", func(i int) string { return fmt.Sprintf("f/%03d", i) }, 45, 1},
		{"one page", func(i int) string { return fmt.Sprintf("f/%d/%d", i%2, i) }, 10, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newS3Env(t)
			e.srv.CreateBucket("b", false)
			for i := range c.n {
				e.srv.PutObject("b", c.key(i), []byte("xy"), "", nil)
			}
			bkSetPage(t, 10)
			e.srv.ResetRequests()
			est, err := e.s.FolderSize(testCtx(t), e.loc("b", "f/"), nil)
			if err != nil || est != (Estimate{Objects: c.n, Bytes: int64(2 * c.n)}) {
				t.Fatalf("FolderSize = %+v, %v", est, err)
			}
			all, _ := sizeRequests(e)
			if want := (c.n+9)/10 + c.extra; all != want {
				t.Fatalf("%d requests, want %d", all, want)
			}
		})
	}
}

// A sub-folder that cannot be listed fails the whole size with its own error,
// not with the cancellation that ends the other listings; a sub-folder
// listing that cannot be asked for leaves the plain listing.
func TestFolderSizeFailuresWhileSplit(t *testing.T) {
	e := newS3Env(t)
	want := sizeTree(e)
	bkSetPage(t, 10)
	loc := e.loc("b", "big/")

	e.srv.Inject(func(r *http.Request) *s3test.Fault {
		q := r.URL.Query()
		if q.Get("prefix") == "big/2022/" && q.Get("continuation-token") != "" {
			return &s3test.Fault{Status: 403, Code: "AccessDenied", Message: "no"}
		}
		return nil
	})
	if _, err := e.s.FolderSize(testCtx(t), loc, nil); !IsKind(err, ErrAccessDenied) {
		t.Fatalf("a sub-folder is denied: %v", err)
	}

	e.srv.Inject(func(r *http.Request) *s3test.Fault {
		if r.URL.Query().Get("delimiter") != "" {
			return &s3test.Fault{Status: 403, Code: "AccessDenied", Message: "no"}
		}
		return nil
	})
	e.srv.ResetRequests()
	if est, err := e.s.FolderSize(testCtx(t), loc, nil); err != nil || est != want {
		t.Fatalf("the delimiter listing is denied: %+v, %v", est, err)
	}
	e.srv.Inject(nil)

	// Canceled while the sub-folders are listed.
	ctx, cancel := context.WithCancel(testCtx(t))
	calls := 0
	_, err := e.s.FolderSize(ctx, loc, func(Estimate) {
		if calls++; calls == 3 {
			cancel()
		}
	})
	if !IsKind(err, ErrCanceled) {
		t.Fatalf("canceled: %v", err)
	}
}

// gaugeHTTP is a replayHTTP that knows how many requests were in flight at
// most, and can answer the delimiter listing itself.
type gaugeHTTP struct {
	replayHTTP
	delimited func() string // the body of a delimiter listing, when not nil

	mu             sync.Mutex
	inFlight, peak int
	probes         int
}

func (g *gaugeHTTP) Do(req *http.Request) (*http.Response, error) {
	g.mu.Lock()
	g.inFlight++
	g.peak = max(g.peak, g.inFlight)
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		g.inFlight--
		g.mu.Unlock()
	}()
	if req.URL.Query().Get("delimiter") != "" {
		g.mu.Lock()
		g.probes++
		g.mu.Unlock()
		if g.delimited != nil {
			g.reqs.Add(1)
			return &http.Response{
				Status: "200 OK", StatusCode: 200, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
				Header: replayHeader, Body: io.NopCloser(strings.NewReader(g.delimited())), Request: req,
			}, nil
		}
	}
	// A page takes a moment, as it does from a service: requests that are made
	// at the same time are then in flight together on a slow machine too.
	time.Sleep(5 * time.Millisecond)
	return g.replayHTTP.Do(req)
}

// No more requests are in flight than the bulk workers of the settings, and
// never more than folderSizeListers.
func TestFolderSizeBoundsItsRequests(t *testing.T) {
	for _, c := range []struct{ workers, most int }{{3, 3}, {8, folderSizeListers}, {64, folderSizeListers}} {
		g := &gaugeHTTP{replayHTTP: replayHTTP{n: 24_000, perDir: 2000, delay: 2 * time.Millisecond}}
		s, loc, _ := replayEnv(t, g)
		st := s.Settings()
		st.BulkWorkers = c.workers
		if err := s.SaveSettings(st); err != nil {
			t.Fatal(err)
		}
		est, err := s.FolderSize(testCtx(t), loc, nil)
		if err != nil || est.Objects != g.n {
			t.Fatalf("%d workers: %+v, %v", c.workers, est, err)
		}
		if g.peak < 2 || g.peak > c.most {
			t.Fatalf("%d workers: %d requests in flight, want 2 to %d", c.workers, g.peak, c.most)
		}
		// The first page, the twelve sub-folders, and two pages for each.
		if got := g.reqs.Load(); got != 2+12*2 {
			t.Fatalf("%d workers: %d requests", c.workers, got)
		}
	}
}

// A delimiter listing that is not one (a service that ignores the delimiter,
// names a folder twice, or one that is not directly below the prefix) is not
// built on: the folder is listed as before.
func TestFolderSizeDistrustsOddSubfolderListings(t *testing.T) {
	const head = `<?xml version="1.0" encoding="UTF-8"?><ListBucketResult><Name>bench</Name><Prefix>data/</Prefix><Delimiter>/</Delimiter><IsTruncated>false</IsTruncated>`
	folder := func(p string) string { return "<CommonPrefixes><Prefix>" + p + "</Prefix></CommonPrefixes>" }
	object := func(k string) string { return "<Contents><Key>" + k + "</Key><Size>5</Size></Contents>" }
	for name, body := range map[string]string{
		"a folder twice":          folder("data/d0000/") + folder("data/d0001/") + folder("data/d0000/"),
		"a folder elsewhere":      folder("data/d0000/") + folder("other/d0001/"),
		"the folder itself":       folder("data/") + folder("data/d0001/"),
		"a nested folder":         folder("data/d0000/") + folder("data/d0001/x/"),
		"a folder without slash":  folder("data/d0000/") + folder("data/d0001"),
		"a key inside a folder":   folder("data/d0000/") + folder("data/d0001/") + object("data/d0000/report"),
		"a key elsewhere":         folder("data/d0000/") + folder("data/d0001/") + object("other"),
		"one folder":              folder("data/d0000/"),
		"no folders":              object("data/a") + object("data/b"),
		"truncated":               strings.Replace(folder("data/d0000/")+folder("data/d0001/"), "<Common", "<IsTruncated>true</IsTruncated><NextContinuationToken>t</NextContinuationToken><Common", 1),
		"not a listing":           "</ListBucketResult><oops>",
		"folders past the limit":  manyFolders(folderSizeSplit + 1),
		"only part of the prefix": folder("data/d0000/") + folder("dat/"),
	} {
		t.Run(name, func(t *testing.T) {
			g := &gaugeHTTP{replayHTTP: replayHTTP{n: 6000, perDir: 2000}}
			g.delimited = func() string { return head + body + "</ListBucketResult>" }
			if name == "not a listing" {
				g.delimited = func() string { return body }
			}
			s, loc, _ := replayEnv(t, g)
			est, err := s.FolderSize(testCtx(t), loc, nil)
			if err != nil || est.Objects != g.n {
				t.Fatalf("FolderSize = %+v, %v", est, err)
			}
			if g.probes != 1 || g.peak != 1 || g.reqs.Load() != 7 {
				t.Fatalf("%d delimiter listings, %d requests, %d at a time; want 1, 7, 1", g.probes, g.reqs.Load(), g.peak)
			}
		})
	}

	// A sound one is: the objects next to the folders are counted from it.
	g := &gaugeHTTP{replayHTTP: replayHTTP{n: 6000, perDir: 2000}}
	g.delimited = func() string {
		return head + folder("data/d0000/") + folder("data/d0001/") + folder("data/d0002/") + object("data/direct") + "</ListBucketResult>"
	}
	s, loc, _ := replayEnv(t, g)
	if est, err := s.FolderSize(testCtx(t), loc, nil); err != nil || est.Objects != g.n+1 || g.peak < 2 {
		t.Fatalf("sound listing: %+v, %v, %d at a time", est, err, g.peak)
	}
}

func manyFolders(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "<CommonPrefixes><Prefix>data/d%04d/</Prefix></CommonPrefixes>", i)
	}
	return b.String()
}

// Whatever the shape of the tree, the page size and the workers, FolderSize
// finds what the keys add up to.
func TestFolderSizeOfRandomTrees(t *testing.T) {
	trees := 24
	if testing.Short() {
		trees = 6
	}
	names := []string{"a", "b", "c", "d", "e e", "ü", "+", "%2F", "0", "zz", ""}
	for seed := range trees {
		r := rand.New(rand.NewPCG(uint64(seed), 7))
		e := newS3Env(t)
		e.srv.CreateBucket("b", false)
		keys := map[string]int{}
		// A few folders hold most of the keys, the rest is scattered.
		var heavy []string
		for range 1 + r.IntN(5) {
			heavy = append(heavy, names[r.IntN(len(names))]+"/")
			if r.IntN(3) == 0 {
				heavy[len(heavy)-1] += names[r.IntN(len(names))] + "/"
			}
		}
		for i := range 40 + r.IntN(260) {
			var key string
			if r.IntN(5) > 0 {
				key = heavy[r.IntN(len(heavy))]
			}
			for d := r.IntN(3); d > 0; d-- {
				key += names[r.IntN(len(names))] + "/"
			}
			if r.IntN(12) > 0 {
				key += fmt.Sprintf("%s%d", names[r.IntN(len(names))], i)
			}
			if key == "" {
				continue
			}
			keys[key] = r.IntN(1000)
		}
		for k, n := range keys {
			e.srv.PutObject("b", k, make([]byte, n), "", nil)
		}
		bkSetPage(t, int32(3+r.IntN(40)))
		bkWorkersSetting(t, e, 1+r.IntN(9))
		prefixes := append([]string{""}, heavy...)
		for k := range keys {
			if i := strings.IndexByte(k, '/'); i >= 0 && len(prefixes) < 12 {
				prefixes = append(prefixes, k[:i+1])
			}
		}
		for _, p := range prefixes {
			var want Estimate
			for k, n := range keys {
				if strings.HasPrefix(k, p) {
					want.Objects++
					want.Bytes += int64(n)
				}
			}
			var last Estimate
			est, err := e.s.FolderSize(testCtx(t), e.loc("b", p), func(p Estimate) { last = p })
			if err != nil || est != want || (want.Objects > 0 && last != want) {
				t.Fatalf("seed %d prefix %q: FolderSize = %+v (last progress %+v), %v; want %+v", seed, p, est, last, err, want)
			}
		}
	}
}
