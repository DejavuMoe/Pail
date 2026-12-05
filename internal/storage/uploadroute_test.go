package storage

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// uploadSink is an S3-shaped TLS server for uploads: PutObject and the three
// multipart calls. It records the protocol of every request by operation and,
// with keep set, the object bytes.
type uploadSink struct {
	*httptest.Server
	keep bool

	mu     sync.Mutex
	protos map[string][]string
	parts  map[int][]byte
	object []byte
	conns  atomic.Int64
}

func newUploadSink(t testing.TB, http2, keep bool) *uploadSink {
	t.Helper()
	s := &uploadSink{keep: keep, protos: map[string][]string{}, parts: map[int][]byte{}}
	s.Server = httptest.NewUnstartedServer(http.HandlerFunc(s.serve))
	s.EnableHTTP2 = http2
	s.Config.ConnState = func(_ net.Conn, st http.ConnState) {
		if st == http.StateNew {
			s.conns.Add(1)
		}
	}
	s.StartTLS()
	t.Cleanup(s.Close)
	return s
}

func (s *uploadSink) serve(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var body []byte
	if s.keep {
		body, _ = io.ReadAll(r.Body)
	} else {
		_, _ = io.Copy(io.Discard, r.Body)
	}
	op := r.Method
	switch {
	case r.Method == http.MethodPost && q.Has("uploads"):
		op = "CreateMultipartUpload"
		fmt.Fprint(w, `<InitiateMultipartUploadResult><UploadId>u1</UploadId></InitiateMultipartUploadResult>`)
	case r.Method == http.MethodPut && q.Has("partNumber"):
		op = "UploadPart"
		n, _ := strconv.Atoi(q.Get("partNumber"))
		s.mu.Lock()
		s.parts[n] = body
		s.mu.Unlock()
		w.Header().Set("ETag", `"part"`)
	case r.Method == http.MethodPost && q.Has("uploadId"):
		op = "CompleteMultipartUpload"
		s.mu.Lock()
		nums := make([]int, 0, len(s.parts))
		for n := range s.parts {
			nums = append(nums, n)
		}
		sort.Ints(nums)
		s.object = nil
		for _, n := range nums {
			s.object = append(s.object, s.parts[n]...)
		}
		s.mu.Unlock()
		fmt.Fprint(w, `<CompleteMultipartUploadResult><ETag>"whole-1"</ETag></CompleteMultipartUploadResult>`)
	case r.Method == http.MethodPut:
		op = "PutObject"
		s.mu.Lock()
		s.object = body
		s.mu.Unlock()
		w.Header().Set("ETag", `"whole"`)
	}
	s.mu.Lock()
	s.protos[op] = append(s.protos[op], r.Proto)
	s.mu.Unlock()
}

// stored returns the bytes of the last object written.
func (s *uploadSink) stored() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.object
}

// seen returns the protocols of the requests of op so far, and forgets them.
func (s *uploadSink) seen(op string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.protos[op]
	delete(s.protos, op)
	return p
}

func (s *uploadSink) client(t testing.TB, hc aws.HTTPClient) *Client {
	t.Helper()
	c, err := New(context.Background(), Config{Endpoint: s.URL, Region: "us-east-1", AccessKeyID: "a", SecretAccessKey: "s",
		UsePathStyle: true, InsecureSkipVerify: true, ProxyURL: DirectConnection, HTTPClient: hc})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func allProto(got []string, want string, n int) bool {
	if len(got) != n {
		return false
	}
	for _, p := range got {
		if p != want {
			return false
		}
	}
	return true
}

// On an endpoint that speaks HTTP/2, the parts of a multipart upload travel
// over HTTP/1.1 connections and every other request stays on HTTP/2.
func TestUploadBodiesLeaveHTTP2(t *testing.T) {
	t.Parallel()
	sink := newUploadSink(t, true, true)
	c := sink.client(t, nil)
	data := make([]byte, 11<<20+123)
	for i := range data {
		data[i] = byte(i * 7 >> 3)
	}
	var mu sync.Mutex
	var reports []int64
	_, err := c.Upload(context.Background(), &s3.PutObjectInput{Bucket: aws.String("b"), Key: aws.String("k"), Body: bytes.NewReader(data)},
		TransferOptions{PartSize: 5 << 20, Progress: func(n int64) { mu.Lock(); reports = append(reports, n); mu.Unlock() }})
	if err != nil {
		t.Fatal(err)
	}
	if got := sink.stored(); !bytes.Equal(got, data) {
		t.Fatalf("the object arrived as %d bytes, sent %d", len(got), len(data))
	}
	checkProgress(t, reports, int64(len(data)))
	if got := sink.seen("CreateMultipartUpload"); !allProto(got, "HTTP/2.0", 1) {
		t.Fatalf("CreateMultipartUpload over %v", got)
	}
	if got := sink.seen("UploadPart"); !allProto(got, "HTTP/1.1", 3) {
		t.Fatalf("UploadPart over %v", got)
	}
	if got := sink.seen("CompleteMultipartUpload"); !allProto(got, "HTTP/2.0", 1) {
		t.Fatalf("CompleteMultipartUpload over %v", got)
	}

	// A single PutObject takes the same road, unless its body fits the first
	// HTTP/2 window. A download and a request that is not an object transfer
	// stay on HTTP/2 whatever their size.
	for _, tc := range []struct {
		size  int
		proto string
	}{{http2FirstWindow + 1, "HTTP/1.1"}, {http2FirstWindow, "HTTP/2.0"}, {12, "HTTP/2.0"}} {
		body := data[:tc.size]
		if _, err := c.Upload(context.Background(), &s3.PutObjectInput{Bucket: aws.String("b"), Key: aws.String("k"), Body: bytes.NewReader(body)}, TransferOptions{}); err != nil {
			t.Fatal(err)
		}
		if got := sink.seen("PutObject"); !allProto(got, tc.proto, 1) || !bytes.Equal(sink.stored(), body) {
			t.Fatalf("PutObject of %d bytes over %v, %d bytes arrived", tc.size, got, len(sink.stored()))
		}
	}
	out, err := c.S3().GetObject(TransferContext(context.Background()), &s3.GetObjectInput{Bucket: aws.String("b"), Key: aws.String("k")})
	if err != nil {
		t.Fatal(err)
	}
	out.Body.Close()
	if got := sink.seen(http.MethodGet); !allProto(got, "HTTP/2.0", 1) {
		t.Fatalf("GetObject over %v", got)
	}
	if _, err := c.S3().PutObject(context.Background(), &s3.PutObjectInput{Bucket: aws.String("b"), Key: aws.String("k"), Body: bytes.NewReader(data[:1<<20])}); err != nil {
		t.Fatal(err)
	}
	if got := sink.seen("PutObject"); !allProto(got, "HTTP/2.0", 1) {
		t.Fatalf("an unmarked PutObject over %v", got)
	}
}

// The first request of a client may be an upload: it goes out before the
// endpoint has shown which protocol it speaks.
func TestUploadRouteLearnsFromTheFirstAnswer(t *testing.T) {
	t.Parallel()
	sink := newUploadSink(t, true, false)
	c := sink.client(t, nil)
	body := make([]byte, 128<<10)
	put := func() string {
		t.Helper()
		if _, err := c.Upload(context.Background(), &s3.PutObjectInput{Bucket: aws.String("b"), Key: aws.String("k"), Body: bytes.NewReader(body)}, TransferOptions{}); err != nil {
			t.Fatal(err)
		}
		got := sink.seen("PutObject")
		if len(got) != 1 {
			t.Fatalf("%d requests", len(got))
		}
		return got[0]
	}
	if p := put(); p != "HTTP/2.0" {
		t.Fatalf("first upload over %s", p)
	}
	if p := put(); p != "HTTP/1.1" {
		t.Fatalf("second upload over %s", p)
	}
}

// An endpoint without HTTP/2 (AWS S3, most S3-compatible services) keeps one
// connection pool for uploads and everything else.
func TestHTTP1EndpointSharesConnections(t *testing.T) {
	t.Parallel()
	sink := newUploadSink(t, false, false)
	c := sink.client(t, nil)
	body := make([]byte, 128<<10)
	for range 3 {
		if _, err := c.S3().HeadObject(context.Background(), &s3.HeadObjectInput{Bucket: aws.String("b"), Key: aws.String("k")}); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Upload(context.Background(), &s3.PutObjectInput{Bucket: aws.String("b"), Key: aws.String("k"), Body: bytes.NewReader(body)}, TransferOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if got := sink.seen("PutObject"); !allProto(got, "HTTP/1.1", 3) {
		t.Fatalf("PutObject over %v", got)
	}
	if n := sink.conns.Load(); n != 1 {
		t.Fatalf("%d connections for sequential requests, want 1", n)
	}
}

// The bandwidth limit sits in front of the choice of connection, so it holds
// for bodies sent over HTTP/1.1 too.
func TestUploadRouteKeepsBandwidthLimit(t *testing.T) {
	sink := newUploadSink(t, true, false)
	c := sink.client(t, nil)
	if _, err := c.S3().HeadObject(context.Background(), &s3.HeadObjectInput{Bucket: aws.String("b"), Key: aws.String("k")}); err != nil {
		t.Fatal(err)
	}
	SetBandwidth(64<<10, 0)
	defer SetBandwidth(0, 0)
	start := time.Now()
	// 64 KiB/s with a 16 KiB burst: 80 KiB take about a second.
	if _, err := c.Upload(context.Background(), &s3.PutObjectInput{Bucket: aws.String("b"), Key: aws.String("k"), Body: bytes.NewReader(make([]byte, 80<<10))}, TransferOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := sink.seen("PutObject"); !allProto(got, "HTTP/1.1", 1) {
		t.Fatalf("PutObject over %v", got)
	}
	if d := time.Since(start); d < 700*time.Millisecond {
		t.Fatalf("80 KiB took %v under a 64 KiB/s limit", d)
	}
}
