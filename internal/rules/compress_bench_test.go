package rules

import (
	"bytes"
	"context"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type benchPassword struct{}

func (benchPassword) ResolvePassword(context.Context, string) (string, error) {
	return "correct horse", nil
}

// benchCorpus returns n bytes: words drawn from a small vocabulary (about 3:1
// under deflate) or, with random set, bytes that do not compress at all (a
// photo, a video, an archive).
func benchCorpus(n int, random bool) []byte {
	rng := rand.New(rand.NewPCG(7, 11))
	out := make([]byte, 0, n+16)
	if random {
		for len(out) < n {
			out = append(out, byte(rng.Uint32()))
		}
		return out[:n]
	}
	words := make([][]byte, 2000)
	for i := range words {
		w := make([]byte, 3+rng.IntN(9))
		for j := range w {
			w[j] = byte('a' + rng.IntN(26))
		}
		words[i] = append(w, ' ')
	}
	for len(out) < n {
		out = append(out, words[rng.IntN(len(words))]...)
	}
	return out[:n]
}

// An upload rule compresses a file into a spool file before it is sent: the
// destination is an *os.File, where every Write is a system call.
func BenchmarkCompressToFile(b *testing.B) {
	const size = 16 << 20
	formats := []struct {
		name string
		run  func(dst *os.File, src *bytes.Reader) (int64, error)
	}{
		{"gzip", func(dst *os.File, src *bytes.Reader) (int64, error) {
			return CompressGZIP(context.Background(), dst, src, -1)
		}},
		{"zip", func(dst *os.File, src *bytes.Reader) (int64, error) {
			return CompressZIP(context.Background(), dst, src, "f.bin", time.Time{}, -1)
		}},
		{"aes-zip", func(dst *os.File, src *bytes.Reader) (int64, error) {
			return CompressAES256ZIP(context.Background(), dst, src, "f.bin", time.Time{}, -1, "ref", benchPassword{})
		}},
	}
	for _, corpus := range []string{"text", "random"} {
		data := benchCorpus(size, corpus == "random")
		for _, f := range formats {
			b.Run(f.name+"/"+corpus, func(b *testing.B) {
				path := filepath.Join(b.TempDir(), "spool.tmp")
				b.SetBytes(size)
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					dst, err := os.Create(path)
					if err != nil {
						b.Fatal(err)
					}
					n, err := f.run(dst, bytes.NewReader(data))
					if cerr := dst.Close(); err != nil || cerr != nil || n != size {
						b.Fatal(n, err, cerr)
					}
				}
			})
		}
	}
}
