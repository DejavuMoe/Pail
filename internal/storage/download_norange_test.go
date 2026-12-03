package storage

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func TestDownloadFallsBackWhenRangeIsIgnored(t *testing.T) {
	const part = 5 << 20
	data := make([]byte, 2*part+5)
	for i := range data {
		data[i] = byte(i * 13)
	}
	for _, size := range []int{1, part - 1, part, part + 1, len(data)} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			var mu sync.Mutex
			var ranges []string
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				ranges = append(ranges, r.Header.Get("Range"))
				mu.Unlock()
				w.Header().Set("Content-Length", strconv.Itoa(size))
				_, _ = w.Write(data[:size]) // answer every request with the whole body
			})
			dst := &memoryWriterAt{data: make([]byte, size)}
			var last int64
			n, err := c.Download(context.Background(), &s3.GetObjectInput{Bucket: aws.String("b"), Key: aws.String("k")}, dst,
				TransferOptions{PartSize: part, Concurrency: 3, Size: int64(size), Progress: func(v int64) { last = v }})
			if err != nil || n != int64(size) || !bytes.Equal(dst.data, data[:size]) || last != n {
				t.Fatalf("download: n=%d progress=%d error=%v", n, last, err)
			}
			want := []string{"bytes=0-5242879"}
			if size > part {
				want = append(want, "") // one plain GET after the ranged probe
			}
			mu.Lock()
			defer mu.Unlock()
			if !slices.Equal(ranges, want) {
				t.Fatalf("requests = %q, want %q", ranges, want)
			}
		})
	}
}

func TestDownloadCanceledBeforeFallback(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	data := make([]byte, 11<<20)
	var mu sync.Mutex
	requests := 0
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		mu.Unlock()
		cancel()
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		_, _ = w.Write(data)
	})
	dst := &memoryWriterAt{data: make([]byte, len(data))}
	_, err := c.Download(ctx, &s3.GetObjectInput{Bucket: aws.String("b"), Key: aws.String("k")}, dst, TransferOptions{PartSize: 5 << 20, Concurrency: 1})
	if err == nil {
		t.Fatal("canceled download succeeded")
	}
	if errors.Is(err, errRangeIgnored) {
		t.Fatalf("canceled download reported %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if requests != 1 {
		t.Fatalf("%d requests, want 1", requests)
	}
}
