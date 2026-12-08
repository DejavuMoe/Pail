package storage

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// extentWriterAt records how far into the file anything was written.
type extentWriterAt struct {
	mu  sync.Mutex
	end int64
}

func (w *extentWriterAt) WriteAt(p []byte, off int64) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.end = max(w.end, off+int64(len(p)))
	return len(p), nil
}

// With the size known, a service that sends more than that fails the download
// at once and nothing is written beyond the size, whether it honours ranges or
// answers every request with the whole body. A known size of 0 is a size; an
// unknown one (SizeKnown false) is not a bound.
func TestDownloadIsBoundedByKnownSize(t *testing.T) {
	body := make([]byte, 6<<20)
	for _, ranged := range []bool{true, false} {
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			var start, end int
			if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &start, &end); err != nil || !ranged {
				w.Header().Set("Content-Length", strconv.Itoa(len(body)))
				_, _ = w.Write(body)
				return
			}
			end = min(end, len(body)-1)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(body)))
			w.Header().Set("Content-Length", strconv.Itoa(end-start+1))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(body[start : end+1])
		})
		get := &s3.GetObjectInput{Bucket: aws.String("b"), Key: aws.String("k")}
		for _, tc := range []struct {
			size    int64
			known   bool
			wantErr bool
			wantEnd int64 // at most, or exactly when the download succeeds
		}{
			{size: 1 << 20, known: true, wantErr: true, wantEnd: 1 << 20},
			{size: 0, known: true, wantErr: true, wantEnd: 0},
			{size: int64(len(body)), known: true, wantEnd: int64(len(body))},
			{size: 0, known: false, wantEnd: int64(len(body))},
			{size: 1 << 20, known: false, wantEnd: int64(len(body))},
		} {
			name := fmt.Sprintf("ranged=%t/size=%d/known=%t", ranged, tc.size, tc.known)
			dst := &extentWriterAt{}
			_, err := c.Download(context.Background(), get, dst, TransferOptions{PartSize: 5 << 20, Concurrency: 2, Size: tc.size, SizeKnown: tc.known})
			switch {
			case tc.wantErr && !errors.Is(err, ErrSizeExceeded):
				t.Errorf("%s: error %v, want ErrSizeExceeded", name, err)
			case !tc.wantErr && err != nil:
				t.Errorf("%s: %v", name, err)
			case tc.wantErr && dst.end > tc.wantEnd, !tc.wantErr && dst.end != tc.wantEnd:
				t.Errorf("%s: wrote up to byte %d, want %d", name, dst.end, tc.wantEnd)
			}
		}
	}
}
