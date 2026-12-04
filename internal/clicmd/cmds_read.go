package clicmd

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/DejavuMoe/Pail/internal/app"
)

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func setupBuckets(c *cli, fs *flag.FlagSet) runner {
	return func(ctx context.Context, pos []string) error {
		if len(pos) != 0 {
			return usagef("buckets takes no arguments")
		}
		bs, err := c.svc.Buckets(ctx, c.acct.ID)
		if err != nil {
			return err
		}
		c.printBuckets(bs)
		return nil
	}
}

// printBuckets prints one line per bucket. A bucket the account names with a
// folder is printed as bucket/folder/, the path to give ls.
func (c *cli) printBuckets(bs []app.Bucket) {
	if c.g.json {
		for _, b := range bs {
			o := map[string]any{"type": "bucket", "name": b.Name, "region": b.Region, "created": b.Created}
			if b.Prefix != "" {
				o["prefix"] = b.Prefix
			}
			c.emit(o)
		}
		c.emit(map[string]any{"type": "summary", "command": "buckets", "ok": true, "count": len(bs)})
		return
	}
	for _, b := range bs {
		name := b.Name
		if b.Prefix != "" {
			name += "/" + b.Prefix
		}
		fmt.Fprintf(c.io.Stdout, "%s  %-14s %s\n", fmtTime(b.Created), orDash(b.Region), name)
	}
}

func setupLs(c *cli, fs *flag.FlagSet) runner {
	rec := fs.Bool("r", false, "recursive: list every key below the prefix")
	fs.BoolVar(rec, "recursive", false, "same as -r")
	return func(ctx context.Context, pos []string) error {
		if len(pos) == 0 {
			bs, err := c.svc.Buckets(ctx, c.acct.ID)
			if err != nil {
				return err
			}
			c.printBuckets(bs)
			return nil
		}
		if len(pos) != 1 {
			return usagef("ls takes one s3:// path")
		}
		p, err := parseS3(pos[0])
		if err != nil {
			return err
		}
		prefix := folderPrefix(p.Key)
		var objs, folders int
		var bytes int64
		out := c.pageOutput()
		defer out.flush()
		list := func(prefix string) error {
			tok := ""
			for {
				page, err := c.svc.List(ctx, c.loc(p.Bucket, prefix), app.ListOptions{Flat: *rec, Token: tok})
				if err != nil {
					return err
				}
				for _, e := range page.Entries {
					rel := strings.TrimPrefix(e.Key, prefix)
					if e.Folder {
						folders++
						out.lsFolder(e.Key, rel)
						continue
					}
					objs++
					bytes += e.Size
					out.lsObject(e.Key, rel, e.Size, e.Modified, e.StorageClass, e.ETag)
				}
				// A page is on screen before the next one is asked for.
				out.flush()
				if page.NextToken == "" {
					return nil
				}
				tok = page.NextToken
			}
		}
		if err := list(prefix); err != nil {
			return err
		}
		if objs+folders == 0 && p.Key != "" && !strings.HasSuffix(p.Key, "/") {
			// Not a folder: maybe a single object.
			info, err := c.svc.Head(ctx, c.loc(p.Bucket, ""), p.Key, "")
			if err == nil {
				objs++
				bytes += info.Size
				out.lsObject(info.Key, info.Key, info.Size, info.Modified, info.StorageClass, info.ETag)
			} else if !app.IsKind(err, app.ErrNotFound) {
				return err
			}
		}
		out.flush()
		if c.g.json {
			c.emit(map[string]any{"type": "summary", "command": "ls", "ok": true, "objects": objs, "folders": folders, "bytes": bytes})
		} else {
			c.infof("%d objects, %d folders, %s", objs, folders, humanSize(bytes))
		}
		return nil
	}
}

// pageOutput collects what a listing command prints and writes it to stdout a
// page at a time. Printing a listing of many thousands of keys one write per
// entry costs more than listing them.
type pageOutput struct {
	c    *cli
	w    *bufio.Writer
	enc  *json.Encoder // the encoder of cli.emit, on w
	line []byte
	obj  lsObjectRecord
	dir  lsFolderRecord
}

func (c *cli) pageOutput() *pageOutput {
	o := &pageOutput{c: c, w: bufio.NewWriterSize(c.io.Stdout, 64<<10)}
	o.enc = json.NewEncoder(o.w)
	o.enc.SetEscapeHTML(false)
	return o
}

// emit is cli.emit through the buffer.
func (o *pageOutput) emit(v any) {
	if o.c.outputErr == nil {
		o.c.outputErr = o.enc.Encode(v)
	}
}

// flush writes what was collected. It must run before anything else is
// printed, and before waiting for the network. A failed write of JSON output
// is reported like one of cli.emit; of plain lines, as before, not at all.
func (o *pageOutput) flush() {
	if err := o.w.Flush(); err != nil && o.c.g.json && o.c.outputErr == nil {
		o.c.outputErr = err
	}
}

// The --json records of ls, with their fields in the order of their names:
// the order in which the maps of cli.emit are written.
type lsFolderRecord struct {
	Key  string `json:"key"`
	Type string `json:"type"`
}

type lsObjectRecord struct {
	ETag         string    `json:"etag"`
	Key          string    `json:"key"`
	Modified     time.Time `json:"modified"`
	Size         int64     `json:"size"`
	StorageClass string    `json:"storageClass"`
	Type         string    `json:"type"`
}

// lsFolderIndent stands where an object line has its time and size.
var lsFolderIndent = strings.Repeat(" ", 30) + "  PRE "

// lsFolder prints the ls line of a folder; rel is its key below the listed prefix.
func (o *pageOutput) lsFolder(key, rel string) {
	if o.c.g.json {
		o.dir = lsFolderRecord{Key: key, Type: "folder"}
		o.emit(&o.dir)
		return
	}
	b := append(o.line[:0], lsFolderIndent...)
	b = append(b, rel...)
	b = append(b, '\n')
	o.w.Write(b)
	o.line = b
}

// lsObject prints the ls line of an object.
func (o *pageOutput) lsObject(key, rel string, size int64, modified time.Time, storageClass, etag string) {
	if o.c.g.json {
		o.obj = lsObjectRecord{ETag: etag, Key: key, Modified: modified, Size: size, StorageClass: storageClass, Type: "object"}
		o.emit(&o.obj)
		return
	}
	// "%s %12s  %s\n" of fmtTime, humanSize and rel.
	b := o.line[:0]
	if modified.IsZero() {
		b = append(b, '-')
	} else {
		b = modified.UTC().AppendFormat(b, "2006-01-02 15:04:05")
	}
	b = append(b, ' ')
	var tmp [32]byte
	hs := appendHumanSize(tmp[:0], size)
	for i := len(hs); i < 12; i++ {
		b = append(b, ' ')
	}
	b = append(b, hs...)
	b = append(b, ' ', ' ')
	b = append(b, rel...)
	b = append(b, '\n')
	o.w.Write(b)
	o.line = b
}

// appendHumanSize appends humanSize(n) to dst.
func appendHumanSize(dst []byte, n int64) []byte {
	const unit = 1024
	if n < unit {
		return append(strconv.AppendInt(dst, n, 10), " B"...)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit && exp < 5; m /= unit {
		div *= unit
		exp++
	}
	dst = strconv.AppendFloat(dst, float64(n)/float64(div), 'f', 1, 64)
	return append(dst, ' ', "KMGTPE"[exp], 'i', 'B')
}

func setupVersions(c *cli, fs *flag.FlagSet) runner {
	return func(ctx context.Context, pos []string) error {
		if len(pos) != 1 {
			return usagef("versions takes one s3://bucket/prefix/ path")
		}
		p, err := parseS3(pos[0])
		if err != nil {
			return err
		}
		vs, err := c.listVersions(ctx, c.loc(p.Bucket, folderPrefix(p.Key)), "")
		if err != nil {
			return err
		}
		if len(vs) == 0 && p.Key != "" && !strings.HasSuffix(p.Key, "/") {
			// Not a folder: maybe a single object, like ls.
			if vs, err = c.listVersions(ctx, c.loc(p.Bucket, parentPrefix(p.Key)), p.Key); err != nil {
				return err
			}
		}
		markers := 0
		out := c.pageOutput()
		defer out.flush()
		for _, v := range vs {
			if v.DeleteMarker {
				markers++
			}
			if c.g.json {
				out.emit(map[string]any{"type": "version", "key": v.Key, "versionId": v.VersionID, "latest": v.Latest,
					"deleteMarker": v.DeleteMarker, "size": v.Size, "modified": v.Modified, "etag": v.ETag, "storageClass": v.StorageClass})
				continue
			}
			kind := humanSize(v.Size)
			if v.DeleteMarker {
				kind = "DELETE-MARKER"
			}
			latest := ""
			if v.Latest {
				latest = " (latest)"
			}
			fmt.Fprintf(out.w, "%s %13s  %s  %s%s\n", fmtTime(v.Modified), kind, v.VersionID, v.Key, latest)
		}
		out.flush()
		if c.g.json {
			c.emit(map[string]any{"type": "summary", "command": "versions", "ok": true, "count": len(vs), "deleteMarkers": markers})
		}
		return nil
	}
}

// listVersions pages through ListVersions below loc.Prefix. With onlyKey set it
// returns the versions of that key only and stops once the keys sort past it.
func (c *cli) listVersions(ctx context.Context, loc app.Location, onlyKey string) ([]app.Version, error) {
	var out []app.Version
	km, vm := "", ""
	for {
		page, err := c.svc.ListVersions(ctx, loc, km, vm)
		if err != nil {
			return nil, err
		}
		past := false
		for _, v := range page.Versions {
			if onlyKey != "" {
				if v.Key == onlyKey {
					out = append(out, v)
				}
				if v.Key > onlyKey {
					past = true
				}
				continue
			}
			out = append(out, v)
		}
		if past || page.NextKeyMarker == "" && page.NextVersionMarker == "" {
			return out, nil
		}
		km, vm = page.NextKeyMarker, page.NextVersionMarker
	}
}

// setupURL prints the address of an object: its CDN link when the account has
// one for the bucket, else the public S3 address. No request is made.
func setupURL(c *cli, fs *flag.FlagSet) runner {
	kind := fs.String("kind", "", "cdn or public (default: cdn when configured, else public)")
	return func(ctx context.Context, pos []string) error {
		if len(pos) != 1 {
			return usagef("url takes one s3://bucket/key path")
		}
		p, err := parseS3(pos[0])
		if err != nil {
			return err
		}
		if p.Key == "" || strings.HasSuffix(p.Key, "/") {
			return usagef("url needs an object key, not a prefix")
		}
		k := strings.ToLower(*kind)
		switch k {
		case "", "cdn", "public":
		default:
			return usagef("--kind must be cdn or public, not %q", *kind)
		}
		loc := c.loc(p.Bucket, "")
		u := ""
		if k != "public" {
			if u = c.svc.CDNURL(loc, p.Key); u != "" {
				k = "cdn"
			}
		}
		if u == "" {
			if k == "cdn" {
				return &exitErr{exitFailure, fmt.Sprintf("no CDN URL is configured for bucket %s on account %s; set one in the Pail desktop app (Edit account)", p.Bucket, c.acct.Name)}
			}
			k, u = "public", c.svc.PublicURL(loc, p.Key)
		}
		if c.g.json {
			c.emit(map[string]any{"type": "url", "kind": k, "url": u})
			c.emit(map[string]any{"type": "summary", "command": "url", "ok": true})
			return nil
		}
		fmt.Fprintln(c.io.Stdout, u)
		return nil
	}
}

func setupPresign(c *cli, fs *flag.FlagSet) runner {
	expires := fs.Duration("expires", time.Hour, "URL lifetime")
	method := fs.String("method", "GET", "GET or PUT")
	vid := fs.String("version-id", "", "object version")
	return func(ctx context.Context, pos []string) error {
		if len(pos) != 1 {
			return usagef("presign takes one s3://bucket/key path")
		}
		p, err := parseS3(pos[0])
		if err != nil {
			return err
		}
		if p.Key == "" || strings.HasSuffix(p.Key, "/") {
			return usagef("presign needs an object key, not a prefix")
		}
		m := strings.ToUpper(*method)
		if m != "GET" && m != "PUT" {
			return usagef("--method must be GET or PUT")
		}
		if *expires <= 0 {
			return usagef("--expires must be positive")
		}
		u, err := c.svc.PresignURL(ctx, c.loc(p.Bucket, ""), p.Key, *vid, m, *expires)
		if err != nil {
			return err
		}
		if c.g.json {
			c.emit(map[string]any{"type": "presign", "url": u, "method": m, "key": p.Key, "versionId": *vid, "expiresInSeconds": int64(expires.Seconds())})
			c.emit(map[string]any{"type": "summary", "command": "presign", "ok": true})
			return nil
		}
		fmt.Fprintln(c.io.Stdout, u)
		return nil
	}
}
