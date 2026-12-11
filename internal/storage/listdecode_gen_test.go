package storage

import (
	"bytes"
	"math/rand/v2"
	"strings"
)

// docGen writes listing responses that mix everything listCases has, so that
// many documents at the edge of what the fast decoder accepts are compared
// with the SDK. wild sets how often a document strays from that: never (0),
// rarely (1) or often (2).
type docGen struct {
	r    *rand.Rand
	b    bytes.Buffer
	wild int
}

func (g *docGen) pct(p int) bool { return g.r.IntN(100) < p }

// odd is pct for what the fast decoder is expected to give up on.
func (g *docGen) odd(p int) bool {
	switch g.wild {
	case 0:
		return false
	case 1:
		return g.r.IntN(1000) < p
	}
	return g.r.IntN(100) < p
}

func (g *docGen) pick(xs ...string) string { return xs[g.r.IntN(len(xs))] }

// genValues are values of one kind: ok are read by the fast decoder, bad are
// errors or forms it leaves to the SDK.
type genValues struct{ ok, bad []string }

var (
	genTexts = genValues{
		ok: []string{
			"a.txt", "dir/sub/file+name%20x.bin", "photos/2024/05/IMG_0001.jpg", "ünïcödé/日本語.txt", "a&amp;b", "&lt;tag&gt;", "&quot;etag&quot;", "&apos;",
			"&#34;9bb58f26192e4ba00f01e2e7b136bbd8&#34;", "&#x41;&#x1F600;", "&#xD;", "&#13;&#10;", "a]]&gt;b", "]]", "a>b", " lead and trail ", "\n", "\t",
			"tab\there", "\uFFFD", "\x7f", "", "STANDARD", "GLACIER", "url", "/", "CRC32", "FULL_OBJECT", "null", "true", "5", "2024-05-01T10:11:12.000Z",
		},
		bad: []string{
			"&#0;", "&#xD800;", "&#x110000;", "&#xFFFF;", "&unknown;", "&amp", "a]]>b", "\x01", "\xff\xfe", "\uFFFE", "a\rb", "a\r\nb", "&", "<",
			"<![CDATA[x]]>", "<!--c-->", "<b/>", "<b>x</b>", "&#x0000000041;", "&#;",
		},
	}
	genTimes = genValues{
		ok: []string{
			"2024-05-01T10:11:12.000Z", "2024-05-01T10:11:12.000Z", "2024-05-01T10:11:12Z", "2024-05-01T10:11:12.123456789Z", "2024-02-29T23:59:59.9Z",
			"2024-05-01T10:11:12+02:00", "2024-05-01T10:11:12", "0000-01-01T00:00:00Z", "2024-05-01T10:11:12,5Z", "2024-05-01T10:11:12.1234567891Z", "2024-05-01T10:11:12.5&#90;",
		},
		bad: []string{
			"2023-02-29T00:00:00Z", "2024-05-01t10:11:12z", "Wed, 01 May 2024 10:11:12 GMT", "", "2024-05-01T24:00:00Z", "2024-05-01T10:11:60Z", " 2024-05-01T10:11:12Z", "a.txt",
		},
	}
	genInts = genValues{
		ok:  []string{"0", "123", "5368709120", "9223372036854775807", "-1", "+5", "007", "999999999999999999", "&#49;"},
		bad: []string{"9223372036854775808", "1_000", "", " 1", "1.0", "12345678901234567890", "1e3", "a.txt"},
	}
	// genCounts are the 32-bit numbers (KeyCount, MaxKeys): one past 32 bits
	// is left to the SDK, which truncates it.
	genCounts = genValues{
		ok:  []string{"0", "123", "1000", "-1", "+5", "007", "2147483647", "-2147483648", "&#49;"},
		bad: append([]string{"2147483648", "-2147483649", "5368709120"}, genInts.bad...),
	}
	genBools = genValues{
		ok:  []string{"true", "false", "true", "false", "TRUE", "True", "1", "0", "t", "F", "tru&#101;"},
		bad: []string{"yes", "", " true", "a.txt"},
	}
	genClasses    = genValues{ok: []string{"STANDARD", "STANDARD", "STANDARD", "GLACIER", "COLD", ""}, bad: genTexts.bad}
	genAlgorithms = genValues{ok: []string{"CRC32", "CRC64NVME", "CRC64NVME", "SHA256", ""}, bad: genTexts.bad}
	genEncodings  = genValues{ok: []string{"url", "url", "", "URL"}, bad: genTexts.bad}
)

func (g *docGen) value(v genValues) string {
	if g.odd(15) {
		return g.pick(v.bad...)
	}
	return g.pick(v.ok...)
}

// name is an element name: now and then in another case, which the decoders
// accept, or in a form the fast decoder leaves to the SDK.
func (g *docGen) name(n string) string {
	if g.odd(4) {
		// A prefix, and the Kelvin sign, which folds to "k".
		return g.pick("s3:"+n, strings.Replace(n, "K", "\u212A", 1), "ü"+n, "1"+n, "-"+n)
	}
	switch p := g.r.IntN(100); {
	case p < 90:
		return n
	case p < 93:
		return strings.ToLower(n)
	case p < 96:
		return strings.ToUpper(n)
	case p < 98:
		return n + "2" // an element nobody knows
	}
	b := []byte(n)
	b[g.r.IntN(len(b))] ^= 0x20
	return string(b)
}

func (g *docGen) space() {
	if g.odd(6) {
		g.b.WriteString(g.pick("\r\n", "x", "<!-- c -->", "&amp;", "<?pi?>", "\x00", "]]>"))
	}
	if g.pct(15) {
		g.b.WriteString(g.pick("\n", "  ", "\t", "\n    "))
	}
}

func (g *docGen) attrs() string {
	if g.odd(4) {
		return g.pick(` a="&amp;"`, ` a="<"`, ` a=b`, ` a`, ` a="ü"`, ` a:b:c="1"`, ` a="`+"\n"+`"`, ` 1="2"`, ` a="1`, "\r")
	}
	if g.pct(8) {
		return g.pick(nsAttr, ` xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:type="CanonicalUser"`, ` a='1'`, ` a = "x y"`, ` a="1"b="2"`,
			"\n", " ", ` xmlns=""`, ` a="'"`, ` a='"'`, ` a="]]>"`, ` a=""`)
	}
	return ""
}

func (g *docGen) open(n string) string {
	n = g.name(n)
	g.b.WriteString("<" + n + g.attrs() + ">")
	return n
}

func (g *docGen) close(n string) {
	if g.odd(3) {
		g.b.WriteString(g.pick("</"+n+" >", "</"+strings.ToLower(n)+"X>", "</"+n+"x>", "", "</>", "<"+n+">"))
		return
	}
	g.b.WriteString("</" + n + ">")
}

// scalar writes an element with a value. emptyOK allows the self-closing
// form where an empty value is one.
func (g *docGen) scalar(n string, v genValues, emptyOK bool) {
	if emptyOK && g.pct(3) || g.odd(2) {
		g.b.WriteString("<" + g.name(n) + g.pick("/>", " />"))
		return
	}
	n = g.open(n)
	g.b.WriteString(g.value(v))
	g.close(n)
}

func (g *docGen) text(n string) { g.scalar(n, genTexts, true) }

func (g *docGen) unknown(depth int) {
	n := g.open(g.pick("Type", "RgwxTag", "UserMetadata", "Marker", "Extra", "x", "Key", "Size"))
	for range g.r.IntN(3) {
		if depth < 20 && g.pct(40) {
			g.unknown(depth + 1)
		} else {
			g.b.WriteString(g.value(genTexts))
		}
	}
	g.close(n)
}

func (g *docGen) owner() {
	n := g.open("Owner")
	for range g.r.IntN(4) {
		g.space()
		switch g.r.IntN(7) {
		case 0, 1, 2:
			g.scalar("ID", genValues{ok: []string{"75aa57f09aa0c8caeab4f8c24e99d10f8e7faeebf76c078efc7c6caea54ba06a", "75aa57f09aa0c8caeab4f8c24e99d10f8e7faeebf76c078efc7c6caea54ba06a", "other", ""}, bad: genTexts.bad}, true)
		case 3, 4, 5:
			g.scalar("DisplayName", genValues{ok: []string{"owner", "owner", "another", ""}, bad: genTexts.bad}, true)
		default:
			g.unknown(0)
		}
	}
	g.space()
	g.close(n)
}

func (g *docGen) restoreStatus() {
	n := g.open("RestoreStatus")
	for range g.r.IntN(3) {
		g.space()
		switch g.r.IntN(5) {
		case 0, 1:
			g.scalar("IsRestoreInProgress", genBools, false)
		case 2, 3:
			g.scalar("RestoreExpiryDate", genTimes, false)
		default:
			g.unknown(0)
		}
	}
	g.close(n)
}

func (g *docGen) entry(n string) {
	if g.pct(2) {
		g.b.WriteString("<" + n + "/>")
		return
	}
	n = g.open(n)
	for range g.r.IntN(10) {
		g.space()
		switch g.r.IntN(18) {
		case 0, 1, 2:
			g.text("Key")
		case 3, 4:
			g.scalar("LastModified", genTimes, false)
		case 5, 6:
			g.text("ETag")
		case 7, 8:
			g.scalar("Size", genInts, false)
		case 9, 10:
			g.scalar("StorageClass", genClasses, true)
		case 11:
			g.scalar("ChecksumAlgorithm", genAlgorithms, true)
		case 12:
			g.scalar("ChecksumType", genValues{ok: []string{"FULL_OBJECT", "COMPOSITE"}, bad: genTexts.bad}, true)
		case 13:
			g.owner()
		case 14:
			g.restoreStatus()
		case 15:
			g.text("VersionId")
		case 16:
			g.scalar("IsLatest", genBools, false)
		default:
			g.unknown(0)
		}
	}
	g.space()
	g.close(n)
}

func (g *docGen) commonPrefix() {
	n := g.open("CommonPrefixes")
	for range g.r.IntN(3) {
		g.space()
		if g.pct(85) {
			g.text("Prefix")
		} else {
			g.unknown(0)
		}
	}
	g.close(n)
}

// genListDoc writes one document: a third of them plain listings, a third
// with a rare oddity, a third with many.
func genListDoc(r *rand.Rand, versions bool) []byte {
	g := &docGen{r: r, wild: r.IntN(3)}
	switch {
	case g.odd(10):
		g.b.WriteString(g.pick(`<?xml version="1.1"?>`, `<?xml version="1.0" encoding="ISO-8859-1"?>`, "\uFEFF", "<!-- c -->", `<?xml-stylesheet href="a"?>`,
			xmlDecl+xmlDecl, " "+xmlDecl, "x", `<?xml version="1.0" encoding="UTF-8"`, `<?xml encoding="UTF-8" encoding="UTF-8"?>`, `<!DOCTYPE x>`))
	case g.pct(70):
		g.b.WriteString(g.pick(xmlDecl, xmlDecl, xmlDecl+"\n", xmlDecl+"\n", `<?xml version='1.0' encoding='utf-8' standalone='yes'?>`+"\n", `<?xml version="1.0"?>`, "\n", "  "))
	}
	root := "ListBucketResult"
	if versions {
		root = "ListVersionsResult"
	}
	if g.pct(3) {
		root = g.pick("Error", "x", "Contents", "html")
	}
	if g.pct(1) {
		g.b.WriteString("<" + root + "/>")
		return g.b.Bytes()
	}
	g.b.WriteString("<" + root + g.pick(nsAttr, nsAttr, nsAttr, "", g.attrs()) + ">")
	for range g.r.IntN(14) {
		g.space()
		switch g.r.IntN(26) {
		case 0:
			g.text("Name")
		case 1:
			g.text("Prefix")
		case 2:
			g.scalar("KeyCount", genCounts, false)
		case 3:
			g.scalar("MaxKeys", genCounts, false)
		case 4:
			g.text("Delimiter")
		case 5:
			g.scalar("EncodingType", genEncodings, true)
		case 6:
			g.scalar("IsTruncated", genBools, false)
		case 7:
			g.text(g.pick("NextContinuationToken", "ContinuationToken", "StartAfter"))
		case 8:
			g.text(g.pick("KeyMarker", "VersionIdMarker", "NextKeyMarker", "NextVersionIdMarker"))
		case 9:
			g.unknown(0)
		case 10, 11:
			g.commonPrefix()
		case 12, 13:
			g.entry("DeleteMarker")
		case 14, 15, 16:
			g.entry("Version")
		default:
			g.entry("Contents")
		}
	}
	g.space()
	if !g.odd(3) {
		g.b.WriteString("</" + root + ">")
	}
	if g.pct(10) {
		// Nothing after the document element is read, whatever it is.
		g.b.WriteString(g.pick("\n", "trailing <<< &&&", "<", "<!-- c -->", "\x00", "<"+root+">"))
	}
	doc := g.b.Bytes()
	if len(doc) > 0 && g.odd(8) {
		if g.pct(50) {
			doc = doc[:g.r.IntN(len(doc))]
		} else {
			doc[g.r.IntN(len(doc))] = byte(g.r.IntN(256))
		}
	}
	return doc
}
