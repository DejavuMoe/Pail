// Package cloud wraps the AWS-only services Pail manages beyond S3. It
// currently covers CloudFront distributions and invalidations.
//
// The few CloudFront operations Pail uses are spoken directly (REST and XML,
// signed with the SDK's SigV4 signer) instead of through the SDK's CloudFront
// client, whose model of every distribution setting costs more than a
// megabyte of the binary. A distribution's configuration is never modelled:
// it is written back as CloudFront sent it, with only Enabled changed.
package cloud

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	stdxml "encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsxml "github.com/aws/aws-sdk-go-v2/aws/protocol/xml"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/smithy-go"
	smithytime "github.com/aws/smithy-go/time"
	smithyhttp "github.com/aws/smithy-go/transport/http"

	"github.com/DejavuMoe/Pail/internal/storage"
)

const (
	// apiVersion is the CloudFront API version of the paths and the XML
	// namespace.
	apiVersion = "2020-05-31"
	xmlns      = "http://cloudfront.amazonaws.com/doc/" + apiVersion + "/"
	// maxResponse bounds a response body. The largest answer, a page of 100
	// distribution summaries, is well under a megabyte.
	maxResponse = 32 << 20
)

// Client talks to CloudFront with the same credential options as storage.
type Client struct {
	creds   aws.CredentialsProvider
	http    aws.HTTPClient
	retryer aws.Retryer
	signer  *v4.Signer
	// base is the endpoint without a trailing slash; region is the one
	// requests are signed for.
	base, region string
	userAgent    string
	// endpointErr is reported by every call when the configuration names an
	// endpoint that cannot be used.
	endpointErr error
}

type options struct{ baseEndpoint string }

// Option customises New.
type Option func(*options)

// WithBaseEndpoint redirects CloudFront calls to a mock server (tests). The
// storage.Config.Endpoint is deliberately ignored: it points at an S3-compatible
// service, never at CloudFront.
func WithBaseEndpoint(url string) Option {
	return func(o *options) { o.baseEndpoint = url }
}

// New builds a client from an account's storage.Config (static keys, profile or
// default chain, AssumeRole). It performs no network I/O.
func New(ctx context.Context, cfg storage.Config, opts ...Option) (*Client, error) {
	ac, err := cfg.AWSConfig(ctx)
	if err != nil {
		return nil, err
	}
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	c := &Client{creds: ac.Credentials, http: ac.HTTPClient, signer: v4.NewSigner(), userAgent: "Pail"}
	if c.http == nil {
		c.http = http.DefaultClient
	}
	if ac.Retryer != nil {
		c.retryer = ac.Retryer()
	} else {
		c.retryer = retry.NewStandard(func(so *retry.StandardOptions) {
			if ac.RetryMaxAttempts > 0 {
				so.MaxAttempts = ac.RetryMaxAttempts
			}
		})
	}
	c.base, c.region, c.endpointErr = resolveEndpoint(ctx, ac, o.baseEndpoint)
	return c, nil
}

// resolveEndpoint picks the endpoint and the signing region as the SDK's
// CloudFront endpoint rules do: CloudFront is one global service per AWS
// partition.
func resolveEndpoint(ctx context.Context, ac aws.Config, override string) (base, region string, err error) {
	fips := false
	for _, src := range ac.ConfigSources {
		if s, ok := src.(interface {
			GetUseFIPSEndpoint(context.Context) (aws.FIPSEndpointState, bool, error)
		}); ok {
			if v, found, e := s.GetUseFIPSEndpoint(ctx); e == nil && found {
				fips = v == aws.FIPSEndpointStateEnabled
				break
			}
		}
	}
	custom := override
	if custom == "" && ac.BaseEndpoint != nil {
		custom = *ac.BaseEndpoint
	}
	if override == "" {
		// AWS_ENDPOINT_URL_CLOUDFRONT and the profile's services section.
		for _, src := range ac.ConfigSources {
			if s, ok := src.(interface {
				GetServiceBaseEndpoint(context.Context, string) (string, bool, error)
			}); ok {
				if v, found, e := s.GetServiceBaseEndpoint(ctx, "CloudFront"); e == nil && found {
					custom = v
					break
				}
			}
		}
	}
	signing, host := "us-east-1", "cloudfront.global.api.aws"
	switch {
	case strings.HasPrefix(ac.Region, "cn-"):
		signing, host = "cn-northwest-1", "cloudfront.cn-northwest-1.amazonaws.com.cn"
	case strings.HasPrefix(ac.Region, "us-gov-"):
		signing, host = "us-gov-west-1", "cloudfront.amazonaws.com"
	}
	if custom != "" {
		if fips {
			return "", "", errors.New("invalid configuration: FIPS and a custom CloudFront endpoint are not supported together")
		}
		u, perr := url.Parse(custom)
		if perr != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return "", "", fmt.Errorf("invalid CloudFront endpoint %q", custom)
		}
		return strings.TrimRight(custom, "/"), signing, nil
	}
	if fips {
		host = strings.Replace(host, "cloudfront.", "cloudfront-fips.", 1)
	}
	return "https://" + host, signing, nil
}

// Origin is one distribution origin.
type Origin struct{ ID, DomainName, Path string }

// Distribution is the subset of a CloudFront distribution the UI needs.
type Distribution struct {
	ID, DomainName, Status, Comment string
	Aliases                         []string
	Enabled                         bool
	Origins                         []Origin
}

// Invalidation is a submitted invalidation. Paths is empty for list entries.
type Invalidation struct {
	ID, DistributionID, Status, CallerReference string
	CreateTime                                  time.Time
	Paths                                       []string
}

const maxListed = 1000

// The XML shapes of the answers, limited to what Pail reads.
type (
	xmlAliases struct {
		Items []string `xml:"Items>CNAME"`
	}
	xmlOrigin struct {
		ID         string `xml:"Id"`
		DomainName string `xml:"DomainName"`
		OriginPath string `xml:"OriginPath"`
	}
	xmlOrigins struct {
		Items []xmlOrigin `xml:"Items>Origin"`
	}
	// xmlDistSummary is a DistributionSummary, and also the fields a
	// DistributionConfig shares with it.
	xmlDistSummary struct {
		ID         string     `xml:"Id"`
		Status     string     `xml:"Status"`
		DomainName string     `xml:"DomainName"`
		Comment    string     `xml:"Comment"`
		Enabled    bool       `xml:"Enabled"`
		Aliases    xmlAliases `xml:"Aliases"`
		Origins    xmlOrigins `xml:"Origins"`
	}
	xmlDistList struct {
		NextMarker  string           `xml:"NextMarker"`
		IsTruncated bool             `xml:"IsTruncated"`
		Items       []xmlDistSummary `xml:"Items>DistributionSummary"`
	}
	xmlDistribution struct {
		DomainName string          `xml:"DomainName"`
		Status     string          `xml:"Status"`
		Config     *xmlDistSummary `xml:"DistributionConfig"`
	}
	xmlPaths struct {
		Quantity int      `xml:"Quantity"`
		Items    []string `xml:"Items>Path"`
	}
	xmlBatch struct {
		XMLName         stdxml.Name `xml:"InvalidationBatch"`
		Xmlns           string      `xml:"xmlns,attr,omitempty"`
		Paths           *xmlPaths   `xml:"Paths"`
		CallerReference string      `xml:"CallerReference"`
	}
	xmlInvalidation struct {
		ID         string    `xml:"Id"`
		Status     string    `xml:"Status"`
		CreateTime string    `xml:"CreateTime"`
		Batch      *xmlBatch `xml:"InvalidationBatch"`
	}
	xmlInvalidationList struct {
		NextMarker  string            `xml:"NextMarker"`
		IsTruncated bool              `xml:"IsTruncated"`
		Items       []xmlInvalidation `xml:"Items>InvalidationSummary"`
	}
)

func (s *xmlDistSummary) distribution() Distribution {
	d := Distribution{ID: s.ID, DomainName: s.DomainName, Status: s.Status, Comment: s.Comment, Enabled: s.Enabled}
	d.Aliases = append(d.Aliases, s.Aliases.Items...)
	for _, o := range s.Origins.Items {
		d.Origins = append(d.Origins, Origin{ID: o.ID, DomainName: o.DomainName, Path: o.OriginPath})
	}
	return d
}

// ListDistributions returns every distribution, following pagination.
func (c *Client) ListDistributions(ctx context.Context) ([]Distribution, error) {
	var out []Distribution
	marker := ""
	for {
		var page xmlDistList
		if _, err := c.do(ctx, "ListDistributions", http.MethodGet, "/distribution", markerQuery(marker), nil, nil, &page); err != nil {
			return nil, err
		}
		for i := range page.Items {
			out = append(out, page.Items[i].distribution())
		}
		if !page.IsTruncated || page.NextMarker == "" {
			return out, nil
		}
		marker = page.NextMarker
	}
}

func markerQuery(marker string) url.Values {
	if marker == "" {
		return nil
	}
	return url.Values{"Marker": {marker}}
}

// SetDistributionEnabled turns a distribution on or off: it reads the
// current configuration and writes it back with Enabled changed, guarded by
// the configuration's ETag so that a concurrent edit fails instead of being
// overwritten. The change takes CloudFront several minutes to deploy; the
// returned distribution reports Status "InProgress" until then.
func (c *Client) SetDistributionEnabled(ctx context.Context, distID string, enabled bool) (Distribution, error) {
	if err := validID("distribution", distID); err != nil {
		return Distribution{}, err
	}
	path := "/distribution/" + distID + "/config"
	var current rawBody
	h, err := c.do(ctx, "GetDistributionConfig", http.MethodGet, path, nil, nil, nil, &current)
	if err != nil {
		return Distribution{}, err
	}
	etag := h.Get("ETag")
	if len(current) == 0 || etag == "" {
		return Distribution{}, errors.New("CloudFront returned no distribution configuration")
	}
	body, err := setEnabled(current, enabled)
	if err != nil {
		return Distribution{}, err
	}
	var out xmlDistribution
	if _, err := c.do(ctx, "UpdateDistribution", http.MethodPut, path, nil, http.Header{"If-Match": {etag}}, body, &out); err != nil {
		return Distribution{}, err
	}
	d := Distribution{ID: distID, Enabled: enabled, DomainName: out.DomainName, Status: out.Status}
	if dc := out.Config; dc != nil {
		cfg := dc.distribution()
		d.Comment, d.Enabled, d.Aliases, d.Origins = cfg.Comment, cfg.Enabled, cfg.Aliases, cfg.Origins
	}
	return d, nil
}

// setEnabled returns the DistributionConfig document doc with the text of its
// own Enabled element (a child of the root; logging, trusted signers and
// others have an Enabled of their own, deeper) replaced. Everything else is
// kept byte for byte, so that settings this program knows nothing about go
// back as they came.
func setEnabled(doc []byte, enabled bool) ([]byte, error) {
	dec := stdxml.NewDecoder(bytes.NewReader(doc))
	depth, start := 0, int64(-1)
	for {
		before := dec.InputOffset()
		tok, err := dec.RawToken()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("CloudFront returned a distribution configuration that is not XML: %w", err)
		}
		switch t := tok.(type) {
		case stdxml.StartElement:
			depth++
			if depth == 1 && t.Name.Local != "DistributionConfig" {
				return nil, fmt.Errorf("CloudFront returned %q instead of a distribution configuration", t.Name.Local)
			}
			if depth == 2 && t.Name.Local == "Enabled" && start < 0 {
				start = dec.InputOffset()
				if bytes.HasSuffix(doc[:start], []byte("/>")) {
					return nil, errors.New("CloudFront returned a distribution configuration with an empty Enabled")
				}
			}
		case stdxml.EndElement:
			if depth == 2 && t.Name.Local == "Enabled" && start >= 0 {
				out := make([]byte, 0, len(doc)+1)
				out = append(out, doc[:start]...)
				out = strconv.AppendBool(out, enabled)
				return append(out, doc[before:]...), nil
			}
			depth--
		}
	}
	return nil, errors.New("CloudFront returned a distribution configuration without Enabled")
}

func validID(kind, v string) error {
	if v == "" {
		return fmt.Errorf("%s ID is required", kind)
	}
	for _, c := range v {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return fmt.Errorf("%s ID %q must be alphanumeric", kind, v)
		}
	}
	return nil
}

// NewCallerReference returns a unique reference for CreateInvalidation. Reuse
// the same value when retrying an ambiguous submission: CloudFront then returns
// the original invalidation instead of creating a second one.
func NewCallerReference() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("pail-%d-%s", time.Now().UnixNano(), hex.EncodeToString(b[:]))
}

// CreateInvalidation normalizes paths and submits them. An empty callerReference
// is replaced by a fresh NewCallerReference.
func (c *Client) CreateInvalidation(ctx context.Context, distID string, paths []string, callerReference string) (*Invalidation, error) {
	if err := validID("distribution", distID); err != nil {
		return nil, err
	}
	norm, err := NormalizeInvalidationPaths(paths)
	if err != nil {
		return nil, err
	}
	if callerReference == "" {
		callerReference = NewCallerReference()
	}
	body, err := stdxml.Marshal(xmlBatch{Xmlns: xmlns, Paths: &xmlPaths{Quantity: len(norm), Items: norm}, CallerReference: callerReference})
	if err != nil {
		return nil, err
	}
	var out xmlInvalidation
	if _, err := c.do(ctx, "CreateInvalidation", http.MethodPost, "/distribution/"+distID+"/invalidation", nil, nil, body, &out); err != nil {
		return nil, err
	}
	inv, err := mapInvalidation(distID, &out)
	if err != nil {
		return nil, err
	}
	if inv.CallerReference != callerReference {
		return nil, errors.New("invalidation response does not match the submitted request")
	}
	return inv, nil
}

// GetInvalidation fetches one invalidation, including its paths.
func (c *Client) GetInvalidation(ctx context.Context, distID, id string) (*Invalidation, error) {
	if err := validID("distribution", distID); err != nil {
		return nil, err
	}
	if err := validID("invalidation", id); err != nil {
		return nil, err
	}
	var out xmlInvalidation
	if _, err := c.do(ctx, "GetInvalidation", http.MethodGet, "/distribution/"+distID+"/invalidation/"+id, nil, nil, nil, &out); err != nil {
		return nil, err
	}
	inv, err := mapInvalidation(distID, &out)
	if err != nil {
		return nil, err
	}
	if inv.ID != id {
		return nil, errors.New("invalidation response ID mismatch")
	}
	return inv, nil
}

func mapInvalidation(distID string, v *xmlInvalidation) (*Invalidation, error) {
	if v.ID == "" || v.Batch == nil || v.Batch.Paths == nil {
		return nil, errors.New("incomplete invalidation response")
	}
	if v.Status != "InProgress" && v.Status != "Completed" {
		return nil, fmt.Errorf("unexpected invalidation status %q", v.Status)
	}
	created, err := parseTime(v.CreateTime)
	if err != nil {
		return nil, err
	}
	return &Invalidation{ID: v.ID, DistributionID: distID, Status: v.Status, CallerReference: v.Batch.CallerReference,
		CreateTime: created, Paths: append([]string(nil), v.Batch.Paths.Items...)}, nil
}

// parseTime reads a timestamp of an answer; an absent one is the zero time.
func parseTime(s string) (time.Time, error) {
	if s = strings.TrimSpace(s); s == "" {
		return time.Time{}, nil
	}
	t, err := smithytime.ParseDateTime(s)
	if err != nil {
		return time.Time{}, fmt.Errorf("CloudFront returned the time %q: %w", s, err)
	}
	return t, nil
}

// ListInvalidations returns the most recent invalidations (at most 1000), newest
// first as CloudFront reports them. Entries carry no paths; use GetInvalidation.
func (c *Client) ListInvalidations(ctx context.Context, distID string) ([]Invalidation, error) {
	if err := validID("distribution", distID); err != nil {
		return nil, err
	}
	var out []Invalidation
	marker := ""
	for len(out) < maxListed {
		var page xmlInvalidationList
		if _, err := c.do(ctx, "ListInvalidations", http.MethodGet, "/distribution/"+distID+"/invalidation", markerQuery(marker), nil, nil, &page); err != nil {
			return nil, err
		}
		for _, s := range page.Items {
			created, err := parseTime(s.CreateTime)
			if err != nil {
				return nil, err
			}
			out = append(out, Invalidation{ID: s.ID, DistributionID: distID, Status: s.Status, CreateTime: created})
		}
		if !page.IsTruncated || page.NextMarker == "" {
			break
		}
		marker = page.NextMarker
	}
	if len(out) > maxListed {
		out = out[:maxListed]
	}
	return out, nil
}

// rawBody as the result of do receives the response body as it is.
type rawBody []byte

// do sends one CloudFront request, retrying as the SDK's standard retryer
// says, and decodes the answer into result (a *rawBody or a pointer to an XML
// shape). Errors have the types the SDK's clients return: an API error with
// its code, HTTP status and request ID.
func (c *Client) do(ctx context.Context, op, method, path string, query url.Values, header http.Header, body []byte, result any) (http.Header, error) {
	fail := func(err error) (http.Header, error) {
		return nil, &smithy.OperationError{ServiceID: "CloudFront", OperationName: op, Err: err}
	}
	if c.endpointErr != nil {
		return fail(c.endpointErr)
	}
	if c.creds == nil {
		return fail(errors.New("no credentials"))
	}
	target := c.base + "/" + apiVersion + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	sum := sha256.Sum256(body)
	payloadHash := hex.EncodeToString(sum[:])
	for attempt := 1; ; attempt++ {
		h, err := c.attempt(ctx, method, target, header, body, payloadHash, result)
		if err == nil {
			return h, nil
		}
		if ctx.Err() != nil {
			return fail(context.Cause(ctx))
		}
		if !c.retryer.IsErrorRetryable(err) {
			return fail(err)
		}
		if max := c.retryer.MaxAttempts(); max > 0 && attempt >= max {
			return fail(&retry.MaxAttemptsError{Attempt: attempt, Err: err})
		}
		delay, derr := c.retryer.RetryDelay(attempt, err)
		if derr != nil {
			return fail(err)
		}
		t := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			t.Stop()
			return fail(context.Cause(ctx))
		case <-t.C:
		}
	}
}

func (c *Client) attempt(ctx context.Context, method, target string, header http.Header, body []byte, payloadHash string, result any) (http.Header, error) {
	creds, err := c.creds.Retrieve(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to retrieve credentials: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("User-Agent", c.userAgent)
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/xml")
	}
	if err := c.signer.SignHTTP(ctx, creds, req, payloadHash, "cloudfront", c.region, time.Now()); err != nil {
		return nil, fmt.Errorf("failed to sign request: %w", err)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, &smithyhttp.RequestSendError{Err: err}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return nil, &smithyhttp.ResponseError{Response: &smithyhttp.Response{Response: resp}, Err: fmt.Errorf("failed to read response body: %w", err)}
	}
	if len(data) > maxResponse {
		return nil, errors.New("CloudFront response is too large")
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, responseError(resp, data)
	}
	switch r := result.(type) {
	case nil:
	case *rawBody:
		*r = data
	default:
		if err := stdxml.Unmarshal(data, r); err != nil && !(err == io.EOF && len(bytes.TrimSpace(data)) == 0) {
			return nil, &smithy.DeserializationError{Err: fmt.Errorf("failed to decode response body: %w", err)}
		}
	}
	return resp.Header, nil
}

// responseError turns an error answer into the SDK's error types, so that
// callers and the retryer read its code, HTTP status and request ID as they
// do for S3.
func responseError(resp *http.Response, body []byte) error {
	code, message := "UnknownError", ""
	rid := resp.Header.Get("X-Amzn-Requestid")
	if parts, err := awsxml.GetErrorResponseComponents(bytes.NewReader(body), false); err == nil {
		if parts.Code != "" {
			code = parts.Code
		}
		message = parts.Message
		if parts.RequestID != "" {
			rid = parts.RequestID
		}
	}
	fault := smithy.FaultClient
	if resp.StatusCode >= 500 {
		fault = smithy.FaultServer
	}
	return &awshttp.ResponseError{
		ResponseError: &smithyhttp.ResponseError{
			Response: &smithyhttp.Response{Response: resp},
			Err:      &smithy.GenericAPIError{Code: code, Message: message, Fault: fault},
		},
		RequestID: rid,
	}
}

func bucketOriginRE(bucket string) *regexp.Regexp {
	return regexp.MustCompile(`^` + regexp.QuoteMeta(strings.ToLower(bucket)) + `\.s3(?:-website)?(?:[.-](?:dualstack\.)?[a-z0-9-]+)?\.amazonaws\.com(?:\.cn)?$`)
}

func normalizeDomain(d string) string { return strings.TrimSuffix(strings.ToLower(d), ".") }

// DistributionsForBucket returns the distributions with at least one origin that
// is an S3 endpoint of bucket, in input order.
func DistributionsForBucket(bucket string, ds []Distribution) []Distribution {
	if bucket == "" {
		return nil
	}
	re := bucketOriginRE(bucket)
	var out []Distribution
	for _, d := range ds {
		for _, o := range d.Origins {
			if re.MatchString(normalizeDomain(o.DomainName)) {
				out = append(out, d)
				break
			}
		}
	}
	return out
}
