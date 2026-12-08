package safepath

import (
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// BenchmarkPublishSmallFile is what a download does around the bytes of one
// small file. "path" is the sequence before Seal existed (close, set the time
// by path, reopen to flush, move, remove); "sealed" stamps and flushes through
// the open handle and only moves. On Windows every open of the file passes the
// file-system filters (antivirus), which is most of the cost. Run with -cpu 8
// to match the eight download slots.
func BenchmarkPublishSmallFile(b *testing.B) {
	data := make([]byte, 64<<10)
	mtime := time.Date(2024, 3, 1, 12, 0, 0, 0, time.UTC)
	for _, sealed := range []bool{false, true} {
		name := "path"
		if sealed {
			name = "sealed"
		}
		b.Run(name, func(b *testing.B) {
			root := b.TempDir()
			var seq atomic.Int64
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					i := seq.Add(1)
					final := filepath.Join(root, fmt.Sprintf("d%04d", i/100), fmt.Sprintf("f%07d.bin", i))
					f, err := CreateTemp(filepath.Dir(final))
					if err != nil {
						b.Error(err)
						return
					}
					if _, err = f.WriteAt(data, 0); err == nil && sealed {
						err = Seal(f, mtime)
					}
					if cerr := f.Close(); err == nil {
						err = cerr
					}
					switch {
					case err != nil:
					case sealed:
						err = Move(f.Name(), final, false)
					default:
						_ = os.Chtimes(f.Name(), mtime, mtime)
						if err = flushByPath(f.Name()); err == nil {
							err = Move(f.Name(), final, false)
						}
						if err == nil {
							_ = os.Remove(f.Name()) // the cleanup that ran after every download
						}
					}
					if err != nil {
						b.Error(err)
						return
					}
				}
			})
		})
	}
}

// flushByPath reopens the closed file at path to flush it, as a download did
// before Seal flushed through the handle that wrote the file.
func flushByPath(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// BenchmarkValidKey checks a typical nested key for each OS's rules; Join runs
// it once per downloaded file.
func BenchmarkValidKey(b *testing.B) {
	const key = "photos/2024/trip to the coast/IMG_0001.final.jpg"
	for _, windows := range []bool{false, true} {
		b.Run(fmt.Sprint("windows=", windows), func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if err := validKey(key, windows); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkJoin maps the same key under a root that exists, with Lstat of each
// missing component, as a download of a new file does.
func BenchmarkJoin(b *testing.B) {
	root := b.TempDir()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := Join(root, "photos/2024/trip to the coast/IMG_0001.final.jpg"); err != nil {
			b.Fatal(err)
		}
	}
}
