package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/DejavuMoe/Pail/internal/s3test"
)

// BenchmarkPreviewSync plans a mirror of 5 000 local files against the same
// 5 000 objects (compared by size, so no HEAD requests): the local walk, the
// listing, the pairing and the plan. Nothing differs, so every action is a
// skip. The in-process fixture and the SDK's decoding of the listing are part
// of the figures.
func BenchmarkPreviewSync(b *testing.B) {
	const files, perDir = 5000, 100
	srv := s3test.New()
	b.Cleanup(srv.Close)
	srv.CreateBucket("b", false)
	s := newTestService(b, nil)
	acc, err := s.SaveAccount(staticAccount("mem", srv.URL), &Secrets{SecretAccessKey: "sk"})
	if err != nil {
		b.Fatal(err)
	}
	root := b.TempDir()
	data := []byte("0123456789abcdef")
	for i := 0; i < files; i++ {
		rel := fmt.Sprintf("d%03d/f%05d.bin", i/perDir, i)
		p := filepath.Join(root, filepath.FromSlash(rel))
		if i%perDir == 0 {
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				b.Fatal(err)
			}
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			b.Fatal(err)
		}
		srv.PutObject("b", "tree/"+rel, data, "", nil)
	}
	for _, dir := range []string{syUp, syDown} {
		b.Run(dir, func(b *testing.B) {
			job := SyncJob{Name: "bench", LocalDir: root, Remote: Location{AccountID: acc.ID, Bucket: "b", Prefix: "tree/"},
				Direction: dir, Mode: syModeMirror, Compare: syCmpSize}
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				pv, err := s.PreviewSync(context.Background(), job)
				if err != nil {
					b.Fatal(err)
				}
				if pv.Skips != files || len(pv.Actions) != files {
					b.Fatalf("%d skips of %d actions, want %d", pv.Skips, len(pv.Actions), files)
				}
			}
		})
	}
}
