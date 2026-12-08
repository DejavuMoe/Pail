package storage

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// benchUpload uploads one file of size bytes b.N times through c. The server
// runs in the same process, so the CPU and allocation figures include it.
func benchUpload(b *testing.B, c *Client, size int64) {
	path := filepath.Join(b.TempDir(), "src.bin")
	if err := os.WriteFile(path, bytes.Repeat([]byte("0123456789abcdef"), int(size/16)), 0o600); err != nil {
		b.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		b.Fatal(err)
	}
	defer f.Close()
	b.SetBytes(size)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := f.Seek(0, 0); err != nil {
			b.Fatal(err)
		}
		in := &s3.PutObjectInput{Bucket: aws.String("b"), Key: aws.String(fmt.Sprint("k", i)), Body: f}
		if _, err := c.Upload(context.Background(), in, TransferOptions{PartSize: 16 << 20, Progress: func(int64) {}}); err != nil {
			b.Fatal(err)
		}
	}
}

// A 128 MiB file in 16 MiB parts over TLS. On an endpoint that offers HTTP/2
// the parts travel over HTTP/1.1 ("parts-http1", what Upload does); with
// "parts-http2" they stay on the one HTTP/2 connection, for comparison.
func BenchmarkUploadMultipart(b *testing.B) {
	const size = 128 << 20
	b.Run("http1-endpoint", func(b *testing.B) {
		sink := newUploadSink(b, false, false)
		benchUpload(b, sink.client(b, nil), size)
	})
	b.Run("http2-endpoint/parts-http1", func(b *testing.B) {
		sink := newUploadSink(b, true, false)
		benchUpload(b, sink.client(b, nil), size)
	})
	b.Run("http2-endpoint/parts-http2", func(b *testing.B) {
		sink := newUploadSink(b, true, false)
		hc := newHTTPClient(true, DirectConnection, false)
		tt := hc.Transport.(throttledTransport)
		tt.uploads = nil
		hc.Transport = tt
		benchUpload(b, sink.client(b, hc), size)
	})
}

// Many small objects: one PutObject each, on a connection that is reused.
func BenchmarkUploadSmall(b *testing.B) {
	sink := newUploadSink(b, false, false)
	c := sink.client(b, nil)
	data := bytes.Repeat([]byte("x"), 4<<10)
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		in := &s3.PutObjectInput{Bucket: aws.String("b"), Key: aws.String("k"), Body: bytes.NewReader(data)}
		if _, err := c.Upload(context.Background(), in, TransferOptions{Progress: func(int64) {}}); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	if n := sink.conns.Load(); n != 1 {
		b.Fatalf("%d connections, want 1", n)
	}
}
