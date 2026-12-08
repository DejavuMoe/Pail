package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/DejavuMoe/Pail/internal/storage"
)

// pagingServer answers every listing with a truncated page whose next position
// is next(n), n counting from 1; a version listing carries a version marker.
func pagingServer(t *testing.T, next func(n int) (token, versionMarker string), pages int) (*storage.Client, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(n.Add(1))
		tok, ver := next(i)
		truncated := i < pages
		w.Header().Set("Content-Type", "application/xml")
		if r.URL.Query().Has("versions") {
			fmt.Fprintf(w, `<ListVersionsResult><Name>b</Name><IsTruncated>%t</IsTruncated><NextKeyMarker>%s</NextKeyMarker><NextVersionIdMarker>%s</NextVersionIdMarker>`+
				`<Version><Key>k%d</Key><VersionId>v</VersionId><IsLatest>true</IsLatest><Size>1</Size></Version></ListVersionsResult>`, truncated, tok, ver, i)
			return
		}
		fmt.Fprintf(w, `<ListBucketResult><Name>b</Name><IsTruncated>%t</IsTruncated><NextContinuationToken>%s</NextContinuationToken>`+
			`<Contents><Key>k%d</Key><Size>1</Size></Contents></ListBucketResult>`, truncated, tok, i)
	}))
	t.Cleanup(srv.Close)
	c, err := storage.New(context.Background(), storage.Config{
		Endpoint: srv.URL, Region: "us-east-1", AccessKeyID: "ak", SecretAccessKey: "sk", UsePathStyle: true, HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return c, &n
}

// A service that hands out the same page position twice would be followed for
// ever: the listing stops with an error at the repeat, whichever lister it is.
func TestBulkListingStopsAtRepeatedPagePosition(t *testing.T) {
	same := func(int) (string, string) { return "T", "V" }
	for _, c := range []struct {
		name string
		lst  func(*storage.Client, string) bkLister
	}{{"objects", bkListObjects}, {"versions", bkListVersions}, {"deleted", bkListDeleted}} {
		t.Run(c.name, func(t *testing.T) {
			cl, requests := pagingServer(t, same, 1000)
			err := c.lst(cl, "b")(context.Background(), bkScan{}, func([]bkObj, string) error { return nil })
			if err == nil || !strings.Contains(err.Error(), "repeated a page position") {
				t.Fatalf("error %v, want the repeated position's", err)
			}
			if n := requests.Load(); n != 2 {
				t.Errorf("%d requests, want 2: the second one gave the repeat", n)
			}
		})
	}
}

// Distinct positions, and a version marker that alone differs, are no loop.
func TestBulkListingFollowsDistinctPagePositions(t *testing.T) {
	for _, c := range []struct {
		name string
		lst  func(*storage.Client, string) bkLister
		next func(int) (string, string)
	}{
		{"objects", bkListObjects, func(n int) (string, string) { return fmt.Sprint("T", n), "" }},
		{"versions", bkListVersions, func(n int) (string, string) { return "K", fmt.Sprint("V", n) }},
		{"deleted", bkListDeleted, func(n int) (string, string) { return "K", fmt.Sprint("V", n) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			cl, requests := pagingServer(t, c.next, 5)
			if err := c.lst(cl, "b")(context.Background(), bkScan{}, func([]bkObj, string) error { return nil }); err != nil {
				t.Fatal(err)
			}
			if n := requests.Load(); n != 5 {
				t.Errorf("%d requests, want 5", n)
			}
		})
	}
}
