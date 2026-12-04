package app

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/DejavuMoe/Pail/internal/s3test"
)

// A folder of small files through the queue, to an in-memory server in the
// same process. requests/file is what bounds the rate on a real network: the
// policies that inspect the destination send a HEAD before every PUT.
func BenchmarkUploadSmallFiles(b *testing.B) {
	const files, size = 500, 4 << 10
	dir := filepath.Join(b.TempDir(), "tree")
	data := make([]byte, size)
	for i := 0; i < files; i++ {
		p := filepath.Join(dir, fmt.Sprintf("d%02d", i%20), fmt.Sprintf("f%04d.txt", i))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			b.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			b.Fatal(err)
		}
	}
	for _, policy := range []ConflictPolicy{ConflictRename, ConflictOverwrite} {
		b.Run(string(policy), func(b *testing.B) {
			srv := s3test.New()
			defer srv.Close()
			srv.CreateBucket("b", false)
			s := newTestService(b, nil)
			acc, err := s.SaveAccount(staticAccount("mem", srv.URL), &Secrets{SecretAccessKey: "sk"})
			if err != nil {
				b.Fatal(err)
			}
			b.SetBytes(files * size)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				dest := Location{AccountID: acc.ID, Bucket: "b", Prefix: fmt.Sprintf("run%d/", i)}
				g, err := s.Upload(UploadRequest{Dest: dest, Paths: []string{dir}, Conflict: policy})
				if err != nil {
					b.Fatal(err)
				}
				for {
					p, _ := s.GroupProgress(g)
					if !p.Scanning && p.Files == files && p.FilesFinished() == files {
						if p.FilesSucceeded != files {
							b.Fatalf("%+v", p)
						}
						break
					}
					time.Sleep(time.Millisecond)
				}
			}
			b.StopTimer()
			n := float64(b.N * files)
			b.ReportMetric(float64(len(srv.Requests()))/n, "requests/file")
			b.ReportMetric(n/b.Elapsed().Seconds(), "files/s")
		})
	}
}
