package app

import (
	"context"
	"strings"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/DejavuMoe/Pail/internal/storage"
)

// A folder of more than one page is listed at the pace of one request after
// another, each waiting for the token of the one before. When its first page
// lies in one or two of its sub-folders, and it has only a few of them, they
// are listed on their own instead, several at a time: the totals do not
// depend on the order. This costs requests the plain listing would not make,
// and the limits below bound them: the page that showed where the keys lie,
// the listing of the sub-folders, and a last page per sub-folder.
const (
	folderSizeListers = 8  // requests of one FolderSize in flight at most
	folderSizeSplit   = 32 // sub-folders at most that are listed on their own
	folderSizeSpan    = 2  // sub-folders at most that the first page lies in
)

// FolderSize totals the current objects below loc.Prefix, a folder ("a/b/")
// or, empty, the whole bucket: everything nested under it, folder
// placeholders included. S3 keeps no folder sizes, so this lists the whole
// prefix, a page of up to 1,000 keys per request, and takes as long as the
// folder is large; unlike Estimate it does not stop at a limit, and ends
// only with the listing or ctx. progress, when not nil, receives the running
// total after every page, on the calling goroutine. Older versions, delete
// markers and incomplete multipart uploads are not counted.
//
// A large folder made of a few sub-folders is listed several sub-folders at
// a time, up to the bulk workers of the settings and folderSizeListers; with
// one bulk worker every request follows the one before.
func (s *Service) FolderSize(ctx context.Context, loc Location, progress func(Estimate)) (Estimate, error) {
	const op = "FolderSize"
	c, err := s.bucketClient(ctx, op, loc)
	if err != nil {
		return Estimate{}, err
	}
	w := sizeWalk{c: c, bucket: loc.Bucket, listers: min(s.bkWorkers(), folderSizeListers), progress: progress}
	if err := w.folder(ctx, loc.Prefix); err != nil {
		return Estimate{}, classify(op, err)
	}
	return w.est, nil
}

// sizeWalk is one FolderSize. est and progress belong to the goroutine that
// called it.
type sizeWalk struct {
	c        *storage.Client
	bucket   string
	listers  int
	progress func(Estimate)
	est      Estimate
}

// list asks for one page below prefix: of everything, or with delimited of
// what lies directly in it.
func (w *sizeWalk) list(ctx context.Context, prefix, token string, delimited bool) (*s3.ListObjectsV2Output, error) {
	in := &s3.ListObjectsV2Input{
		Bucket: aws.String(w.bucket), MaxKeys: aws.Int32(bkPageSize), EncodingType: types.EncodingTypeUrl,
	}
	if prefix != "" {
		in.Prefix = aws.String(prefix)
	}
	if delimited {
		in.Delimiter = aws.String("/")
	}
	if token != "" {
		in.ContinuationToken = aws.String(token)
	}
	out, err := w.c.S3().ListObjectsV2(ctx, in, storage.FastList)
	if err != nil {
		return nil, classify("List", err)
	}
	return out, nil
}

// sizeNext is the token of the page after out, "" after the last one.
func sizeNext(out *s3.ListObjectsV2Output) (string, error) {
	if !aws.ToBool(out.IsTruncated) {
		return "", nil
	}
	tok := aws.ToString(out.NextContinuationToken)
	if tok == "" {
		return "", opErr("List", ErrOther, "the service reported a truncated listing without a continuation token")
	}
	return tok, nil
}

// sizeOf totals the objects of a page.
func sizeOf(out *s3.ListObjectsV2Output) (p Estimate) {
	for i := range out.Contents {
		p.Objects++
		p.Bytes += aws.ToInt64(out.Contents[i].Size)
	}
	return p
}

// add counts a page and reports the new total.
func (w *sizeWalk) add(p Estimate) {
	w.est.Objects += p.Objects
	w.est.Bytes += p.Bytes
	if w.progress != nil && p.Objects > 0 {
		w.progress(w.est)
	}
}

// folder totals everything below prefix.
func (w *sizeWalk) folder(ctx context.Context, prefix string) error {
	first, err := w.list(ctx, prefix, "", false)
	if err != nil {
		return err
	}
	if aws.ToBool(first.IsTruncated) && w.listers > 1 && sizeSpan(first, prefix) <= folderSizeSpan {
		if folders, direct := w.split(ctx, prefix); folders != nil {
			// The keys of the first page are listed again below their folders.
			w.add(direct)
			if err := ctx.Err(); err != nil {
				return err
			}
			return w.folders(ctx, folders)
		}
	}
	for out := first; ; {
		w.add(sizeOf(out))
		if err := ctx.Err(); err != nil {
			return err
		}
		tok, err := sizeNext(out)
		if tok == "" {
			return err
		}
		if out, err = w.list(ctx, prefix, tok, false); err != nil {
			return err
		}
	}
}

// sizeSpan is how many folders directly below prefix the keys of a page lie
// in: more than folderSizeSpan when they are too many to matter, or when a
// key is not below prefix at all.
func sizeSpan(out *s3.ListObjectsV2Output, prefix string) int {
	dec := bkDecoder(out.EncodingType)
	n, last := 0, ""
	for i := range out.Contents {
		key := dec(aws.ToString(out.Contents[i].Key))
		if !strings.HasPrefix(key, prefix) {
			return folderSizeSpan + 1
		}
		rel := key[len(prefix):]
		slash := strings.IndexByte(rel, '/')
		if slash < 0 {
			continue
		}
		if folder := rel[:slash+1]; n == 0 || folder != last {
			if n++; n > folderSizeSpan {
				return n
			}
			last = folder
		}
	}
	return n
}

// split asks for what lies directly in prefix. When one page answers in
// full, with two to folderSizeSplit folders, it returns them and the total of
// the objects next to them. It returns no folders for anything else, also for
// an answer that is not that of a delimiter listing (a folder outside prefix,
// a key inside a folder) or none at all: the plain listing then goes on and
// reports what is wrong.
func (w *sizeWalk) split(ctx context.Context, prefix string) (folders []string, direct Estimate) {
	out, err := w.list(ctx, prefix, "", true)
	if err != nil || aws.ToBool(out.IsTruncated) || len(out.CommonPrefixes) < 2 || len(out.CommonPrefixes) > folderSizeSplit {
		return nil, Estimate{}
	}
	dec := bkDecoder(out.EncodingType)
	for i := range out.Contents {
		key := dec(aws.ToString(out.Contents[i].Key))
		if !strings.HasPrefix(key, prefix) || strings.Contains(key[len(prefix):], "/") {
			return nil, Estimate{}
		}
	}
	seen := make(map[string]bool, len(out.CommonPrefixes))
	for _, cp := range out.CommonPrefixes {
		f := dec(aws.ToString(cp.Prefix))
		if !strings.HasPrefix(f, prefix) || seen[f] {
			return nil, Estimate{}
		}
		// One name, which may be empty ("a//"), and the slash that ends it.
		if name := f[len(prefix):]; name == "" || strings.IndexByte(name, '/') != len(name)-1 {
			return nil, Estimate{}
		}
		seen[f] = true
		folders = append(folders, f)
	}
	return folders, sizeOf(out)
}

// folders totals everything below each of the folders, up to w.listers of
// them at a time. The first failure ends the others.
func (w *sizeWalk) folders(ctx context.Context, folders []string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg     sync.WaitGroup
		pages  = make(chan Estimate)
		next   = make(chan string)
		failed sync.Once
		first  error
	)
	fail := func(err error) {
		failed.Do(func() {
			first = err
			cancel()
		})
	}
	for range min(w.listers, len(folders)) {
		wg.Go(func() {
			for folder := range next {
				for tok := ""; ; {
					out, err := w.list(ctx, folder, tok, false)
					if err != nil {
						fail(err)
						return
					}
					select {
					case pages <- sizeOf(out):
					case <-ctx.Done():
						return
					}
					if tok, err = sizeNext(out); err != nil {
						fail(err)
						return
					}
					if tok == "" {
						break
					}
				}
			}
		})
	}
	go func() {
		defer close(next)
		for _, f := range folders {
			select {
			case next <- f:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		wg.Wait()
		close(pages)
	}()
	for p := range pages {
		w.add(p)
	}
	// Every lister has returned: first is not written any more.
	if first != nil {
		return first
	}
	return ctx.Err()
}
