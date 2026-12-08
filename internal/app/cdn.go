package app

import (
	"errors"
	"net/url"
	"strings"

	"github.com/DejavuMoe/Pail/internal/storage"
)

const (
	cdnPlaceBucket = "{bucket}"
	cdnPlaceKey    = "{key}"
)

// normalizeCDN trims and validates the CDN settings of a.
func normalizeCDN(a *Account) error {
	var err error
	if a.CDNURL, err = NormalizeCDNURL(a.CDNURL); err != nil {
		return err
	}
	a.CDNBuckets, err = NormalizeCDNBuckets(a.CDNBuckets)
	return err
}

// NormalizeCDNURL trims and validates a CDN base URL or template. A base URL
// ("https://cdn.example.com") yields <base>/<bucket>/<key>; a template must
// contain {key} and may contain {bucket}. Empty is valid (no CDN).
func NormalizeCDNURL(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	tmpl := strings.Contains(s, cdnPlaceKey)
	if !tmpl && strings.Contains(s, cdnPlaceBucket) {
		return s, errors.New("CDN URL template with {bucket} must also contain {key}")
	}
	if !tmpl {
		s = strings.TrimRight(s, "/")
	}
	if authority, _ := cdnAuthority(s); strings.Contains(authority, cdnPlaceKey) {
		return s, errors.New("CDN URL may use {key} only in the path")
	}
	sample := strings.NewReplacer(cdnPlaceBucket, "bucket", cdnPlaceKey, "key").Replace(s)
	u, err := url.Parse(sample)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(sample, "?#") {
		return s, errors.New("CDN URL must be an http(s) URL without credentials, query or fragment")
	}
	return s, nil
}

// NormalizeCDNBuckets trims the names, drops empty and duplicate entries and
// checks that each is a valid bucket name. An empty result is nil (all buckets).
func NormalizeCDNBuckets(list []string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, b := range list {
		b = strings.TrimSpace(b)
		if b == "" || seen[b] {
			continue
		}
		if err := bmValidateBucketName(b); err != nil {
			return nil, errors.New("CDN buckets: " + b + ": " + err.Error())
		}
		seen[b] = true
		out = append(out, b)
	}
	return out, nil
}

// CDNURL returns the CDN link of an object, or "" when the account has no CDN
// configured, the bucket is excluded by the account's CDN bucket list, the
// bucket is empty, the account is unknown, or key is a folder ("" or ends in "/").
// No request is made.
func (s *Service) CDNURL(loc Location, key string) string {
	s.mu.Lock()
	rec, ok := s.accountLocked(loc.AccountID)
	s.mu.Unlock()
	if !ok || rec.CDNURL == "" || loc.Bucket == "" || key == "" || strings.HasSuffix(key, "/") {
		return ""
	}
	if len(rec.CDNBuckets) > 0 {
		found := false
		for _, b := range rec.CDNBuckets {
			if b == loc.Bucket {
				found = true
				break
			}
		}
		if !found {
			return ""
		}
	}
	tmpl := rec.CDNURL
	if !strings.Contains(tmpl, cdnPlaceKey) {
		tmpl = strings.TrimRight(tmpl, "/") + "/" + cdnPlaceBucket + "/" + cdnPlaceKey
	}
	return cdnLink(tmpl, loc.Bucket, storage.EscapePath(key))
}

// cdnAuthority is the host part of the template tmpl (after the scheme, up to
// the first slash) and the index where it ends.
func cdnAuthority(tmpl string) (authority string, end int) {
	start := 0
	if i := strings.Index(tmpl, "://"); i >= 0 {
		start = i + 3
	}
	end = len(tmpl)
	if i := strings.IndexByte(tmpl[start:], '/'); i >= 0 {
		end = start + i
	}
	return tmpl[start:end], end
}

// cdnLink fills the template tmpl for a bucket and an escaped key. A bucket in
// the host must be a plain host name part, or the link is refused (""): a name
// with a slash, an @ or a colon would move the link to another host. A bucket
// in the path is escaped as a path segment. The result must be an http(s) link
// to the host the template names, else it is refused too.
func cdnLink(tmpl, bucket, esc string) string {
	authority, end := cdnAuthority(tmpl)
	if strings.Contains(authority, cdnPlaceKey) {
		return ""
	}
	host := authority
	if strings.Contains(authority, cdnPlaceBucket) {
		if !cdnHostPart(bucket) {
			return ""
		}
		host = strings.ReplaceAll(authority, cdnPlaceBucket, bucket)
	}
	path := strings.NewReplacer(cdnPlaceBucket, url.PathEscape(bucket), cdnPlaceKey, esc).Replace(tmpl[end:])
	link := tmpl[:end-len(authority)] + host + path
	u, err := url.Parse(link)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || !strings.EqualFold(u.Host, host) {
		return ""
	}
	return link
}

// cdnHostPart reports whether s can stand in a host name: letters, digits,
// hyphens, underscores and periods between them.
func cdnHostPart(s string) bool {
	if s == "" || len(s) > 253 || s[0] == '.' || s[len(s)-1] == '.' || strings.Contains(s, "..") {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

// HasCDN reports whether objects of loc's bucket get a CDN link (key-independent).
func (s *Service) HasCDN(loc Location) bool {
	return s.CDNURL(loc, "x") != ""
}
