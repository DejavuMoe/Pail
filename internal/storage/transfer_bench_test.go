package storage

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// countingFile counts the WriteAt calls a download makes on its destination.
type countingFile struct {
	f     *os.File
	calls atomic.Int64
}

func (c *countingFile) WriteAt(p []byte, off int64) (int, error) {
	c.calls.Add(1)
	return c.f.WriteAt(p, off)
}

// BenchmarkDownload downloads one 64 MiB object from an in-process server
// (which shares the CPU with the client) into a file, through the production
// transport: bandwidth limiter without a limit, stall watchdog, progress
// counter. writes/op is the number of WriteAt calls on the file.
func BenchmarkDownload(b *testing.B) {
	const size = 64 << 20
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(i * 31)
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"bench"`)
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
	})
	for _, mode := range []string{"http", "tls"} {
		b.Run(mode, func(b *testing.B) {
			server := httptest.NewUnstartedServer(handler)
			if mode == "tls" {
				server.StartTLS()
			} else {
				server.Start()
			}
			defer server.Close()
			cfg := testConfig(server)
			cfg.HTTPClient = nil // the production client, not the test server's
			cfg.InsecureSkipVerify, cfg.ProxyURL = true, DirectConnection
			c, err := New(context.Background(), cfg)
			if err != nil {
				b.Fatal(err)
			}
			f, err := os.CreateTemp(b.TempDir(), "download-*.bin")
			if err != nil {
				b.Fatal(err)
			}
			defer f.Close()
			dst := &countingFile{f: f}
			var reports atomic.Int64
			b.SetBytes(size)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				n, err := c.Download(context.Background(), &s3.GetObjectInput{Bucket: aws.String("b"), Key: aws.String("k")}, dst,
					TransferOptions{Size: size, Progress: func(int64) { reports.Add(1) }})
				if err != nil || n != size {
					b.Fatalf("download: n=%d error=%v", n, err)
				}
			}
			b.StopTimer()
			b.ReportMetric(float64(dst.calls.Load())/float64(b.N), "writes/op")
			b.ReportMetric(float64(reports.Load())/float64(b.N), "reports/op")
		})
	}
}
