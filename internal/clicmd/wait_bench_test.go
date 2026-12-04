package clicmd

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DejavuMoe/Pail/internal/app"
	"github.com/DejavuMoe/Pail/internal/s3test"
)

// One iteration is one small file of `pail cp -r DIR s3://…` against the
// in-process fixture: with files this small, what is measured is the command's
// own work per file (the scan, the queue, the waiting and the output), not the
// transfer. Run it with a fixed count, for example -benchtime 5000x: a cost
// per file that grows with the count is work that looks at every file again.
func BenchmarkCopyUploadFolder(b *testing.B) {
	for _, mode := range []string{"quiet", "progress"} {
		b.Run(mode, func(b *testing.B) {
			srv := s3test.New()
			defer srv.Close()
			srv.CreateBucket("bkt", false)
			dir, kr := b.TempDir(), app.NewMemoryKeyring()
			svc, err := app.New(app.Options{ConfigDir: dir, Keyring: kr})
			if err != nil {
				b.Fatal(err)
			}
			if _, err := svc.SaveAccount(app.Account{Name: "test", Provider: app.ProviderS3, Endpoint: srv.URL, Region: "us-east-1",
				PathStyle: true, Credentials: app.CredStatic, AccessKeyID: "AKIATEST"}, &app.Secrets{SecretAccessKey: secretKey}); err != nil {
				b.Fatal(err)
			}
			if err := svc.Shutdown(context.Background()); err != nil {
				b.Fatal(err)
			}
			src := filepath.Join(b.TempDir(), "src")
			for i := 0; i < b.N; i++ {
				p := filepath.Join(src, fmt.Sprintf("d%03d", i/500), fmt.Sprintf("f%06d.txt", i))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					b.Fatal(err)
				}
				if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
					b.Fatal(err)
				}
			}
			args := []string{"--config-dir", dir, "cp", "-r", src, "s3://bkt/up/"}
			if mode == "quiet" {
				args = append([]string{"--quiet"}, args...)
			}
			var out, errOut bytes.Buffer
			b.ReportAllocs()
			b.ResetTimer()
			code := run(context.Background(), args, IO{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errOut, StderrTTY: mode == "progress", Keyring: kr})
			b.StopTimer()
			if code != 0 { // a file that failed is an exit code too
				b.Fatalf("exit code %d: %.2000s", code, errOut.String())
			}
		})
	}
}
