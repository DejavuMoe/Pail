package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// trickleBody delivers data in reads of at most step bytes, waits pause before
// each of them and fails with fail once the data is used up (nil: io.EOF).
type trickleBody struct {
	data  []byte
	step  int
	pause time.Duration
	fail  error
}

func (b *trickleBody) Read(p []byte) (int, error) {
	if len(b.data) == 0 {
		if b.fail != nil {
			return 0, b.fail
		}
		return 0, io.EOF
	}
	time.Sleep(b.pause)
	n := copy(p, b.data[:min(b.step, len(b.data))])
	b.data = b.data[n:]
	return n, nil
}

func (b *trickleBody) Close() error { return nil }

// writeLog records the size of every Write.
type writeLog struct {
	bytes.Buffer
	sizes []int
	fail  error // returned by the second Write
}

func (w *writeLog) Write(p []byte) (int, error) {
	if w.fail != nil && len(w.sizes) == 1 {
		return 0, w.fail
	}
	w.sizes = append(w.sizes, len(p))
	return w.Buffer.Write(p)
}

func gatherData(n int) []byte {
	data := make([]byte, n)
	for i := range data {
		data[i] = byte(i * 11)
	}
	return data
}

func TestGatherBodyWritesFullBuffers(t *testing.T) {
	data := gatherData(2*downloadGather + 1234)
	var w writeLog
	n, err := gatherBody{&trickleBody{data: bytes.Clone(data), step: 1000}}.WriteTo(&w)
	if err != nil || n != int64(len(data)) || !bytes.Equal(w.Bytes(), data) {
		t.Fatalf("n=%d err=%v, content equal=%v", n, err, bytes.Equal(w.Bytes(), data))
	}
	if fmt.Sprint(w.sizes) != fmt.Sprint([]int{downloadGather, downloadGather, 1234}) {
		t.Fatalf("writes of %v bytes", w.sizes)
	}
}

func TestGatherBodyEmpty(t *testing.T) {
	var w writeLog
	if n, err := (gatherBody{&trickleBody{}}).WriteTo(&w); n != 0 || err != nil || len(w.sizes) != 0 {
		t.Fatalf("n=%d err=%v writes=%v", n, err, w.sizes)
	}
}

// A slow body is not held back until the buffer is full: what was read is
// written once it has waited downloadFlushAfter.
func TestGatherBodyFlushesSlowReads(t *testing.T) {
	old := downloadFlushAfter
	downloadFlushAfter = time.Millisecond
	defer func() { downloadFlushAfter = old }()
	data := gatherData(6000)
	var w writeLog
	n, err := gatherBody{&trickleBody{data: bytes.Clone(data), step: 1000, pause: 5 * time.Millisecond}}.WriteTo(&w)
	if err != nil || n != int64(len(data)) || !bytes.Equal(w.Bytes(), data) {
		t.Fatalf("n=%d err=%v", n, err)
	}
	for _, size := range w.sizes {
		if size > 2000 { // the read that starts the wait and the one that ends it
			t.Fatalf("writes of %v bytes: a slow body was gathered", w.sizes)
		}
	}
}

// The bytes read before a failure are written, as io.Copy does, and the
// failure is reported.
func TestGatherBodyReadError(t *testing.T) {
	boom := errors.New("connection reset")
	var w writeLog
	n, err := gatherBody{&trickleBody{data: gatherData(3000), step: 1000, fail: boom}}.WriteTo(&w)
	if !errors.Is(err, boom) || n != 3000 || w.Len() != 3000 {
		t.Fatalf("n=%d err=%v written=%d", n, err, w.Len())
	}
}

func TestGatherBodyWriteError(t *testing.T) {
	full := errors.New("disk full")
	w := writeLog{fail: full}
	n, err := gatherBody{&trickleBody{data: gatherData(downloadGather + 10), step: 4096}}.WriteTo(&w)
	if !errors.Is(err, full) || n != downloadGather {
		t.Fatalf("n=%d err=%v", n, err)
	}
}

func TestBufferPoolKeepsFewAndDrops(t *testing.T) {
	var p bufferPool
	var bufs [][]byte
	for i := 0; i < gatherKeep+3; i++ {
		bufs = append(bufs, p.get())
	}
	for _, b := range bufs {
		if len(b) != downloadGather {
			t.Fatalf("buffer of %d bytes", len(b))
		}
		p.put(b)
	}
	if len(p.free) != gatherKeep {
		t.Fatalf("%d idle buffers kept, want %d", len(p.free), gatherKeep)
	}
	p.timer.Stop()
	p.drop()
	if len(p.free) != 0 {
		t.Fatalf("%d buffers left after drop", len(p.free))
	}
	if b := p.get(); len(b) != downloadGather {
		t.Fatalf("buffer of %d bytes after drop", len(b))
	}
}

// sizedWriterAt records the size of every WriteAt.
type sizedWriterAt struct {
	memoryWriterAt
	sizes []int
}

func (w *sizedWriterAt) WriteAt(p []byte, off int64) (int, error) {
	w.mu.Lock()
	w.sizes = append(w.sizes, len(p))
	w.mu.Unlock()
	return w.memoryWriterAt.WriteAt(p, off)
}

// A download reaches the destination in buffers of downloadGather bytes, not
// in the pieces the network delivered, for ranged GETs and for the fallback of
// a service that ignores Range alike.
func TestDownloadGathersWrites(t *testing.T) {
	old := downloadFlushAfter
	downloadFlushAfter = time.Hour // only full buffers, however slow the machine is
	defer func() { downloadFlushAfter = old }()
	const part = 5 << 20
	data := gatherData(part + 3*downloadGather + 77)
	for _, ranged := range []bool{true, false} {
		t.Run(fmt.Sprintf("ranged=%v", ranged), func(t *testing.T) {
			c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				body := data
				var start, end int
				if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &start, &end); err == nil && ranged {
					end = min(end, len(data)-1)
					body = data[start : end+1]
					w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
					w.Header().Set("Content-Length", strconv.Itoa(len(body)))
					w.WriteHeader(http.StatusPartialContent)
				} else {
					w.Header().Set("Content-Length", strconv.Itoa(len(body)))
				}
				for len(body) > 0 { // many small pieces on the wire
					n := min(8<<10, len(body))
					_, _ = w.Write(body[:n])
					w.(http.Flusher).Flush()
					body = body[n:]
				}
			})
			dst := &sizedWriterAt{memoryWriterAt: memoryWriterAt{data: make([]byte, len(data))}}
			var mu sync.Mutex
			var last int64
			n, err := c.Download(context.Background(), &s3.GetObjectInput{Bucket: aws.String("b"), Key: aws.String("k")}, dst,
				TransferOptions{PartSize: part, Concurrency: 2, Size: int64(len(data)), Progress: func(v int64) {
					mu.Lock()
					last = max(last, v)
					mu.Unlock()
				}})
			if err != nil || n != int64(len(data)) || !bytes.Equal(dst.data, data) || last != n {
				t.Fatalf("download: n=%d progress=%d error=%v", n, last, err)
			}
			full := 0
			for _, size := range dst.sizes {
				if size == downloadGather {
					full++
				}
			}
			// Without gathering this takes at least len(data)/32 KiB = 185 writes.
			if want := len(data) / downloadGather; full != want || len(dst.sizes) != want+1 {
				t.Fatalf("%d writes, %d of them full buffers (want %d and %d)", len(dst.sizes), full, want+1, want)
			}
		})
	}
}
