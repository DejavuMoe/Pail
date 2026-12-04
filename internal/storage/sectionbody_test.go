package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// readSizes is a file stand-in that notes how many bytes every ReadAt asked for.
type readSizes struct {
	*bytes.Reader
	mu    sync.Mutex
	sizes []int
}

func (r *readSizes) ReadAt(p []byte, off int64) (int, error) {
	r.mu.Lock()
	r.sizes = append(r.sizes, len(p))
	r.mu.Unlock()
	return r.Reader.ReadAt(p, off)
}

// Over plain HTTP every body is signed with its SHA-256. The pass that hashes
// it reads the file in steps of wholeReadChunk, and the request still carries
// the hash of exactly the bytes that arrive.
func TestPlainHTTPBodyIsHashedInLargeReads(t *testing.T) {
	var mu sync.Mutex
	var mismatches, bodies int
	var object []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPut {
			return
		}
		sum := sha256.Sum256(body)
		mu.Lock()
		bodies++
		if r.Header.Get("X-Amz-Content-Sha256") != hex.EncodeToString(sum[:]) {
			mismatches++
		}
		object = body
		mu.Unlock()
		w.Header().Set("ETag", `"whole"`)
	}))
	t.Cleanup(srv.Close)
	c, err := New(context.Background(), Config{Endpoint: srv.URL, Region: "us-east-1", AccessKeyID: "a", SecretAccessKey: "s",
		UsePathStyle: true, ProxyURL: DirectConnection})
	if err != nil {
		t.Fatal(err)
	}
	for _, size := range []int{0, 1, 5000, wholeReadChunk, 3*wholeReadChunk + 17} {
		data := make([]byte, size)
		for i := range data {
			data[i] = byte(i * 11 >> 2)
		}
		src := &readSizes{Reader: bytes.NewReader(data)}
		var reports []int64
		_, err := c.Upload(context.Background(), &s3.PutObjectInput{Bucket: aws.String("b"), Key: aws.String("k"), Body: src},
			TransferOptions{Progress: func(n int64) { mu.Lock(); reports = append(reports, n); mu.Unlock() }})
		if err != nil {
			t.Fatalf("%d bytes: %v", size, err)
		}
		mu.Lock()
		if !bytes.Equal(object, data) {
			t.Fatalf("%d bytes sent, %d arrived", size, len(object))
		}
		if mismatches != 0 {
			t.Fatalf("%d bytes: the signed hash is not the hash of the body", size)
		}
		mu.Unlock()
		if size > 0 {
			checkProgress(t, reports, int64(size))
		}
		// The hashing pass comes first and never asks for more than is left.
		if size > 0 && (len(src.sizes) == 0 || src.sizes[0] != min(size, wholeReadChunk)) {
			t.Fatalf("%d bytes: the reads asked for %v", size, src.sizes)
		}
	}
	if bodies != 5 {
		t.Fatalf("%d uploads arrived, want 5", bodies)
	}
}

// WriteTo writes what is left of the range and leaves the reader at its end,
// from where the SDK rewinds it for the send.
func TestSectionBodyWriteTo(t *testing.T) {
	data := make([]byte, 2*wholeReadChunk+300)
	for i := range data {
		data[i] = byte(i * 5 >> 1)
	}
	b := newSectionBody(bytes.NewReader(data), 100, int64(len(data))-150)
	want := data[100 : len(data)-50]
	head := make([]byte, 40)
	if _, err := io.ReadFull(b, head); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	n, err := io.Copy(&out, b)
	if err != nil || n != int64(len(want)-40) || !bytes.Equal(out.Bytes(), want[40:]) {
		t.Fatalf("wrote %d bytes (%v), want the %d after the first 40", n, err, len(want)-40)
	}
	if n, err := b.WriteTo(&out); n != 0 || err != nil {
		t.Fatalf("at the end WriteTo wrote %d (%v)", n, err)
	}
	if _, err := b.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	again, err := io.ReadAll(b)
	if err != nil || !bytes.Equal(again, want) {
		t.Fatalf("after a rewind read %d bytes (%v), want %d", len(again), err, len(want))
	}
}
