package storage

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsmiddleware "github.com/aws/aws-sdk-go-v2/aws/middleware"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

func FuzzContentMD5PreservesTheBody(f *testing.F) {
	f.Add([]byte(`<Delete><Object><Key>a&amp;b</Key></Object></Delete>`), uint16(0))
	f.Add([]byte("prefix and a body"), uint16(11))
	f.Fuzz(func(t *testing.T, data []byte, offset uint16) {
		if len(data) == 0 || len(data) > 4096 {
			return
		}
		// Start after a prefix so the rewind has to restore the original offset.
		start := int(offset) % len(data)
		body := bytes.NewReader(data)
		if _, err := body.Seek(int64(start), io.SeekStart); err != nil {
			t.Fatal(err)
		}
		req, err := smithyhttp.NewStackRequest().(*smithyhttp.Request).SetStream(body)
		if err != nil {
			t.Fatal(err)
		}
		ctx := awsmiddleware.SetOperationName(context.Background(), "DeleteObjects")
		called := false
		_, _, err = contentMD5{}.HandleBuild(ctx, middleware.BuildInput{Request: req}, middleware.BuildHandlerFunc(
			func(_ context.Context, in middleware.BuildInput) (middleware.BuildOutput, middleware.Metadata, error) {
				called = true
				r := in.Request.(*smithyhttp.Request)
				sent, err := io.ReadAll(r.GetStream())
				if err != nil || !bytes.Equal(sent, data[start:]) {
					t.Fatalf("checksum changed the request body at offset %d: %v", start, err)
				}
				want := md5.Sum(sent)
				if got := r.Header.Get("Content-MD5"); got != base64.StdEncoding.EncodeToString(want[:]) {
					t.Fatalf("Content-MD5 = %q for body %x", got, sent)
				}
				return middleware.BuildOutput{}, middleware.Metadata{}, nil
			}))
		if err != nil || !called {
			t.Fatalf("called next = %t, error = %v", called, err)
		}
	})
}

// The operations given Content-MD5 are those the SDK in go.mod marks as
// needing a checksum: an SDK update that adds one fails here.
func TestChecksumRequiredMatchesSDK(t *testing.T) {
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go command")
	}
	out, err := exec.Command(gobin, "list", "-m", "-f", "{{.Dir}}", "github.com/aws/aws-sdk-go-v2/service/s3").Output()
	if err != nil {
		t.Skipf("go list: %v", err)
	}
	files, err := filepath.Glob(filepath.Join(strings.TrimSpace(string(out)), "api_op_*.go"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no SDK operations found (%v)", err)
	}
	required := regexp.MustCompile(`RequireChecksum:\s*true`)
	var want []string
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if required.Match(b) {
			want = append(want, strings.TrimSuffix(strings.TrimPrefix(filepath.Base(f), "api_op_"), ".go"))
		}
	}
	var got []string
	for op := range checksumRequired {
		got = append(got, op)
	}
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("checksumRequired = %v\nthe SDK requires a checksum on %v", got, want)
	}
}

// Tencent Cloud COS refuses DeleteObjects and the other operations that need a
// checksum without Content-MD5 (issue #10). Each carries the MD5 of its body in
// every checksum mode; an operation that needs none gets no Content-MD5.
func TestContentMD5OnChecksumRequiredOperations(t *testing.T) {
	for _, mode := range []string{ChecksumAuto, ChecksumWhenRequired, ChecksumWhenSupported} {
		t.Run(mode, func(t *testing.T) {
			var mu sync.Mutex
			seen := map[string]string{} // subresource or method -> problem, "" when right
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				what := r.Method + " " + r.URL.RawQuery
				problem := ""
				if got := r.Header.Get("Content-MD5"); r.URL.RawQuery == "x-id=PutObject" {
					if got != "" {
						problem = "Content-MD5 on an operation that needs none"
					}
				} else if sum := md5.Sum(body); got != base64.StdEncoding.EncodeToString(sum[:]) {
					problem = "Content-MD5 " + got + " does not match the body"
				}
				mu.Lock()
				seen[what] = problem
				mu.Unlock()
				if r.URL.Query().Has("delete") {
					_, _ = io.WriteString(w, `<DeleteResult><Deleted><Key>a</Key></Deleted></DeleteResult>`)
				}
			}))
			defer server.Close()
			cfg := testConfig(server)
			cfg.ChecksumMode = mode
			c, err := New(context.Background(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			if rs := c.DeleteObjects(ctx, "b", []ObjectID{{Key: "a"}}); rs[0].Status != DeleteSucceeded {
				t.Errorf("DeleteObjects: %+v", rs[0])
			}
			sdk := c.S3()
			b := aws.String("b")
			calls := map[string]error{}
			_, calls["PutObjectTagging"] = sdk.PutObjectTagging(ctx, &s3.PutObjectTaggingInput{Bucket: b, Key: aws.String("a"),
				Tagging: &types.Tagging{TagSet: []types.Tag{{Key: aws.String("k"), Value: aws.String("v")}}}})
			_, calls["PutBucketCors"] = sdk.PutBucketCors(ctx, &s3.PutBucketCorsInput{Bucket: b,
				CORSConfiguration: &types.CORSConfiguration{CORSRules: []types.CORSRule{{AllowedMethods: []string{"GET"}, AllowedOrigins: []string{"*"}}}}})
			_, calls["PutBucketVersioning"] = sdk.PutBucketVersioning(ctx, &s3.PutBucketVersioningInput{Bucket: b,
				VersioningConfiguration: &types.VersioningConfiguration{Status: types.BucketVersioningStatusEnabled}})
			_, calls["PutBucketPolicy"] = sdk.PutBucketPolicy(ctx, &s3.PutBucketPolicyInput{Bucket: b, Policy: aws.String(`{"Version":"2012-10-17","Statement":[]}`)})
			_, calls["PutObject"] = sdk.PutObject(ctx, &s3.PutObjectInput{Bucket: b, Key: aws.String("a"), Body: strings.NewReader("data")})
			for op, err := range calls {
				if err != nil {
					t.Errorf("%s: %v", op, err)
				}
			}
			if len(seen) != 6 {
				t.Errorf("the server saw %d requests, want 6: %v", len(seen), seen)
			}
			for what, problem := range seen {
				if problem != "" {
					t.Errorf("%s: %s", what, problem)
				}
			}
		})
	}
}

// Directory buckets (S3 Express endpoints) take no Content-MD5: the request
// keeps the SDK's CRC32 alone.
func TestContentMD5LeavesS3ExpressAlone(t *testing.T) {
	for host, want := range map[string]bool{
		"b--usw2-az1--x-s3.s3express-usw2-az1.us-west-2.amazonaws.com": false,
		"s3express-control.us-west-2.amazonaws.com":                    false,
		"b.s3.us-west-2.amazonaws.com":                                 true,
		"cos.ap-guangzhou.myqcloud.com":                                true,
	} {
		req := smithyhttp.NewStackRequest().(*smithyhttp.Request)
		req.URL.Host = host
		req.Method = http.MethodPut
		var err error
		if req, err = req.SetStream(strings.NewReader(`<Tagging/>`)); err != nil {
			t.Fatal(err)
		}
		ctx := awsmiddleware.SetOperationName(context.Background(), "PutBucketTagging")
		_, _, err = contentMD5{}.HandleBuild(ctx, middleware.BuildInput{Request: req}, middleware.BuildHandlerFunc(
			func(ctx context.Context, in middleware.BuildInput) (middleware.BuildOutput, middleware.Metadata, error) {
				return middleware.BuildOutput{}, middleware.Metadata{}, nil
			}))
		if err != nil {
			t.Fatal(err)
		}
		if got := req.Header.Get("Content-MD5") != ""; got != want {
			t.Errorf("%s: Content-MD5 set %v, want %v", host, got, want)
		}
	}
}
