package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsmiddleware "github.com/aws/aws-sdk-go-v2/aws/middleware"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go/middleware"
	smithytime "github.com/aws/smithy-go/time"

	"github.com/DejavuMoe/Pail/internal/s3test"
)

// The tests of this file hold the list decoder against the SDK's: the same
// response goes through a call with sdkList and through one with FastList,
// and the two results (output, request ID, error text and error types) must
// be the same.

// sdkList is an option of a listing call that the SDK's deserializer decodes,
// also on a client that installs the list decoder for every call.
func sdkList(o *s3.Options) {
	o.APIOptions = append(o.APIOptions, func(stack *middleware.Stack) error {
		const id = "OperationDeserializer"
		if m, ok := stack.Deserialize.Get(id); ok {
			if ld, ok := m.(*listDeserializer); ok {
				_, err := stack.Deserialize.Swap(id, ld.sdk)
				return err
			}
		}
		return nil
	})
}

// listReply is the response of the next request of a listHarness.
type listReply struct {
	status int // 0 = 200
	header http.Header
	body   []byte
	// failAt, when positive, makes reading the body fail with errBodyCut
	// after that many bytes.
	failAt int
	// chunked answers without a Content-Length.
	chunked bool
	// doErr fails the request itself.
	doErr error
}

var errBodyCut = errors.New("connection reset by test")

// replyBody is a response body that records how it was used.
type replyBody struct {
	data   []byte
	failAt int
	off    int
	eof    bool
	closed int
}

func (b *replyBody) Read(p []byte) (int, error) {
	if b.closed > 0 {
		return 0, errors.New("read after close")
	}
	end := len(b.data)
	if b.failAt > 0 && b.failAt < end {
		end = b.failAt
	}
	if b.off >= end {
		if end < len(b.data) {
			return 0, errBodyCut
		}
		b.eof = true
		return 0, io.EOF
	}
	// Short reads, as a socket gives them.
	n := copy(p[:min(len(p), 1500)], b.data[b.off:end])
	b.off += n
	return n, nil
}

func (b *replyBody) Close() error {
	b.closed++
	return nil
}

// listHarness is a client whose transport answers every request with reply.
type listHarness struct {
	c     *Client
	reply listReply
	last  *replyBody
}

func (h *listHarness) Do(req *http.Request) (*http.Response, error) {
	r := h.reply
	if r.doErr != nil {
		return nil, r.doErr
	}
	status := r.status
	if status == 0 {
		status = 200
	}
	h.last = &replyBody{data: r.body, failAt: r.failAt}
	header := http.Header{"Content-Type": {"application/xml"}}
	for k, v := range r.header {
		header[k] = append([]string(nil), v...) // the SDK trims header values in place
	}
	size := int64(len(r.body))
	if r.chunked {
		size = -1
	}
	return &http.Response{
		Status: strconv.Itoa(status) + " " + http.StatusText(status), StatusCode: status,
		Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: header, Body: h.last, ContentLength: size, Request: req,
	}, nil
}

func newListHarness(tb testing.TB) *listHarness {
	h := &listHarness{}
	c, err := New(context.Background(), Config{
		Endpoint: "http://list.invalid", Region: "us-east-1", AccessKeyID: "ak", SecretAccessKey: "sk", UsePathStyle: true, HTTPClient: h,
	})
	if err != nil {
		tb.Fatal(err)
	}
	h.c = c
	return h
}

func noRetry(o *s3.Options) { o.Retryer = aws.NopRetryer{} }

// listResult is what one call gave, in a form two calls can be compared by.
type listResult struct {
	out       any // *s3.ListObjectsV2Output or *s3.ListObjectVersionsOutput, ResultMetadata cleared
	requestID string
	hostID    string
	err       string
	errTypes  string
	closed    int
	drained   bool
}

func (h *listHarness) call(versions, fast bool) listResult {
	opts := []func(*s3.Options){noRetry, sdkList}
	if fast {
		opts[1] = FastList
	}
	h.last = nil
	var res listResult
	var err error
	var md middleware.Metadata
	if versions {
		out, e := h.c.S3().ListObjectVersions(context.Background(), &s3.ListObjectVersionsInput{Bucket: aws.String("b")}, opts...)
		if err = e; out != nil {
			md, out.ResultMetadata = out.ResultMetadata, middleware.Metadata{}
			res.out = out
		}
	} else {
		out, e := h.c.S3().ListObjectsV2(context.Background(), &s3.ListObjectsV2Input{Bucket: aws.String("b")}, opts...)
		if err = e; out != nil {
			md, out.ResultMetadata = out.ResultMetadata, middleware.Metadata{}
			res.out = out
		}
	}
	res.requestID, _ = awsmiddleware.GetRequestIDMetadata(md)
	res.hostID, _ = s3.GetHostIDMetadata(md)
	if err != nil {
		res.err = err.Error()
		for e := err; e != nil; e = errors.Unwrap(e) {
			res.errTypes += fmt.Sprintf("%T;", e)
		}
	}
	if h.last != nil {
		res.closed, res.drained = h.last.closed, h.last.eof
	}
	return res
}

func dumpResult(r listResult) string {
	j, _ := json.Marshal(r.out)
	return fmt.Sprintf("out=%s requestID=%q hostID=%q err=%q types=%s closed=%d drained=%t", j, r.requestID, r.hostID, r.err, r.errTypes, r.closed, r.drained)
}

// same runs reply through both decoders and fails tb when their results
// differ. It returns the result and whether the fast decoder itself decoded
// the body (as opposed to handing it to the SDK).
func (h *listHarness) same(tb testing.TB, versions bool, reply listReply) (listResult, bool) {
	tb.Helper()
	h.reply = reply
	want := h.call(versions, false)
	got := h.call(versions, true)
	if !reflect.DeepEqual(want, got) {
		tb.Fatalf("decoders differ for %q\n sdk:  %s\n fast: %s", reply.body, dumpResult(want), dumpResult(got))
	}
	if reply.doErr == nil && got.closed != 1 {
		tb.Fatalf("response body closed %d times for %q", got.closed, reply.body)
	}
	var fast bool
	if versions {
		fast = decodeListObjectVersions(reply.body, &s3.ListObjectVersionsOutput{})
	} else {
		fast = decodeListObjectsV2(reply.body, &s3.ListObjectsV2Output{})
	}
	return got, fast
}

const (
	xmlDecl = `<?xml version="1.0" encoding="UTF-8"?>`
	nsAttr  = ` xmlns="http://s3.amazonaws.com/doc/2006-03-01/"`
)

func v2Doc(inner string) string {
	return xmlDecl + "\n<ListBucketResult" + nsAttr + ">" + inner + "</ListBucketResult>"
}

func versionsDoc(inner string) string {
	return xmlDecl + "\n<ListVersionsResult" + nsAttr + ">" + inner + "</ListVersionsResult>"
}

// listCases are responses with the features a listing can have, and whether
// the fast decoder is expected to decode them itself.
var listCases = []struct {
	name     string
	versions bool
	doc      string
	fast     bool
}{
	// Responses in the shape the services send them.
	{"aws", false, v2Doc(`<Name>bucket</Name><Prefix>photos/</Prefix><KeyCount>3</KeyCount><MaxKeys>1000</MaxKeys><Delimiter>/</Delimiter><EncodingType>url</EncodingType><IsTruncated>true</IsTruncated><NextContinuationToken>1ueGcxLPRx1Tr/XYExHnhbYLgveDs2J/wm36Hy4vbOwM=</NextContinuationToken>` +
		`<Contents><Key>photos/a+b%2Bc.jpg</Key><LastModified>2024-05-01T10:11:12.000Z</LastModified><ETag>&quot;d41d8cd98f00b204e9800998ecf8427e&quot;</ETag><ChecksumAlgorithm>CRC64NVME</ChecksumAlgorithm><ChecksumType>FULL_OBJECT</ChecksumType><Size>434234</Size><StorageClass>STANDARD</StorageClass></Contents>` +
		`<Contents><Key>photos/big.bin</Key><LastModified>2023-12-31T23:59:59.000Z</LastModified><ETag>&quot;0f343b0931126a20f133d67c2b018a3b-17&quot;</ETag><ChecksumAlgorithm>CRC32</ChecksumAlgorithm><ChecksumAlgorithm>SHA256</ChecksumAlgorithm><ChecksumType>COMPOSITE</ChecksumType><Size>5368709120</Size><Owner><ID>75aa57f09aa0c8caeab4f8c24e99d10f8e7faeebf76c078efc7c6caea54ba06a</ID><DisplayName>owner</DisplayName></Owner><StorageClass>GLACIER</StorageClass><RestoreStatus><IsRestoreInProgress>false</IsRestoreInProgress><RestoreExpiryDate>2024-06-01T00:00:00.000Z</RestoreExpiryDate></RestoreStatus></Contents>` +
		`<Contents><Key>photos/</Key><LastModified>2024-01-01T00:00:00.000Z</LastModified><ETag>&quot;d41d8cd98f00b204e9800998ecf8427e&quot;</ETag><Size>0</Size><StorageClass>INTELLIGENT_TIERING</StorageClass></Contents>` +
		`<CommonPrefixes><Prefix>photos/2023/</Prefix></CommonPrefixes><CommonPrefixes><Prefix>photos/2024/</Prefix></CommonPrefixes>`), true},
	{"minio", false, v2Doc(`<Name>b</Name><Prefix></Prefix><KeyCount>2</KeyCount><MaxKeys>1000</MaxKeys><Delimiter></Delimiter><IsTruncated>false</IsTruncated>` +
		`<Contents><Key>a%20b.txt</Key><LastModified>2024-05-01T10:11:12.345Z</LastModified><ETag>&#34;9bb58f26192e4ba00f01e2e7b136bbd8&#34;</ETag><Size>3</Size><Owner><ID>02d6176db174dc93cb1b899f7c6078f08654445fe8cf1b6ce98d8855f66bdbf4</ID><DisplayName>minio</DisplayName></Owner><StorageClass>STANDARD</StorageClass><UserMetadata><content-type>text/plain</content-type><X-Amz-Meta-A>b &amp; c</X-Amz-Meta-A></UserMetadata></Contents>` +
		`<Contents><Key>z</Key><LastModified>2024-05-01T10:11:12.345Z</LastModified><ETag>&#34;x&#34;</ETag><Size>0</Size><Owner><ID>02d6176db174dc93cb1b899f7c6078f08654445fe8cf1b6ce98d8855f66bdbf4</ID><DisplayName>minio</DisplayName></Owner><StorageClass>REDUCED_REDUNDANCY</StorageClass></Contents>` +
		`<EncodingType>url</EncodingType>`), true},
	{"ceph", false, `<?xml version="1.0" encoding="UTF-8"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>b</Name><Prefix></Prefix><MaxKeys>1000</MaxKeys><IsTruncated>false</IsTruncated><EncodingType>url</EncodingType><KeyCount>1</KeyCount>` +
		`<Contents><Key>k</Key><LastModified>2024-05-01T10:11:12.345Z</LastModified><ETag>&quot;abc&quot;</ETag><Size>3</Size><StorageClass>COLD-EC</StorageClass><Owner><ID>user</ID><DisplayName>User Name</DisplayName></Owner><RgwxTag>d5e7e3b2-7f8a-4f34.4179.1</RgwxTag><Type>Normal</Type></Contents><Marker></Marker></ListBucketResult>`, true},
	{"r2", false, `<?xml version="1.0" encoding="UTF-8"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>b</Name><Contents><Key>k</Key><Size>3</Size><LastModified>2024-05-01T10:11:12.345Z</LastModified><ETag>&quot;abc&quot;</ETag><StorageClass>STANDARD</StorageClass></Contents><IsTruncated>false</IsTruncated><MaxKeys>1000</MaxKeys><KeyCount>1</KeyCount></ListBucketResult>`, true},
	{"b2", false, `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n" + `<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">` + "\n  <Contents>\n    <ETag>&quot;abc&quot;</ETag>\n    <Key>k</Key>\n    <LastModified>2024-05-01T10:11:12.345Z</LastModified>\n    <Size>3</Size>\n    <StorageClass>STANDARD</StorageClass>\n  </Contents>\n  <IsTruncated>false</IsTruncated>\n  <KeyCount>1</KeyCount>\n  <MaxKeys>1000</MaxKeys>\n  <Name>b</Name>\n  <Prefix/>\n</ListBucketResult>\n", true},
	{"no declaration", false, `<ListBucketResult><Name>b</Name><Contents><Key>k</Key></Contents></ListBucketResult>`, true},
	{"versions", true, versionsDoc(`<Name>b</Name><Prefix></Prefix><KeyMarker></KeyMarker><VersionIdMarker></VersionIdMarker><NextKeyMarker>k%2F2</NextKeyMarker><NextVersionIdMarker>null</NextVersionIdMarker><MaxKeys>1000</MaxKeys><Delimiter>/</Delimiter><EncodingType>url</EncodingType><IsTruncated>true</IsTruncated>` +
		`<Version><Key>k</Key><VersionId>3HL4kqtJvjVBH40Nrjfkd</VersionId><IsLatest>true</IsLatest><LastModified>2024-05-01T10:11:12.000Z</LastModified><ETag>&quot;abc&quot;</ETag><ChecksumAlgorithm>CRC64NVME</ChecksumAlgorithm><ChecksumType>FULL_OBJECT</ChecksumType><Size>3</Size><Owner><ID>id</ID><DisplayName>name</DisplayName></Owner><StorageClass>STANDARD</StorageClass></Version>` +
		`<DeleteMarker><Key>gone</Key><VersionId>null</VersionId><IsLatest>true</IsLatest><LastModified>2024-05-02T10:11:12.000Z</LastModified><Owner><ID>id</ID><DisplayName>name</DisplayName></Owner></DeleteMarker>` +
		`<Version><Key>gone</Key><VersionId>1</VersionId><IsLatest>false</IsLatest><LastModified>2024-05-01T10:11:12Z</LastModified><ETag>&quot;abc&quot;</ETag><Size>3</Size><StorageClass>DEEP_ARCHIVE</StorageClass><RestoreStatus><IsRestoreInProgress>true</IsRestoreInProgress></RestoreStatus></Version>` +
		`<CommonPrefixes><Prefix>dir/</Prefix></CommonPrefixes>`), true},

	// Text.
	{"entities", false, v2Doc(`<Contents><Key>&amp;&lt;&gt;&quot;&apos;</Key><ETag>a&amp;b&amp;&amp;c</ETag></Contents>`), true},
	{"numeric references", false, v2Doc(`<Contents><Key>&#65;&#x42;&#x63;&#128512;&#x1F600;&#xA;&#9;&#xD;&#13;&#xFFFD;&#00000065;</Key></Contents>`), true},
	{"reference to a character XML forbids", false, v2Doc(`<Contents><Key>a&#0;b</Key></Contents>`), false},
	{"reference to a control character", false, v2Doc(`<Contents><Key>a&#x1F;b</Key></Contents>`), false},
	{"reference to a surrogate", false, v2Doc(`<Contents><Key>a&#xD800;b</Key></Contents>`), false},
	{"reference beyond Unicode", false, v2Doc(`<Contents><Key>a&#x110000;b</Key></Contents>`), false},
	{"reference to U+FFFE", false, v2Doc(`<Contents><Key>a&#xFFFE;b</Key></Contents>`), false},
	{"reference with many zeros", false, v2Doc(`<Contents><Key>&#x000000041;</Key></Contents>`), false},
	{"reference without digits", false, v2Doc(`<Contents><Key>&#;</Key></Contents>`), false},
	{"reference with an upper-case X", false, v2Doc(`<Contents><Key>&#X41;</Key></Contents>`), false},
	{"hex digits in a decimal reference", false, v2Doc(`<Contents><Key>&#1f;</Key></Contents>`), false},
	{"unknown entity", false, v2Doc(`<Contents><Key>&nbsp;</Key></Contents>`), false},
	{"entity without semicolon", false, v2Doc(`<Contents><Key>a&amp b</Key></Contents>`), false},
	{"bare ampersand", false, v2Doc(`<Contents><Key>a & b</Key></Contents>`), false},
	{"non-ASCII keys", false, v2Doc(`<Contents><Key>ünïcödé/日本語/😀.txt</Key></Contents><CommonPrefixes><Prefix>目录/</Prefix></CommonPrefixes>`), true},
	{"replacement character", false, v2Doc("<Contents><Key>a\uFFFDb</Key></Contents>"), true},
	{"invalid UTF-8", false, v2Doc("<Contents><Key>a\xffb</Key></Contents>"), false},
	{"truncated UTF-8", false, v2Doc("<Contents><Key>a\xe6\x97</Key></Contents>"), false},
	{"U+FFFF", false, v2Doc("<Contents><Key>a\uFFFFb</Key></Contents>"), false},
	{"control character", false, v2Doc("<Contents><Key>a\x01b</Key></Contents>"), false},
	{"DEL", false, v2Doc("<Contents><Key>a\x7fb</Key></Contents>"), true},
	{"tab and newline in a value", false, v2Doc("<Contents><Key>a\tb\nc</Key></Contents>"), true},
	{"carriage return in a value", false, v2Doc("<Contents><Key>a\r\nb\rc</Key></Contents>"), false},
	{"carriage returns between elements", false, strings.ReplaceAll(v2Doc("\n<Name>b</Name>\n<Contents>\n<Key>k</Key>\n</Contents>\n"), "\n", "\r\n"), false},
	{"]]> in text", false, v2Doc(`<Contents><Key>a]]>b</Key></Contents>`), false},
	{"]]> interrupted by a reference", false, v2Doc(`<Contents><Key>a]]&gt;b]&#93;>c&#93;]>d</Key></Contents>`), true},
	{"> and ]] in text", false, v2Doc(`<Contents><Key>a>b]]c]>d]] >e</Key></Contents>`), true},
	{"white space is kept", false, v2Doc(`<Name> b </Name><Contents><Key>  k  </Key><ETag>` + "\n" + `</ETag></Contents>`), true},
	{"empty and missing elements", false, v2Doc(`<Name></Name><Prefix/><Delimiter></Delimiter><EncodingType/><NextContinuationToken/><ContinuationToken></ContinuationToken><StartAfter/>` +
		`<Contents><Key></Key><ETag/><StorageClass/><ChecksumType/><ChecksumAlgorithm/><Owner/><RestoreStatus/></Contents><Contents/><Contents></Contents><CommonPrefixes/><CommonPrefixes><Prefix/></CommonPrefixes><CommonPrefixes></CommonPrefixes>`), true},
	{"empty document element", false, xmlDecl + `<ListBucketResult/>`, true},
	{"CDATA", false, v2Doc(`<Contents><Key><![CDATA[a<b]]></Key></Contents>`), false},
	{"comment in a value", false, v2Doc(`<Contents><Key>a<!-- c -->b</Key></Contents>`), false},
	{"comment between elements", false, v2Doc(`<!-- c --><Contents><Key>a</Key></Contents>`), false},
	{"processing instruction", false, v2Doc(`<?pi x?><Contents><Key>a</Key></Contents>`), false},
	{"element in a value", false, v2Doc(`<Contents><Key>a<b/>c</Key></Contents>`), false},
	{"text between elements", false, v2Doc(`x<Contents>y<Key>a</Key>z</Contents>`), false},

	// Numbers, booleans and times.
	{"numbers", false, v2Doc(`<KeyCount>007</KeyCount><MaxKeys>2147483647</MaxKeys><Contents><Size>0</Size></Contents><Contents><Size>999999999999999999</Size></Contents><Contents><Size>9223372036854775807</Size></Contents><Contents><Size>-5</Size></Contents><Contents><Size>+5</Size></Contents>`), true},
	{"KeyCount at the 32-bit minimum", false, v2Doc(`<KeyCount>-2147483648</KeyCount>`), true},
	{"KeyCount past 32 bits", false, v2Doc(`<KeyCount>2147483648</KeyCount>`), false},
	{"MaxKeys past 32 bits", false, v2Doc(`<MaxKeys>-2147483649</MaxKeys>`), false},
	{"counts the SDK truncates to 32 bits", false, v2Doc(`<KeyCount>4294967297</KeyCount><MaxKeys>-4294967295</MaxKeys>`), false},
	{"versions MaxKeys past 32 bits", true, versionsDoc(`<MaxKeys>4294967297</MaxKeys>`), false},
	{"size out of range", false, v2Doc(`<Contents><Size>9223372036854775808</Size></Contents>`), false},
	{"size with a space", false, v2Doc(`<Contents><Size> 5</Size></Contents>`), false},
	{"size with an underscore", false, v2Doc(`<Contents><Size>1_000</Size></Contents>`), false},
	{"empty size", false, v2Doc(`<Contents><Size></Size></Contents>`), false},
	{"empty KeyCount", false, v2Doc(`<KeyCount/>`), false},
	{"fractional size", false, v2Doc(`<Contents><Size>5.0</Size></Contents>`), false},
	{"booleans", false, v2Doc(`<IsTruncated>TRUE</IsTruncated><Contents><RestoreStatus><IsRestoreInProgress>1</IsRestoreInProgress></RestoreStatus></Contents><Contents><RestoreStatus><IsRestoreInProgress>f</IsRestoreInProgress></RestoreStatus></Contents>`), true},
	{"boolean yes", false, v2Doc(`<IsTruncated>yes</IsTruncated>`), false},
	{"empty boolean", false, v2Doc(`<IsTruncated/>`), false},
	{"times", false, v2Doc(`<Contents><LastModified>2024-05-01T10:11:12Z</LastModified></Contents><Contents><LastModified>2024-05-01T10:11:12.1Z</LastModified></Contents><Contents><LastModified>2024-02-29T23:59:59.123456789Z</LastModified></Contents><Contents><LastModified>0000-01-01T00:00:00.000Z</LastModified></Contents>` +
		`<Contents><LastModified>2024-05-01T10:11:12+02:00</LastModified></Contents><Contents><LastModified>2024-05-01T10:11:12.5</LastModified></Contents><Contents><LastModified>2024-05-01T10:11:12,5Z</LastModified></Contents><Contents><LastModified>2024-05-01T10:11:12.1234567891Z</LastModified></Contents>`), true},
	{"30 February", false, v2Doc(`<Contents><LastModified>2023-02-29T00:00:00Z</LastModified></Contents>`), false},
	{"hour 24", false, v2Doc(`<Contents><LastModified>2024-05-01T24:00:00Z</LastModified></Contents>`), false},
	{"HTTP date", false, v2Doc(`<Contents><LastModified>Wed, 01 May 2024 10:11:12 GMT</LastModified></Contents>`), false},
	{"empty time", false, v2Doc(`<Contents><LastModified/></Contents>`), false},

	// Structure.
	{"repeated elements", false, v2Doc(`<Name>a</Name><Name>b</Name><IsTruncated>true</IsTruncated><IsTruncated>false</IsTruncated>` +
		`<Contents><Key>a</Key><Key>b</Key><Size>1</Size><Size>2</Size><ETag>x</ETag><ETag/><LastModified>2024-05-01T10:11:12Z</LastModified><LastModified>2024-05-02T10:11:12Z</LastModified>` +
		`<Owner><ID>1</ID></Owner><Owner><DisplayName>n</DisplayName><ID>2</ID><ID>3</ID></Owner><RestoreStatus><IsRestoreInProgress>true</IsRestoreInProgress></RestoreStatus><RestoreStatus><RestoreExpiryDate>2024-05-01T10:11:12Z</RestoreExpiryDate></RestoreStatus></Contents>` +
		`<CommonPrefixes><Prefix>a/</Prefix><Prefix>b/</Prefix></CommonPrefixes>`), true},
	{"element names in another case", false, v2Doc(`<NAME>b</NAME><istruncated>true</istruncated><keycount>1</keycount><CONTENTS><KEY>k</KEY><size>1</size><etag>e</etag><lastmodified>2024-05-01T10:11:12Z</lastmodified><STORAGECLASS>X</STORAGECLASS><owner><id>i</id><DISPLAYNAME>n</DISPLAYNAME></owner></CONTENTS><commonprefixes><PREFIX>p/</PREFIX></commonprefixes>`), true},
	{"names that fold beyond ASCII", false, v2Doc("<Contents><\u212aey>k</\u212aey><\u017fize>1</\u017fize></Contents>"), false},
	{"unknown elements", false, v2Doc(`<Marker/><Extra a="1"><Deep><Deeper>x</Deeper><Deeper/></Deep>text</Extra><Contents><Key>k</Key><Type>Normal</Type><Key2>x</Key2><Keys>y</Keys><VersionId>v</VersionId><IsLatest>true</IsLatest></Contents><Version><Key>k</Key></Version>`), true},
	{"unknown element with a broken value inside", false, v2Doc(`<Extra><Size>abc</Size><LastModified>never</LastModified></Extra>`), true},
	{"unknown element nested deeply", false, v2Doc(strings.Repeat("<a>", 20) + strings.Repeat("</a>", 20)), false},
	{"entry elements of the other operation", true, versionsDoc(`<Contents><Key>k</Key></Contents><KeyCount>x</KeyCount><Version><Key>k</Key></Version><DeleteMarker><Key>d</Key><ETag>e</ETag><Size>bad</Size><StorageClass>S</StorageClass></DeleteMarker>`), true},
	{"attributes", false, `<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/" xmlns:xsi='http://www.w3.org/2001/XMLSchema-instance'  a = "x y"><Contents xsi:type="Thing"><Key a="1"b='2'>k</Key><Owner xsi:type="CanonicalUser"><ID>i</ID></Owner></Contents><Name xmlns="other">b</Name></ListBucketResult>`, true},
	{"attribute with a reference", false, `<ListBucketResult a="&amp;"><Name>b</Name></ListBucketResult>`, false},
	{"attribute with markup", false, `<ListBucketResult a="<"><Name>b</Name></ListBucketResult>`, false},
	{"attribute without quotes", false, `<ListBucketResult a=b><Name>b</Name></ListBucketResult>`, false},
	{"attribute without a value", false, `<ListBucketResult a><Name>b</Name></ListBucketResult>`, false},
	{"namespace prefixes", false, `<s3:ListBucketResult xmlns:s3="http://s3.amazonaws.com/doc/2006-03-01/"><s3:Name>b</s3:Name><s3:Contents><s3:Key>k</s3:Key></s3:Contents></s3:ListBucketResult>`, false},
	{"another document element", false, `<Anything><Name>b</Name><Contents><Key>k</Key></Contents></Anything>`, true},
	{"error document with status 200", false, xmlDecl + `<Error><Code>InternalError</Code><Message>We encountered an internal error. Please try again.</Message><RequestId>R</RequestId><HostId>H</HostId></Error>`, true},
	{"white space in tags", false, `<ListBucketResult ><Name` + "\n" + `>b</Name><Contents` + "\t" + `/></ListBucketResult>`, true},
	{"white space in an end tag", false, `<ListBucketResult><Name>b</Name ></ListBucketResult>`, false},
	{"mismatched end tag", false, `<ListBucketResult><Name>b</name></ListBucketResult>`, false},
	{"mismatched end tag of an entry", false, v2Doc(`<Contents><Key>k</Key></Content>`), false},
	{"end tag with a longer name", false, v2Doc(`<Contents><Key>k</Keys></Contents>`), false},
	{"unclosed entry", false, v2Doc(`<Contents><Key>k</Key>`), false},
	{"stray end tag", false, v2Doc(`</Contents>`), false},
	{"content after the document element", false, v2Doc(`<Name>b</Name>`) + "\n<garbage &&& <<<", true},
	{"second document element", false, v2Doc(`<Name>a</Name>`) + v2Doc(`<Name>b</Name>`), true},

	// The start of the document.
	{"declaration with single quotes", false, `<?xml version='1.0' encoding='utf-8'?><ListBucketResult><Name>b</Name></ListBucketResult>`, true},
	{"declaration without encoding", false, `<?xml version="1.0"?>` + "\n\n" + `<ListBucketResult><Name>b</Name></ListBucketResult>`, true},
	{"declaration with a space before the end", false, `<?xml version="1.0" encoding="Utf-8" ?><ListBucketResult><Name>b</Name></ListBucketResult>`, true},
	{"empty declaration", false, `<?xml?><ListBucketResult><Name>b</Name></ListBucketResult>`, true},
	{"version 1.1", false, `<?xml version="1.1"?><ListBucketResult><Name>b</Name></ListBucketResult>`, false},
	{"another encoding", false, `<?xml version="1.0" encoding="ISO-8859-1"?><ListBucketResult><Name>b</Name></ListBucketResult>`, false},
	{"UTF-16 declared", false, `<?xml version="1.0" encoding="UTF-16"?><ListBucketResult><Name>b</Name></ListBucketResult>`, false},
	{"declaration repeated", false, `<?xml version="1.0"?><?xml version="1.0"?><ListBucketResult><Name>b</Name></ListBucketResult>`, false},
	{"version given twice", false, `<?xml version="1.0" version="1.1"?><ListBucketResult><Name>b</Name></ListBucketResult>`, false},
	{"another processing instruction first", false, `<?xmlfoo version="1.0"?><ListBucketResult><Name>b</Name></ListBucketResult>`, false},
	{"byte order mark", false, "\ufeff" + v2Doc(`<Name>b</Name>`), false},
	{"DOCTYPE", false, xmlDecl + `<!DOCTYPE ListBucketResult [<!ENTITY x "y">]><ListBucketResult><Name>&x;</Name></ListBucketResult>`, false},
	{"white space before the declaration", false, " " + v2Doc(`<Name>b</Name>`), false},
	{"text before the document element", false, `hello<ListBucketResult><Name>b</Name></ListBucketResult>`, false},
	{"empty body", false, ``, false},
	{"white space only", false, " \n", false},
	{"declaration only", false, xmlDecl, false},
	{"not XML", false, `{"error":"nope"}`, false},
	{"HTML", false, `<html><body><h1>502 Bad Gateway</h1><br></body></html>`, false},
	{"cut in a tag", false, `<ListBucketResult><Name>b</Name><Conten`, false},
	{"cut in a value", false, `<ListBucketResult><Name>b`, false},
	{"cut in a reference", false, `<ListBucketResult><Name>b&am`, false},
	{"cut after the document element started", false, `<ListBucketResult>`, false},
}

func TestListDecodeMatchesSDK(t *testing.T) {
	h := newListHarness(t)
	for _, c := range listCases {
		t.Run(c.name, func(t *testing.T) {
			for _, chunked := range []bool{false, true} {
				res, fast := h.same(t, c.versions, listReply{body: []byte(c.doc), chunked: chunked,
					header: http.Header{"X-Amz-Request-Id": {"REQ1"}, "X-Amz-Id-2": {"HOST1"}}})
				if fast != c.fast {
					t.Errorf("decoded by the fast decoder: %t, want %t (%s)", fast, c.fast, dumpResult(res))
				}
				if res.err == "" && (res.requestID != "REQ1" || res.hostID != "HOST1") {
					t.Errorf("request ID %q, host ID %q", res.requestID, res.hostID)
				}
			}
			// The same document for the other operation, which knows other elements.
			h.same(t, !c.versions, listReply{body: []byte(c.doc)})
		})
	}
}

// What the decoder returns is spot-checked on its own, so that an output the
// two decoders agree on is also the right one.
func TestListDecodeValues(t *testing.T) {
	h := newListHarness(t)
	res, fast := h.same(t, false, listReply{body: []byte(listCases[0].doc), header: http.Header{"X-Amz-Request-Charged": {" requester "}}})
	if !fast || res.err != "" {
		t.Fatalf("fast=%t err=%s", fast, res.err)
	}
	out := res.out.(*s3.ListObjectsV2Output)
	if len(out.Contents) != 3 || len(out.CommonPrefixes) != 2 || out.RequestCharged != types.RequestChargedRequester {
		t.Fatalf("%s", dumpResult(res))
	}
	o := out.Contents[1]
	if aws.ToString(o.Key) != "photos/big.bin" || aws.ToInt64(o.Size) != 5368709120 || aws.ToString(o.ETag) != `"0f343b0931126a20f133d67c2b018a3b-17"` ||
		!o.LastModified.Equal(time.Date(2023, 12, 31, 23, 59, 59, 0, time.UTC)) || o.StorageClass != types.ObjectStorageClassGlacier ||
		!reflect.DeepEqual(o.ChecksumAlgorithm, []types.ChecksumAlgorithm{types.ChecksumAlgorithmCrc32, types.ChecksumAlgorithmSha256}) ||
		o.ChecksumType != types.ChecksumTypeComposite || aws.ToString(o.Owner.DisplayName) != "owner" ||
		aws.ToBool(o.RestoreStatus.IsRestoreInProgress) || o.RestoreStatus.RestoreExpiryDate.Day() != 1 {
		t.Fatalf("%s", dumpResult(res))
	}
	if !aws.ToBool(out.IsTruncated) || aws.ToString(out.NextContinuationToken) != "1ueGcxLPRx1Tr/XYExHnhbYLgveDs2J/wm36Hy4vbOwM=" ||
		aws.ToInt32(out.KeyCount) != 3 || out.EncodingType != types.EncodingTypeUrl || aws.ToString(out.CommonPrefixes[1].Prefix) != "photos/2024/" {
		t.Fatalf("%s", dumpResult(res))
	}
	// Appending to one entry's checksum algorithms must not reach the next entry's.
	first := out.Contents[0].ChecksumAlgorithm
	_ = append(first, "X")
	if out.Contents[1].ChecksumAlgorithm[0] != types.ChecksumAlgorithmCrc32 {
		t.Fatal("entries share the storage of their checksum algorithms")
	}
}

// A decoded page keeps nothing of the buffer its body was read into: the
// buffer is reused for the next response.
func TestListDecodeDoesNotAliasTheBody(t *testing.T) {
	h := newListHarness(t)
	h.reply = listReply{body: []byte(listCases[0].doc)}
	first := h.call(false, true)
	want := dumpResult(first)
	other := bytes.Repeat([]byte("x"), len(listCases[0].doc)+100)
	for range 20 {
		h.reply = listReply{body: other}
		h.call(false, true)
		h.reply = listReply{body: []byte(v2Doc(`<Contents><Key>zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz</Key></Contents>`))}
		h.call(false, true)
	}
	if got := dumpResult(first); got != want {
		t.Fatalf("a decoded page changed:\n was %s\n now %s", want, got)
	}
}

func TestListDecodeErrorsAreTheSDKs(t *testing.T) {
	h := newListHarness(t)
	doc := []byte(listCases[0].doc)
	rootEnd := bytes.Index(doc, []byte("</ListBucketResult>")) + len("</ListBucketResult>")
	trailing := append(append([]byte(nil), doc...), bytes.Repeat([]byte(" "), 5000)...)
	for _, c := range []struct {
		name    string
		reply   listReply
		wantErr string // a part of the error text; "" = success
	}{
		{"no such bucket", listReply{status: 404, body: []byte(xmlDecl + `<Error><Code>NoSuchBucket</Code><Message>The specified bucket does not exist</Message><BucketName>b</BucketName><RequestId>R404</RequestId><HostId>H</HostId></Error>`)}, "NoSuchBucket"},
		{"access denied", listReply{status: 403, body: []byte(xmlDecl + `<Error><Code>AccessDenied</Code><Message>Access Denied</Message></Error>`)}, "AccessDenied"},
		{"error without a body", listReply{status: 503}, "503"},
		{"error that is not XML", listReply{status: 502, body: []byte("<html>Bad Gateway</html>")}, "502"},
		{"redirect", listReply{status: 301, body: []byte(xmlDecl + `<Error><Code>PermanentRedirect</Code><Message>m</Message><Endpoint>b.s3.eu-west-1.amazonaws.com</Endpoint></Error>`), header: http.Header{"X-Amz-Bucket-Region": {"eu-west-1"}}}, "PermanentRedirect"},
		{"error with status 200", listReply{body: []byte(xmlDecl + `<Error><Code>SlowDown</Code><Message>Please reduce your request rate.</Message></Error>`)}, "SlowDown"},
		{"status 204", listReply{status: 204}, ""},
		{"status 206 with a listing", listReply{status: 206, body: doc}, ""},
		{"request fails", listReply{doErr: errors.New("dial tcp: no route to host")}, "no route to host"},
		{"body cut in the first bytes", listReply{body: doc, failAt: 10}, errBodyCut.Error()},
		{"body cut in the middle", listReply{body: doc, failAt: len(doc) / 2}, errBodyCut.Error()},
		{"body cut before its last byte", listReply{body: doc, failAt: len(doc) - 1}, errBodyCut.Error()},
		{"body cut after the document element", listReply{body: trailing, failAt: rootEnd + 4500}, ""},
		{"body cut, chunked", listReply{body: doc, failAt: len(doc) / 2, chunked: true}, errBodyCut.Error()},
		{"malformed", listReply{body: []byte(`<ListBucketResult><Contents><Key>k</Contents></ListBucketResult>`)}, "XML syntax error"},
		{"malformed after 2000 bytes", listReply{body: []byte(v2Doc(strings.Repeat(`<Contents><Key>k</Key></Contents>`, 100) + `<MaxKeys>many</MaxKeys>`))}, "invalid syntax"},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, versions := range []bool{false, true} {
				res, _ := h.same(t, versions, c.reply)
				if (c.wantErr == "") != (res.err == "") || !strings.Contains(res.err, c.wantErr) {
					t.Fatalf("error %q, want one with %q", res.err, c.wantErr)
				}
			}
		})
	}
}

// A response larger than the decoder buffers is streamed by the SDK, from
// the bytes already read and the rest of the body.
func TestListDecodeOversizedBody(t *testing.T) {
	defer func(n int) { listBodyLimit = n }(listBodyLimit)
	listBodyLimit = 1 << 10
	h := newListHarness(t)
	doc := []byte(v2Doc(strings.Repeat(`<Contents><Key>some/key</Key><Size>1</Size></Contents>`, 500)))
	for _, chunked := range []bool{false, true} {
		res, _ := h.same(t, false, listReply{body: doc, chunked: chunked})
		if res.err != "" || len(res.out.(*s3.ListObjectsV2Output).Contents) != 500 || !res.drained {
			t.Fatalf("%s", dumpResult(res))
		}
	}
	res, _ := h.same(t, false, listReply{body: doc, failAt: 20000})
	if !strings.Contains(res.err, errBodyCut.Error()) {
		t.Fatalf("%s", dumpResult(res))
	}
}

func TestReadListBody(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789"), 30000)
	for _, size := range []int64{-1, 0, 10, int64(len(data)) - 1, int64(len(data)), int64(len(data)) + 1, 1 << 40} {
		for _, bufCap := range []int{0, 100, len(data), len(data) + 1, len(data) * 2} {
			got, complete, err := readListBody(&replyBody{data: data}, make([]byte, 0, bufCap), size)
			if err != nil || !complete || !bytes.Equal(got, data) {
				t.Fatalf("size %d cap %d: %d bytes, complete=%t, err=%v", size, bufCap, len(got), complete, err)
			}
		}
	}
	got, complete, err := readListBody(&replyBody{data: data, failAt: 1234}, nil, int64(len(data)))
	if err != errBodyCut || complete || !bytes.Equal(got, data[:1234]) {
		t.Fatalf("%d bytes, complete=%t, err=%v", len(got), complete, err)
	}
}

// FastList changes the two listing operations only, and once; sdkList, which
// the other tests rely on, takes it out again.
func TestFastListInstallsOnce(t *testing.T) {
	h := newListHarness(t)
	var got []string
	look := func(o *s3.Options) {
		o.APIOptions = append(o.APIOptions, func(st *middleware.Stack) error {
			m, _ := st.Deserialize.Get("OperationDeserializer")
			ld, ok := m.(*listDeserializer)
			if ok {
				if _, twice := ld.sdk.(*listDeserializer); twice {
					t.Errorf("%s: the list decoder wraps itself", st.ID())
				}
			}
			got = append(got, fmt.Sprintf("%s=%t", st.ID(), ok))
			return nil
		})
	}
	h.reply = listReply{body: []byte(listCases[0].doc)}
	ctx := context.Background()
	h.c.S3().ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String("b")}, noRetry, FastList, FastList, look)
	h.c.S3().ListObjectVersions(ctx, &s3.ListObjectVersionsInput{Bucket: aws.String("b")}, noRetry, FastList, look)
	h.c.S3().ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String("b")}, noRetry, FastList, sdkList, look)
	h.c.S3().ListObjectVersions(ctx, &s3.ListObjectVersionsInput{Bucket: aws.String("b")}, noRetry, sdkList, look)
	h.c.S3().ListObjects(ctx, &s3.ListObjectsInput{Bucket: aws.String("b")}, noRetry, FastList, look)
	h.c.S3().HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String("b"), Key: aws.String("k")}, noRetry, FastList, look)
	want := []string{"ListObjectsV2=true", "ListObjectVersions=true", "ListObjectsV2=false", "ListObjectVersions=false", "ListObjects=false", "HeadObject=false"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// recordingTransport keeps the body of every response.
type recordingTransport struct {
	base http.RoundTripper
	mu   sync.Mutex
	docs [][]byte
}

func (r *recordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := r.base.RoundTrip(req)
	if err != nil {
		return resp, err
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.docs = append(r.docs, body)
	r.mu.Unlock()
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return resp, nil
}

var fixtureKeys = []string{
	"plain.txt", "dir/", "dir/a b.txt", "dir/sub/ü+%&<>\"'.bin", "dir/sub/日本語.txt", "dir/sub/😀", "tab\there", "line\nbreak", "cr\rhere",
	"semi;colon=equals?question#hash", "back\\slash", "]]>", "a&amp;b", " leading and trailing ", "z/y/x/w/v/u", "ctrl\x01char",
}

// The fixture's listings, over a real connection: every page is decoded by
// the fast decoder itself and gives what the SDK gives.
func TestListDecodeFixtureListings(t *testing.T) {
	t.Parallel()
	srv := s3test.New()
	t.Cleanup(srv.Close)
	srv.CreateBucket("plain", false)
	srv.CreateBucket("versioned", true)
	for i, k := range fixtureKeys {
		for _, b := range []string{"plain", "versioned"} {
			srv.PutObject(b, k, bytes.Repeat([]byte("x"), i), "", nil)
		}
	}
	for i := range 40 {
		srv.PutObject("plain", fmt.Sprintf("many/%03d", i), nil, "", nil)
		srv.PutObject("versioned", "dir/a b.txt", []byte(strconv.Itoa(i)), "", nil)
	}
	srv.DeleteObject("versioned", "plain.txt")
	srv.SetStorageClass("plain", "plain.txt", "GLACIER")

	rec := &recordingTransport{base: http.DefaultTransport}
	c, err := New(context.Background(), Config{Endpoint: srv.URL, Region: "us-east-1", AccessKeyID: "ak", SecretAccessKey: "sk", UsePathStyle: true, HTTPClient: &http.Client{Transport: rec}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	type listing struct {
		versions bool
		docs     [][]byte
	}
	var listings []listing
	for _, bucket := range []string{"plain", "versioned"} {
		for _, delim := range []string{"", "/"} {
			for _, prefix := range []string{"", "dir/", "none/"} {
				for _, enc := range []types.EncodingType{"", types.EncodingTypeUrl} {
					for _, fast := range []bool{false, true} {
						opts := []func(*s3.Options){sdkList}
						if fast {
							opts[0] = FastList
						}
						var pages [2][]any
						rec.docs = nil
						in := &s3.ListObjectsV2Input{Bucket: aws.String(bucket), MaxKeys: aws.Int32(7), EncodingType: enc, Prefix: aws.String(prefix), FetchOwner: aws.Bool(true)}
						if delim != "" {
							in.Delimiter = aws.String(delim)
						}
						for {
							out, err := c.S3().ListObjectsV2(ctx, in, opts...)
							if err != nil {
								t.Fatal(err)
							}
							out.ResultMetadata = middleware.Metadata{}
							pages[0] = append(pages[0], out)
							if !aws.ToBool(out.IsTruncated) {
								break
							}
							in.ContinuationToken = out.NextContinuationToken
						}
						if !fast {
							listings = append(listings, listing{false, rec.docs})
						}
						rec.docs = nil
						vin := &s3.ListObjectVersionsInput{Bucket: aws.String(bucket), MaxKeys: aws.Int32(7), EncodingType: enc, Prefix: aws.String(prefix)}
						if delim != "" {
							vin.Delimiter = aws.String(delim)
						}
						for {
							out, err := c.S3().ListObjectVersions(ctx, vin, opts...)
							if err != nil {
								t.Fatal(err)
							}
							out.ResultMetadata = middleware.Metadata{}
							pages[1] = append(pages[1], out)
							if !aws.ToBool(out.IsTruncated) {
								break
							}
							vin.KeyMarker, vin.VersionIdMarker = out.NextKeyMarker, out.NextVersionIdMarker
							if enc == types.EncodingTypeUrl {
								k, _ := urlDecode(aws.ToString(out.NextKeyMarker))
								vin.KeyMarker = aws.String(k)
							}
						}
						if !fast {
							listings = append(listings, listing{true, rec.docs})
						}
					}
				}
			}
		}
	}
	h := newListHarness(t)
	pages, entries := 0, 0
	for _, l := range listings {
		for _, doc := range l.docs {
			res, fast := h.same(t, l.versions, listReply{body: doc})
			if !fast {
				t.Fatalf("the fast decoder gave up on a fixture page:\n%s", doc)
			}
			if res.err != "" {
				t.Fatalf("%s\n%s", res.err, doc)
			}
			pages++
			switch out := res.out.(type) {
			case *s3.ListObjectsV2Output:
				entries += len(out.Contents) + len(out.CommonPrefixes)
			case *s3.ListObjectVersionsOutput:
				entries += len(out.Versions) + len(out.DeleteMarkers) + len(out.CommonPrefixes)
			}
		}
	}
	if pages < 50 || entries < 500 {
		t.Fatalf("only %d pages with %d entries were compared", pages, entries)
	}
}

func urlDecode(s string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '+':
			b.WriteByte(' ')
		case s[i] == '%' && i+2 < len(s):
			n, err := strconv.ParseUint(s[i+1:i+3], 16, 8)
			if err != nil {
				return "", err
			}
			b.WriteByte(byte(n))
			i += 2
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String(), nil
}

// A listing over a real connection, sent in chunks without a length.
func TestListDecodeOverHTTP(t *testing.T) {
	doc := []byte(v2Doc(strings.Repeat(`<Contents><Key>some/key</Key><LastModified>2024-05-01T10:11:12.000Z</LastModified><ETag>&quot;abc&quot;</ETag><Size>1</Size><StorageClass>STANDARD</StorageClass></Contents>`, 3000)))
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/xml")
		w.Header().Set("x-amz-request-id", "RID")
		w.Write(doc[:len(doc)/3])
		w.(http.Flusher).Flush()
		w.Write(doc[len(doc)/3:])
	}))
	t.Cleanup(srv.Close)
	c, err := New(context.Background(), testConfig(srv))
	if err != nil {
		t.Fatal(err)
	}
	var outs [2]*s3.ListObjectsV2Output
	for i, opts := range [][]func(*s3.Options){{sdkList}, {FastList}} {
		// Several calls on one connection: a body left unread would break the next.
		for range 5 {
			out, err := c.S3().ListObjectsV2(context.Background(), &s3.ListObjectsV2Input{Bucket: aws.String("b")}, opts...)
			if err != nil {
				t.Fatal(err)
			}
			if id, _ := awsmiddleware.GetRequestIDMetadata(out.ResultMetadata); id != "RID" {
				t.Fatalf("request ID %q", id)
			}
			out.ResultMetadata = middleware.Metadata{}
			outs[i] = out
		}
	}
	if len(outs[1].Contents) != 3000 || !reflect.DeepEqual(outs[0], outs[1]) {
		t.Fatalf("the decoders differ over HTTP: %d and %d entries", len(outs[0].Contents), len(outs[1].Contents))
	}
	if requests.Load() != 10 {
		t.Fatalf("%d requests", requests.Load())
	}
}

// ---- values --------------------------------------------------------------------

var valueSamples = []string{
	"", " ", "0", "1", "007", "123", "-1", "+5", "-0", "1_000", "0x10", "1e3", "1.0", " 1", "1 ", "٣",
	"9223372036854775807", "9223372036854775808", "-9223372036854775808", "-9223372036854775809",
	"999999999999999999", "1000000000000000000", "12345678901234567890",
	"true", "false", "TRUE", "FALSE", "True", "False", "t", "f", "T", "F", "yes", "no", "tRuE", "true ",
	"2024-05-01T10:11:12Z", "2024-05-01T10:11:12.0Z", "2024-05-01T10:11:12.000Z", "2024-05-01T10:11:12.123456789Z",
	"2024-05-01T10:11:12.999999999Z", "2024-05-01T10:11:12.1234567891Z", "2024-05-01T10:11:12.Z", "2024-05-01T10:11:12,5Z",
	"2024-02-29T00:00:00Z", "2023-02-29T00:00:00Z", "2100-02-29T00:00:00Z", "2000-02-29T00:00:00Z", "2024-04-31T00:00:00Z",
	"2024-00-10T00:00:00Z", "2024-13-10T00:00:00Z", "2024-05-00T00:00:00Z", "2024-05-32T00:00:00Z",
	"2024-05-01T24:00:00Z", "2024-05-01T23:60:00Z", "2024-05-01T23:59:60Z", "2024-05-01T23:59:59Z",
	"0000-01-01T00:00:00Z", "9999-12-31T23:59:59.999999999Z", "2024-05-01t10:11:12z", "2024-05-01 10:11:12Z",
	"2024-05-01T10:11:12", "2024-05-01T10:11:12+02:00", "2024-05-01T10:11:12.5-07:00", "2024-05-01T10:11:12.5", "2024-05-01T10:11Z",
	"2024-5-1T10:11:12Z", "20240501T101112Z", "Wed, 01 May 2024 10:11:12 GMT", "1714558272", "2024-05-01T10:11:12ZZ", "2024-05-01T1a:11:12Z",
	"2024-05-01T10:11:12.12a4Z", "-024-05-01T10:11:12Z", "2024-05-01T-1:11:12Z",
}

func checkValue(t testing.TB, s string) {
	t.Helper()
	gi, okI := listInt([]byte(s))
	wi, errI := strconv.ParseInt(s, 10, 64)
	if okI != (errI == nil) || okI && gi != wi {
		t.Fatalf("listInt(%q) = %d, %t; strconv.ParseInt: %d, %v", s, gi, okI, wi, errI)
	}
	gb, okB := listBool([]byte(s))
	wb, errB := strconv.ParseBool(s)
	if okB != (errB == nil) || okB && gb != wb {
		t.Fatalf("listBool(%q) = %t, %t; strconv.ParseBool: %t, %v", s, gb, okB, wb, errB)
	}
	gt, okT := listTime([]byte(s))
	wt, errT := smithytime.ParseDateTime(s)
	// == and not Equal: the two must be the same value, location included.
	if okT != (errT == nil) || okT && gt != wt {
		t.Fatalf("listTime(%q) = %v, %t; ParseDateTime: %v, %v", s, gt, okT, wt, errT)
	}
	if ft, ok := fastTime([]byte(s)); ok && (errT != nil || ft != wt) {
		t.Fatalf("fastTime(%q) = %v; ParseDateTime: %v, %v", s, ft, wt, errT)
	}
}

func TestListValuesMatchTheSDK(t *testing.T) {
	for _, s := range valueSamples {
		checkValue(t, s)
	}
	// Every day of a few years, leap and not, and every length of fraction.
	for _, year := range []int{1900, 2000, 2023, 2024} {
		for month := 1; month <= 12; month++ {
			for day := 1; day <= 31; day++ {
				checkValue(t, fmt.Sprintf("%04d-%02d-%02dT12:34:56Z", year, month, day))
			}
		}
	}
	for digits := 1; digits <= 10; digits++ {
		checkValue(t, "2024-05-01T10:11:12."+strings.Repeat("1", digits)+"Z")
		checkValue(t, "2024-05-01T10:11:12."+strings.Repeat("0", digits-1)+"7Z")
	}
	if _, ok := fastTime([]byte("2024-05-01T10:11:12.000Z")); !ok {
		t.Fatal("the usual form of a time is not read by fastTime")
	}
}

func FuzzListValues(f *testing.F) {
	for _, s := range valueSamples {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) { checkValue(t, s) })
}

// Thousands of generated documents give the same result with both decoders,
// and enough of them are decoded by the fast decoder itself for that to mean
// something.
func TestListDecodeGeneratedDocuments(t *testing.T) {
	t.Parallel()
	n := 4000
	if testing.Short() {
		n = 500
	}
	h := newListHarness(t)
	for _, versions := range []bool{false, true} {
		fastCount, entries := 0, 0
		for seed := range n {
			doc := genListDoc(rand.New(rand.NewPCG(uint64(seed), 7)), versions)
			res, fast := h.same(t, versions, listReply{body: doc})
			if fast {
				fastCount++
				// An <Error> document with status 200 is an error to the SDK
				// before any decoder sees it.
				if res.err != "" && !strings.Contains(res.err, "StatusCode: 500") {
					t.Fatalf("seed %d: the fast decoder decoded a document the SDK rejects: %s\n%q", seed, res.err, doc)
				}
				switch out := res.out.(type) {
				case *s3.ListObjectsV2Output:
					entries += len(out.Contents) + len(out.CommonPrefixes)
				case *s3.ListObjectVersionsOutput:
					entries += len(out.Versions) + len(out.DeleteMarkers) + len(out.CommonPrefixes)
				}
			}
		}
		t.Logf("versions=%t: %d of %d documents decoded by the fast decoder, with %d entries", versions, fastCount, n, entries)
		if fastCount < n/5 || fastCount > n*9/10 || entries < n/2 {
			t.Fatalf("versions=%t: the generated documents do not exercise both paths: %d of %d fast, %d entries", versions, fastCount, n, entries)
		}
	}
}

// FuzzListDecode holds the two decoders against each other on arbitrary
// bodies. The corpus starts from every case and from generated documents.
func FuzzListDecode(f *testing.F) {
	for _, c := range listCases {
		f.Add([]byte(c.doc), c.versions)
	}
	for seed := range 300 {
		f.Add(genListDoc(rand.New(rand.NewPCG(uint64(seed), 11)), seed%2 == 0), seed%2 == 0)
	}
	var h *listHarness
	f.Fuzz(func(t *testing.T, doc []byte, versions bool) {
		if h == nil {
			h = newListHarness(t)
		}
		if len(doc) > 64<<10 {
			return
		}
		h.same(t, versions, listReply{body: doc})
	})
}

// A listing response, read by the decoder or streamed or buffered by the SDK,
// ends in an explicit error past the wire limit instead of filling the memory;
// one within it, however long the listing, decodes as before.
func TestListDecodeWireLimit(t *testing.T) {
	defer func(n, e int) { listWireLimit, listErrorLimit = n, e }(listWireLimit, listErrorLimit)
	defer func(n int) { listBodyLimit = n }(listBodyLimit)
	listWireLimit, listErrorLimit, listBodyLimit = 4<<10, 1<<10, 1<<10
	h := newListHarness(t)
	small := []byte(v2Doc(strings.Repeat(`<Contents><Key>some/key</Key><Size>1</Size></Contents>`, 50)))
	huge := []byte(v2Doc(strings.Repeat(`<Contents><Key>some/key</Key><Size>1</Size></Contents>`, 500)))
	for _, versions := range []bool{false, true} {
		doc := small
		if versions {
			doc = []byte(strings.NewReplacer("ListBucketResult", "ListVersionsResult", "Contents", "Version").Replace(string(small)))
		}
		h.reply = listReply{body: doc}
		if res := h.call(versions, true); res.err != "" {
			t.Errorf("versions=%t: a response within the limit failed: %s", versions, res.err)
		}
	}
	for _, c := range []struct {
		name  string
		reply listReply
	}{
		{"announced", listReply{body: huge}},
		{"chunked", listReply{body: huge, chunked: true}},
		{"error response, announced", listReply{status: 500, body: bytes.Repeat([]byte("x"), 4<<10)}},
		{"error response, chunked", listReply{status: 500, body: bytes.Repeat([]byte("x"), 4<<10), chunked: true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, versions := range []bool{false, true} {
				h.reply = c.reply
				res := h.call(versions, true)
				if !strings.Contains(res.err, "listing response is larger than") {
					t.Errorf("versions=%t: error %q, want the wire limit's", versions, res.err)
				}
			}
		})
	}
}

func TestCappedBody(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789"), 10)
	for _, limit := range []int64{99, 100, 101} {
		got, err := io.ReadAll(&cappedBody{ReadCloser: io.NopCloser(bytes.NewReader(data)), left: limit, limit: limit})
		if over := limit < int64(len(data)); over != (err != nil) || (err == nil && !bytes.Equal(got, data)) || (err != nil && !bytes.Equal(got, data[:limit])) {
			t.Errorf("limit %d: %d bytes, err %v", limit, len(got), err)
		}
	}
}
