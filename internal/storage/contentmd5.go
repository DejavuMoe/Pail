package storage

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"fmt"
	"io"
	"strings"

	awsmiddleware "github.com/aws/aws-sdk-go-v2/aws/middleware"
	"github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

// The S3 model marks some operations as needing a checksum of their body
// (httpChecksumRequired). The SDK sent Content-MD5 on them until 2025 and now
// sends x-amz-checksum-crc32 instead, in every checksum mode. Services that
// follow the older S3 API, such as Tencent Cloud COS, refuse such a request
// without Content-MD5 ("InvalidRequest: Missing required header for this
// request: Content-MD5"), so batch deletes, bucket settings and object tags
// failed there. addContentMD5 puts the Content-MD5 of the serialized body on
// exactly those operations, as the SDK used to; AWS accepts both headers.

// checksumRequired lists the S3 operations whose request checksum the SDK
// marks as required (RequireChecksum in their input checksum middleware).
// TestChecksumRequiredMatchesSDK keeps the list in step with the SDK.
var checksumRequired = map[string]bool{
	"CreateBucketMetadataConfiguration":                true,
	"CreateBucketMetadataTableConfiguration":           true,
	"DeleteObjects":                                    true,
	"PutBucketAcl":                                     true,
	"PutBucketCors":                                    true,
	"PutBucketDefaultStorageClass":                     true,
	"PutBucketEncryption":                              true,
	"PutBucketLifecycleConfiguration":                  true,
	"PutBucketLogging":                                 true,
	"PutBucketOwnershipControls":                       true,
	"PutBucketPolicy":                                  true,
	"PutBucketReplication":                             true,
	"PutBucketRequestPayment":                          true,
	"PutBucketTagging":                                 true,
	"PutBucketVersioning":                              true,
	"PutBucketWebsite":                                 true,
	"PutObjectAcl":                                     true,
	"PutObjectLegalHold":                               true,
	"PutObjectLockConfiguration":                       true,
	"PutObjectRetention":                               true,
	"PutObjectTagging":                                 true,
	"PutPublicAccessBlock":                             true,
	"UpdateBucketMetadataAnnotationTableConfiguration": true,
	"UpdateBucketMetadataInventoryTableConfiguration":  true,
	"UpdateBucketMetadataJournalTableConfiguration":    true,
	"UpdateObjectEncryption":                           true,
}

type contentMD5 struct{}

func (contentMD5) ID() string { return "PailContentMD5" }

// HandleBuild sets Content-MD5 on a request of an operation that needs a
// checksum and has a body, unless the caller set one. Directory buckets
// (S3 Express endpoints) do not take Content-MD5 and keep the SDK's CRC32.
func (contentMD5) HandleBuild(ctx context.Context, in middleware.BuildInput, next middleware.BuildHandler) (middleware.BuildOutput, middleware.Metadata, error) {
	req, ok := in.Request.(*smithyhttp.Request)
	if !ok || !checksumRequired[awsmiddleware.GetOperationName(ctx)] || req.Header.Get("Content-MD5") != "" ||
		strings.Contains(strings.ToLower(req.URL.Host), "s3express") {
		return next.HandleBuild(ctx, in)
	}
	stream := req.GetStream()
	if stream == nil {
		return next.HandleBuild(ctx, in)
	}
	if !req.IsStreamSeekable() {
		return middleware.BuildOutput{}, middleware.Metadata{}, fmt.Errorf("content MD5: the %s body cannot be read twice", awsmiddleware.GetOperationName(ctx))
	}
	h := md5.New()
	if _, err := io.Copy(h, stream); err != nil {
		return middleware.BuildOutput{}, middleware.Metadata{}, fmt.Errorf("content MD5: %w", err)
	}
	if err := req.RewindStream(); err != nil {
		return middleware.BuildOutput{}, middleware.Metadata{}, fmt.Errorf("content MD5: %w", err)
	}
	req.Header.Set("Content-MD5", base64.StdEncoding.EncodeToString(h.Sum(nil)))
	return next.HandleBuild(ctx, in)
}

// addContentMD5 is an s3.Options.APIOptions entry.
func addContentMD5(stack *middleware.Stack) error {
	return stack.Build.Add(contentMD5{}, middleware.Before)
}
