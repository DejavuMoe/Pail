package storage

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// benchListPage is a ListObjectsV2 response with n keys. extras adds what
// only some services send: the checksum elements of AWS and an Owner.
func benchListPage(n int, extras bool) []byte {
	var b strings.Builder
	b.WriteString(xmlDecl + "\n<ListBucketResult" + nsAttr + "><Name>bench</Name><Prefix>data/</Prefix>")
	fmt.Fprintf(&b, "<KeyCount>%d</KeyCount><MaxKeys>1000</MaxKeys><EncodingType>url</EncodingType><IsTruncated>true</IsTruncated><NextContinuationToken>token</NextContinuationToken>", n)
	for i := range n {
		fmt.Fprintf(&b, "<Contents><Key>data/report-2024-%09d.parquet</Key><LastModified>2024-05-%02dT%02d:%02d:%02d.000Z</LastModified><ETag>&quot;%032x&quot;</ETag>",
			i, 1+i%28, i/3600%24, i/60%60, i%60, uint64(i)*0x9E3779B97F4A7C15)
		if extras {
			b.WriteString("<ChecksumAlgorithm>CRC64NVME</ChecksumAlgorithm><ChecksumType>FULL_OBJECT</ChecksumType>")
		}
		fmt.Fprintf(&b, "<Size>%d</Size>", int64(i)*7919%50_000_000)
		if extras {
			b.WriteString("<Owner><ID>75aa57f09aa0c8caeab4f8c24e99d10f8e7faeebf76c078efc7c6caea54ba06a</ID><DisplayName>owner</DisplayName></Owner>")
		}
		b.WriteString("<StorageClass>STANDARD</StorageClass></Contents>")
	}
	b.WriteString("</ListBucketResult>")
	return []byte(b.String())
}

func benchVersionsPage(n int) []byte {
	var b strings.Builder
	b.WriteString(xmlDecl + "\n<ListVersionsResult" + nsAttr + "><Name>bench</Name><Prefix>data/</Prefix><KeyMarker></KeyMarker><VersionIdMarker></VersionIdMarker>")
	b.WriteString("<NextKeyMarker>k</NextKeyMarker><NextVersionIdMarker>v</NextVersionIdMarker><MaxKeys>1000</MaxKeys><EncodingType>url</EncodingType><IsTruncated>true</IsTruncated>")
	for i := range n {
		if i%10 == 9 {
			fmt.Fprintf(&b, "<DeleteMarker><Key>data/report-2024-%09d.parquet</Key><VersionId>%032x</VersionId><IsLatest>true</IsLatest><LastModified>2024-05-01T10:11:12.000Z</LastModified>"+
				"<Owner><ID>75aa57f09aa0c8caeab4f8c24e99d10f8e7faeebf76c078efc7c6caea54ba06a</ID><DisplayName>owner</DisplayName></Owner></DeleteMarker>", i, uint64(i)*0xD6E8FEB86659FD93)
			continue
		}
		fmt.Fprintf(&b, "<Version><Key>data/report-2024-%09d.parquet</Key><VersionId>%032x</VersionId><IsLatest>%t</IsLatest><LastModified>2024-05-01T10:11:12.000Z</LastModified>"+
			"<ETag>&quot;%032x&quot;</ETag><Size>%d</Size><Owner><ID>75aa57f09aa0c8caeab4f8c24e99d10f8e7faeebf76c078efc7c6caea54ba06a</ID><DisplayName>owner</DisplayName></Owner>"+
			"<StorageClass>STANDARD</StorageClass></Version>", i, uint64(i)*0xD6E8FEB86659FD93, i%3 == 0, uint64(i)*0x9E3779B97F4A7C15, i*7919)
	}
	b.WriteString("</ListVersionsResult>")
	return []byte(b.String())
}

// BenchmarkListPage is one listing call for a page of 1,000 keys whose
// response is already in memory, with the SDK's decoder and with FastList:
// request building and signing are in both, the difference is the decoding.
//
//	go test ./internal/storage -run '^$' -bench ListPage -benchmem -count 5
func BenchmarkListPage(b *testing.B) {
	const n = 1000
	for _, page := range []struct {
		name     string
		versions bool
		doc      []byte
	}{
		{"objects", false, benchListPage(n, false)},
		{"objects-checksums-owner", false, benchListPage(n, true)},
		{"versions", true, benchVersionsPage(n)},
	} {
		for _, mode := range []struct {
			name string
			opts []func(*s3.Options)
		}{{"sdk", []func(*s3.Options){sdkList}}, {"fast", []func(*s3.Options){FastList}}} {
			b.Run(page.name+"/"+mode.name, func(b *testing.B) {
				h := newListHarness(b)
				h.reply = listReply{body: page.doc}
				ctx := context.Background()
				b.ReportAllocs()
				b.SetBytes(int64(len(page.doc)))
				for b.Loop() {
					if page.versions {
						out, err := h.c.S3().ListObjectVersions(ctx, &s3.ListObjectVersionsInput{Bucket: aws.String("b")}, mode.opts...)
						if err != nil || len(out.Versions)+len(out.DeleteMarkers) != n {
							b.Fatal(err)
						}
					} else {
						out, err := h.c.S3().ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String("b")}, mode.opts...)
						if err != nil || len(out.Contents) != n {
							b.Fatal(err)
						}
					}
				}
				b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/n, "ns/key")
			})
		}
	}
}

// BenchmarkListDecode is the fast decoder alone.
func BenchmarkListDecode(b *testing.B) {
	const n = 1000
	doc := benchListPage(n, false)
	b.ReportAllocs()
	b.SetBytes(int64(len(doc)))
	for b.Loop() {
		var out s3.ListObjectsV2Output
		if !decodeListObjectsV2(doc, &out) || len(out.Contents) != n {
			b.Fatal("not decoded")
		}
	}
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/n, "ns/key")
}
