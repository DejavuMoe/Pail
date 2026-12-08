// Package storage is the S3 protocol layer built on the official AWS SDK v2.
// Simple calls go through Client.S3(); this package adds only the logic the SDK
// does not provide: safe transfers, large copies, per-item batch deletes,
// presigning and capability probes.
package storage

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/http/httpproxy"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

// Checksum modes for Config.ChecksumMode.
const (
	ChecksumAuto          = "auto"           // custom endpoint: when_required; AWS: SDK default
	ChecksumWhenRequired  = "when_required"  // only checksums the API mandates
	ChecksumWhenSupported = "when_supported" // SDK default behaviour
)

// Config describes one account. Secrets are plain strings here; keeping them
// out of files is the caller's job.
type Config struct {
	Endpoint              string
	Region                string
	AccessKeyID           string
	SecretAccessKey       string
	SessionToken          string
	Profile               string
	UseDefaultCredentials bool
	// Anonymous sends unsigned requests (public buckets). Mutually exclusive
	// with explicit credentials, the default chain and RoleARN.
	Anonymous          bool
	UsePathStyle       bool
	RoleARN            string
	ExternalID         string
	RoleSessionName    string
	InsecureSkipVerify bool
	ChecksumMode       string
	// ProxyURL sends every request of the account through this proxy (see
	// NormalizeProxy for the accepted forms); local addresses and the hosts in
	// NO_PROXY still connect directly. Empty follows HTTP_PROXY, HTTPS_PROXY
	// and NO_PROXY from the environment.
	ProxyURL string
	// RequesterPays sends x-amz-request-payer: requester with every S3
	// request, for buckets whose owner bills the requester.
	RequesterPays bool
	// HTTP1Only keeps every request on HTTP/1.1, for endpoints or proxies whose
	// HTTP/2 misbehaves. The zero value negotiates HTTP/2 where it is offered.
	HTTP1Only bool
	// HTTPClient overrides the transport (tests). When nil newHTTPClient is used.
	HTTPClient aws.HTTPClient
	// S3Retryer overrides the SDK retryer, for example to skip backoff in tests.
	S3Retryer aws.Retryer
}

// NormalizeProxy checks a proxy address, scheme://[user[:password]@]host[:port],
// and returns it in the form the transport uses. The schemes are http, https,
// socks5 and socks5h. "" stays empty (follow the environment). The caller
// builds the address from its own fields and keeps the password out of files.
func NormalizeProxy(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" {
		return "", errors.New("proxy must look like socks5://127.0.0.1:7890 or http://user:password@127.0.0.1:8080")
	}
	switch scheme := strings.ToLower(u.Scheme); scheme {
	case "http", "https", "socks5", "socks5h":
		u.Scheme = scheme
	default:
		return "", fmt.Errorf("proxy scheme %q is not supported; use http, https or socks5", u.Scheme)
	}
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("proxy must be a scheme, a host and an optional port")
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
			return "", errors.New("proxy port must be between 1 and 65535")
		}
	}
	return (&url.URL{Scheme: u.Scheme, User: u.User, Host: u.Host}).String(), nil
}

// DirectConnection as Config.ProxyURL connects without any proxy, ignoring
// HTTP_PROXY, HTTPS_PROXY and NO_PROXY too.
const DirectConnection = "direct"

// proxyFunc is the transport's proxy selector. An address that does not pass
// NormalizeProxy fails every request instead of silently connecting directly.
func proxyFunc(proxyURL string) func(*http.Request) (*url.URL, error) {
	if proxyURL == DirectConnection {
		return nil
	}
	if strings.TrimSpace(proxyURL) == "" {
		return http.ProxyFromEnvironment
	}
	norm, err := NormalizeProxy(proxyURL)
	if err != nil {
		return func(*http.Request) (*url.URL, error) { return nil, err }
	}
	cfg := httpproxy.FromEnvironment()
	cfg.HTTPProxy, cfg.HTTPSProxy = norm, norm
	pick := cfg.ProxyFunc()
	return func(req *http.Request) (*url.URL, error) { return pick(req.URL) }
}

// newHTTPClient returns a client with connection-level timeouts but no overall
// request timeout, so multi-gigabyte transfers are never cut off. proxyURL is
// Config.ProxyURL. Object transfers (TransferContext) follow the limits of
// SetBandwidth and fail an attempt whose body stops moving for a minute.
// Requests negotiate HTTP/2 where the endpoint offers it, except the object
// bodies of uploads, which then use HTTP/1.1 connections (see uploadRoute).
// With http1Only no request negotiates HTTP/2.
func newHTTPClient(insecureSkipVerify bool, proxyURL string, http1Only bool) *http.Client {
	transport := func(http2 bool) *http.Transport {
		t := &http.Transport{
			Proxy:                 proxyFunc(proxyURL),
			DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 60 * time.Second,
			ExpectContinueTimeout: time.Second,
			IdleConnTimeout:       90 * time.Second,
			MaxIdleConns:          100,
			MaxIdleConnsPerHost:   32,
			ForceAttemptHTTP2:     http2,
			TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: insecureSkipVerify},
		}
		if !http2 {
			t.Protocols = new(http.Protocols)
			t.Protocols.SetHTTP1(true)
			t.TLSClientConfig.NextProtos = []string{"http/1.1"}
		}
		return t
	}
	if http1Only {
		return &http.Client{Transport: throttledTransport{base: transport(false)}, CheckRedirect: checkRedirect}
	}
	return &http.Client{Transport: throttledTransport{base: transport(true), uploads: &uploadRoute{h1: transport(false)}}, CheckRedirect: checkRedirect}
}

// checkRedirect is the client's redirect policy: the default one (ten hops),
// except that a redirect to another origin is not followed when the request
// carries a session token or a customer-provided encryption key. The Go client
// drops Authorization there but copies every other header, and these two are
// credentials just the same. The redirect response is returned instead, which
// the SDK reads as an error and, for a regional redirect, retries with its own
// fresh signature.
func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if !sameOrigin(via[len(via)-1].URL, req.URL) && carriesSecret(req.Header) {
		return http.ErrUseLastResponse
	}
	return nil
}

// sameOrigin reports whether a and b have the same scheme, host and port.
func sameOrigin(a, b *url.URL) bool {
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Hostname(), b.Hostname()) && originPort(a) == originPort(b)
}

func originPort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	if strings.EqualFold(u.Scheme, "https") {
		return "443"
	}
	return "80"
}

// carriesSecret reports whether h holds a session token or a customer-provided
// key (of the object, or of the source of a copy).
func carriesSecret(h http.Header) bool {
	for k := range h {
		k = strings.ToLower(k)
		if k == "x-amz-security-token" || strings.HasPrefix(k, "x-amz-server-side-encryption-customer-key") || strings.HasPrefix(k, "x-amz-copy-source-server-side-encryption-customer-key") {
			return true
		}
	}
	return false
}

func (cfg Config) validate() error {
	if cfg.Endpoint != "" {
		u, err := url.Parse(cfg.Endpoint)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return errors.New("endpoint must be an HTTP(S) URL without credentials, query or fragment")
		}
	}
	if (cfg.AccessKeyID == "") != (cfg.SecretAccessKey == "") {
		return errors.New("access key ID and secret access key must both be supplied")
	}
	if cfg.Anonymous && (cfg.AccessKeyID != "" || cfg.UseDefaultCredentials || cfg.RoleARN != "") {
		return errors.New("anonymous access cannot be combined with credentials or a role")
	}
	switch cfg.ChecksumMode {
	case "", ChecksumAuto, ChecksumWhenRequired, ChecksumWhenSupported:
	default:
		return fmt.Errorf("unknown checksum mode %q", cfg.ChecksumMode)
	}
	if _, err := NormalizeProxy(cfg.ProxyURL); err != nil && cfg.ProxyURL != DirectConnection {
		return err
	}
	return nil
}

// AWSConfig builds the SDK configuration shared by S3 and other AWS services:
// base credentials (static or default chain), then AssumeRole when RoleARN is set.
func (cfg Config) AWSConfig(ctx context.Context) (aws.Config, error) {
	if err := cfg.validate(); err != nil {
		return aws.Config{}, err
	}
	region := cfg.Region
	if region == "" {
		region = "us-east-1"
	}
	var hc aws.HTTPClient = cfg.HTTPClient
	if hc == nil {
		hc = newHTTPClient(cfg.InsecureSkipVerify, cfg.ProxyURL, cfg.HTTP1Only)
	}
	var ac aws.Config
	switch {
	case cfg.Anonymous:
		ac = aws.Config{Region: region, HTTPClient: hc, Credentials: aws.AnonymousCredentials{}}
	case cfg.AccessKeyID != "":
		ac = aws.Config{Region: region, HTTPClient: hc,
			Credentials: aws.NewCredentialsCache(credentials.NewStaticCredentialsProvider(cfg.AccessKeyID, cfg.SecretAccessKey, cfg.SessionToken))}
	case cfg.UseDefaultCredentials:
		opts := []func(*awsconfig.LoadOptions) error{awsconfig.WithHTTPClient(hc)}
		if cfg.Region != "" {
			opts = append(opts, awsconfig.WithRegion(cfg.Region))
		} else {
			// Let the selected profile or AWS_REGION supply the region; fall
			// back to us-east-1 only when neither sets one.
			opts = append(opts, awsconfig.WithDefaultRegion("us-east-1"))
		}
		if cfg.Profile != "" {
			opts = append(opts, awsconfig.WithSharedConfigProfile(cfg.Profile))
		}
		var err error
		if ac, err = awsconfig.LoadDefaultConfig(ctx, opts...); err != nil {
			return aws.Config{}, fmt.Errorf("load AWS configuration: %w", err)
		}
	default:
		return aws.Config{}, errors.New("explicit credentials are required; enable UseDefaultCredentials to opt into the AWS credential chain")
	}
	if cfg.RoleARN != "" {
		// A custom endpoint (MinIO, Ceph) usually serves STS itself.
		stsClient := sts.NewFromConfig(ac, func(o *sts.Options) {
			if cfg.Endpoint != "" {
				o.BaseEndpoint = aws.String(strings.TrimRight(cfg.Endpoint, "/"))
			}
		})
		ac.Credentials = aws.NewCredentialsCache(stscreds.NewAssumeRoleProvider(stsClient, cfg.RoleARN, func(o *stscreds.AssumeRoleOptions) {
			if cfg.RoleSessionName != "" {
				o.RoleSessionName = cfg.RoleSessionName
			}
			if cfg.ExternalID != "" {
				o.ExternalID = aws.String(cfg.ExternalID)
			}
		}))
	}
	ac.AppID = appID // part of the User-Agent of every S3 and STS request
	return ac, nil
}

// appID identifies this application in the SDK User-Agent.
const appID = "Pail"

// Client wraps one configured S3 client.
type Client struct {
	sdk *s3.Client
	// reqChecksum mirrors the SDK client setting for the multipart uploader,
	// which otherwise defaults to adding CRC32 on its own.
	reqChecksum aws.RequestChecksumCalculation
	region      string
}

// New builds a client. No network traffic happens until the first call.
func New(ctx context.Context, cfg Config) (*Client, error) {
	ac, err := cfg.AWSConfig(ctx)
	if err != nil {
		return nil, err
	}
	whenRequired := cfg.ChecksumMode == ChecksumWhenRequired || (cfg.ChecksumMode == "" || cfg.ChecksumMode == ChecksumAuto) && cfg.Endpoint != ""
	c := &Client{reqChecksum: aws.RequestChecksumCalculationWhenSupported, region: ac.Region}
	if whenRequired || cfg.ChecksumMode != ChecksumWhenSupported && ac.RequestChecksumCalculation == aws.RequestChecksumCalculationWhenRequired {
		c.reqChecksum = aws.RequestChecksumCalculationWhenRequired
	}
	c.sdk = s3.NewFromConfig(ac, func(o *s3.Options) {
		o.UsePathStyle = cfg.UsePathStyle
		if cfg.S3Retryer != nil {
			o.Retryer = cfg.S3Retryer
		}
		if cfg.Endpoint != "" {
			o.BaseEndpoint = aws.String(strings.TrimRight(cfg.Endpoint, "/"))
		}
		o.APIOptions = append(o.APIOptions, leaveAcceptEncodingUnsigned, addTransferMark, addContentMD5, addListDecoder)
		if cfg.RequesterPays {
			o.APIOptions = append(o.APIOptions, smithyhttp.AddHeaderValue("x-amz-request-payer", "requester"))
		}
		switch {
		case whenRequired:
			o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
			o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
		case cfg.ChecksumMode == ChecksumWhenSupported:
			o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenSupported
			o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenSupported
		}
	})
	return c, nil
}

// Region is the region the client signs requests for: Config.Region, else
// (profile and default-chain credentials) the one the AWS profile or
// environment sets, else us-east-1.
func (c *Client) Region() string { return c.region }

// S3 returns the underlying SDK client for simple calls (Head, List, Put, Tagging, ...).
// It uses the standard SDK retryer (3 attempts) unless overridden in Config.
func (c *Client) S3() *s3.Client { return c.sdk }

// ErrorCode returns the S3/smithy error code, or "" when err carries none.
func ErrorCode(err error) string {
	var api smithy.APIError
	if errors.As(err, &api) {
		return api.ErrorCode()
	}
	return ""
}

// Bucket is one ListBuckets entry. Region is empty when the service does not
// report it; use BucketRegion to look it up lazily.
type Bucket struct {
	Name         string
	CreationDate time.Time
	Region       string
}

// ListBuckets returns every bucket, following continuation tokens.
func (c *Client) ListBuckets(ctx context.Context) ([]Bucket, error) {
	var out []Bucket
	in := &s3.ListBucketsInput{}
	for {
		page, err := c.sdk.ListBuckets(ctx, in)
		if err != nil {
			return nil, err
		}
		for _, b := range page.Buckets {
			out = append(out, Bucket{Name: aws.ToString(b.Name), CreationDate: aws.ToTime(b.CreationDate), Region: aws.ToString(b.BucketRegion)})
		}
		if aws.ToString(page.ContinuationToken) == "" {
			return out, nil
		}
		in.ContinuationToken = page.ContinuationToken
	}
}

// BucketRegion resolves a bucket's region with GetBucketLocation.
func (c *Client) BucketRegion(ctx context.Context, bucket string) (string, error) {
	out, err := c.sdk.GetBucketLocation(ctx, &s3.GetBucketLocationInput{Bucket: aws.String(bucket)})
	if err != nil {
		return "", err
	}
	switch r := string(out.LocationConstraint); r {
	case "":
		return "us-east-1", nil
	case "EU":
		return "eu-west-1", nil
	default:
		return r, nil
	}
}

// CopySource builds an x-amz-copy-source value with correct escaping.
func CopySource(bucket, key, versionID string) string {
	source := EscapePath(bucket) + "/" + EscapePath(key)
	if versionID != "" {
		source += "?versionId=" + url.QueryEscape(versionID)
	}
	return source
}

// EscapePath percent-encodes every byte except unreserved characters and "/".
// url.PathEscape keeps sub-delimiters such as "+", which AWS and VersityGW
// decode as a space in x-amz-copy-source.
func EscapePath(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || strings.IndexByte("-_.~/", c) >= 0 {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
	return b.String()
}

// PresignedRequest is a signed URL plus the headers that must accompany it.
type PresignedRequest struct {
	URL    string
	Method string
	Header http.Header
}

// Presign signs a GET, PUT or HEAD request for up to seven days.
func (c *Client) Presign(ctx context.Context, method, bucket, key, versionID string, expires time.Duration) (*PresignedRequest, error) {
	if expires <= 0 || expires > 7*24*time.Hour {
		return nil, errors.New("presign expiry must be between zero and seven days")
	}
	p := s3.NewPresignClient(c.sdk)
	opt := func(o *s3.PresignOptions) { o.Expires = expires }
	var version *string
	if versionID != "" {
		version = aws.String(versionID)
	}
	var out *v4.PresignedHTTPRequest
	var err error
	switch strings.ToUpper(method) {
	case http.MethodGet:
		out, err = p.PresignGetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key), VersionId: version}, opt)
	case http.MethodHead:
		out, err = p.PresignHeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String(key), VersionId: version}, opt)
	case http.MethodPut:
		if versionID != "" {
			return nil, errors.New("PUT presigning does not accept a version ID")
		}
		out, err = p.PresignPutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)}, opt)
	default:
		return nil, errors.New("supported presign methods are GET, PUT and HEAD")
	}
	if err != nil {
		return nil, err
	}
	return &PresignedRequest{URL: out.URL, Method: out.Method, Header: out.SignedHeader}, nil
}
