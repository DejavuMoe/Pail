package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	tm "github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
	tmtypes "github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// TransferOptions tunes Upload, Download and Copy. Progress receives cumulative
// bytes and may be called from several goroutines; it must be goroutine-safe and
// cheap. The reported value never decreases and, when the size is known (always
// for uploads of seekable bodies; Size for downloads), never exceeds it. Upload
// progress follows the request bodies as the HTTP client sends them, in steps of
// at most 64 KiB; bytes of a failed attempt are not counted again when it is
// retried. Upload parts may be reported before the object is committed: only a
// nil error establishes completion.
type TransferOptions struct {
	PartSize    int64 // 0 = default (5 MiB upload/download, 64 MiB copy)
	Concurrency int   // 0 = default
	Size        int64 // expected total bytes (downloads); 0 = unknown, unless SizeKnown
	// SizeKnown says Size is exact, 0 included (an empty object): a download
	// then fails with ErrSizeExceeded at the first byte written beyond it,
	// rather than fill the disk with what a gateway sends and be checked after.
	SizeKnown bool
	Progress  func(int64)
}

func (o TransferOptions) validate() error {
	if o.PartSize != 0 && (o.PartSize < 5*1024*1024 || o.PartSize > 5*1024*1024*1024) {
		return errors.New("part size must be between 5 MiB and 5 GiB")
	}
	if o.Concurrency < 0 || o.Concurrency > 128 {
		return errors.New("concurrency must be between 0 (default) and 128")
	}
	return nil
}

// counter turns concurrent byte increments into a monotonic, clamped total.
// sub takes back bytes of a failed attempt without reporting a lower value:
// the report resumes once the running total passes what was already shown.
type counter struct {
	total, last atomic.Int64
	size        int64
	report      func(int64)
	// mu orders the reports: the value is chosen and handed to report in one
	// step, so that two parts cannot deliver theirs in the wrong order.
	mu sync.Mutex
}

func (c *counter) add(n int64) {
	if n <= 0 || c.report == nil {
		return
	}
	t := c.total.Add(n)
	if c.size > 0 && t > c.size {
		t = c.size
	}
	if t <= c.last.Load() {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if t > c.last.Load() {
		c.last.Store(t)
		c.report(t)
	}
}

func (c *counter) sub(n int64) {
	if n > 0 && c.report != nil {
		c.total.Add(-n)
	}
}

// UploadBytes puts a small in-memory object.
func (c *Client) UploadBytes(ctx context.Context, bucket, key, contentType string, data []byte) (*s3.PutObjectOutput, error) {
	in := &s3.PutObjectInput{Bucket: &bucket, Key: &key, Body: bytes.NewReader(data)}
	if contentType != "" {
		in.ContentType = &contentType
	}
	return c.sdk.PutObject(ctx, in)
}

type progressWriter struct {
	w io.WriterAt
	c *counter
}

func (p *progressWriter) WriteAt(b []byte, off int64) (int, error) {
	n, err := p.w.WriteAt(b, off)
	p.c.add(int64(n))
	return n, err
}

// ErrSizeExceeded reports a download whose service sent more bytes than the
// expected size (TransferOptions.SizeKnown).
var ErrSizeExceeded = errors.New("the service sent more bytes than the object has")

// boundedWriter refuses any write that reaches beyond size: nothing past it is
// ever written, and hit says that one was refused.
type boundedWriter struct {
	w    io.WriterAt
	size int64
	hit  atomic.Bool // a write was refused
}

func (b *boundedWriter) WriteAt(p []byte, off int64) (int, error) {
	if off < 0 || off > b.size || int64(len(p)) > b.size-off {
		b.hit.Store(true)
		return 0, ErrSizeExceeded
	}
	return b.w.WriteAt(p, off)
}

// errRangeIgnored reports a service that answered a ranged GET with the whole
// object and no Content-Range header.
var errRangeIgnored = errors.New("the service ignored the Range header")

// rangeCheckClient stops a ranged download at the first response that carries
// more bytes than the range asked for. Without it the SDK writes the first part
// from that response, hits the end of its buffer and reports a bare EOF. The
// bodies it hands out are gathered (see gatherBody).
type rangeCheckClient struct{ *s3.Client }

func (r rangeCheckClient) GetObject(ctx context.Context, in *s3.GetObjectInput, opts ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	out, err := r.Client.GetObject(ctx, in, opts...)
	if err != nil {
		return out, err
	}
	if in.Range != nil && out.ContentRange == nil && out.ContentLength != nil {
		var start, end int64
		if _, e := fmt.Sscanf(*in.Range, "bytes=%d-%d", &start, &end); e == nil && *out.ContentLength > end-start+1 {
			out.Body.Close()
			return nil, errRangeIgnored
		}
	}
	out.Body = gatherBody{out.Body}
	return out, nil
}

// downloadGather is how many bytes of a response body are collected before
// they are written to the destination. A read returns what one TCP segment or
// TLS record brought (16 to 32 KiB at most), and writing each of them
// separately costs a system call, a progress report and a pass through the
// file system per read: over loopback that is 40 to 60% of the CPU time of a
// download.
const downloadGather = 256 << 10

// downloadFlushAfter bounds how long collected bytes wait for more: on a slow
// or throttled connection every read is written (and reported as progress)
// about as soon as before. Only a read that blocks holds back what was
// collected before it, less than downloadGather bytes per range.
var downloadFlushAfter = 100 * time.Millisecond

// gatherBuffers lends the buffers. It keeps at most gatherKeep idle ones and
// frees them once no download has returned one for gatherIdle, so a finished
// transfer leaves nothing behind (a sync.Pool would hold one buffer per
// processor while transfers run).
var gatherBuffers bufferPool

const (
	gatherKeep = 8
	gatherIdle = 10 * time.Second
)

type bufferPool struct {
	mu    sync.Mutex
	free  [][]byte
	timer *time.Timer
}

func (p *bufferPool) get() []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	if n := len(p.free); n > 0 {
		b := p.free[n-1]
		p.free[n-1] = nil
		p.free = p.free[:n-1]
		return b
	}
	return make([]byte, downloadGather)
}

func (p *bufferPool) put(b []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.free) < gatherKeep {
		p.free = append(p.free, b)
	}
	if p.timer == nil {
		p.timer = time.AfterFunc(gatherIdle, p.drop)
	} else {
		p.timer.Reset(gatherIdle)
	}
}

func (p *bufferPool) drop() {
	p.mu.Lock()
	p.free = nil
	p.mu.Unlock()
}

// gatherBody is a response body that io.Copy drains in large writes: the
// transfer manager copies every range with io.Copy, which prefers the
// source's WriteTo over its own 32 KiB buffer.
type gatherBody struct{ io.ReadCloser }

func (b gatherBody) WriteTo(w io.Writer) (int64, error) {
	buf := gatherBuffers.get()
	defer gatherBuffers.put(buf)
	var total int64
	for {
		n, rerr := b.fill(buf)
		if n > 0 {
			m, werr := w.Write(buf[:n])
			total += int64(m)
			if werr != nil {
				return total, werr
			}
			if m != n {
				return total, io.ErrShortWrite
			}
		}
		if rerr == io.EOF {
			return total, nil
		}
		if rerr != nil {
			return total, rerr
		}
	}
}

// fill reads until buf is full, the body ends or fails, or the bytes read so
// far have waited downloadFlushAfter.
func (b gatherBody) fill(buf []byte) (n int, err error) {
	var first time.Time
	for n < len(buf) {
		m, err := b.Read(buf[n:])
		n += m
		if err != nil {
			return n, err
		}
		if m == 0 || n == len(buf) {
			continue
		}
		if now := time.Now(); first.IsZero() {
			first = now
		} else if now.Sub(first) >= downloadFlushAfter {
			break
		}
	}
	return n, nil
}

// Download fetches an object into w with ranged parallel GETs. Progress is O(1)
// per write; bytes rewritten by a retried range are clamped by opts.Size. A
// service that ignores Range is read once, over a single connection.
func (c *Client) Download(ctx context.Context, in *s3.GetObjectInput, w io.WriterAt, opts TransferOptions) (int64, error) {
	if err := opts.validate(); err != nil {
		return 0, err
	}
	if in == nil || w == nil {
		return 0, errors.New("download requires input and writer")
	}
	if opts.Progress != nil {
		w = &progressWriter{w: w, c: &counter{size: opts.Size, report: opts.Progress}}
	}
	var bound *boundedWriter
	if opts.SizeKnown {
		bound = &boundedWriter{w: w, size: opts.Size}
		w = bound
	}
	d := tm.New(rangeCheckClient{c.sdk}, func(o *tm.Options) {
		o.PartSizeBytes = defaultTransferPart
		if opts.PartSize > 0 {
			o.PartSizeBytes = opts.PartSize
		}
		if opts.Concurrency > 0 {
			o.Concurrency = opts.Concurrency
		}
		// Byte ranges work on every S3-compatible service; part-number GETs
		// do not. The app verifies downloads itself, so the GETs do not ask
		// for checksums the service might not keep.
		o.GetObjectType = tmtypes.GetObjectType(tmtypes.GetObjectRanges)
		o.DisableChecksumValidation = true
	})
	out, err := d.DownloadObject(TransferContext(ctx), downloadInput(in, w))
	var n int64
	if out != nil {
		n = aws.ToInt64(out.ContentLength)
	}
	if err != nil && bound != nil && bound.hit.Load() {
		// The transfer manager reports a failed write as text; say what it was.
		return n, ErrSizeExceeded
	}
	if errors.Is(err, errRangeIgnored) {
		// A canceled download is reported as canceled, whichever response was
		// in flight when it happened.
		if ctx.Err() != nil {
			return n, context.Cause(ctx)
		}
		if in.Range == nil {
			return c.downloadWhole(ctx, in, w)
		}
	}
	return n, err
}

// downloadInput maps a GetObject request to the transfer manager's input.
func downloadInput(in *s3.GetObjectInput, w io.WriterAt) *tm.DownloadObjectInput {
	return &tm.DownloadObjectInput{
		Bucket: in.Bucket, Key: in.Key, WriterAt: w,
		ExpectedBucketOwner:        in.ExpectedBucketOwner,
		IfMatch:                    in.IfMatch,
		IfModifiedSince:            in.IfModifiedSince,
		IfNoneMatch:                in.IfNoneMatch,
		IfUnmodifiedSince:          in.IfUnmodifiedSince,
		Range:                      in.Range,
		RequestPayer:               tmtypes.RequestPayer(in.RequestPayer),
		ResponseCacheControl:       in.ResponseCacheControl,
		ResponseContentDisposition: in.ResponseContentDisposition,
		ResponseContentEncoding:    in.ResponseContentEncoding,
		ResponseContentLanguage:    in.ResponseContentLanguage,
		ResponseContentType:        in.ResponseContentType,
		ResponseExpires:            in.ResponseExpires,
		SSECustomerAlgorithm:       in.SSECustomerAlgorithm,
		SSECustomerKey:             in.SSECustomerKey,
		SSECustomerKeyMD5:          in.SSECustomerKeyMD5,
		VersionID:                  in.VersionId,
	}
}

// downloadWhole streams the object with one unranged GET.
func (c *Client) downloadWhole(ctx context.Context, in *s3.GetObjectInput, w io.WriterAt) (int64, error) {
	out, err := c.sdk.GetObject(TransferContext(ctx), in)
	if err != nil {
		return 0, err
	}
	defer out.Body.Close()
	n, err := gatherBody{out.Body}.WriteTo(io.NewOffsetWriter(w, 0))
	if err == nil && out.ContentLength != nil && n != *out.ContentLength {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}
