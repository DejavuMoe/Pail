// Command site builds the static website https://pail.download from site/:
// one page per language rendered from site/templates with site/locales,
// fingerprinted static files, a 404 page, robots.txt and sitemap.xml.
//
//	go run ./tools/site -out build/site -version 0.8.0 [-mirror-url ""]
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html"
	"html/template"
	"image/jpeg"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/image/webp"
)

const githubURL = "https://github.com/DejavuMoe/Pail"

// defaultMirrorURL is the download mirror: the site build (tools/updates
// mirror) puts the files of the latest stable release there under their GitHub
// names, so the pages offer it next to GitHub for the version they are built
// for.
const defaultMirrorURL = "https://pail.download/download/"

var versionRE = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(-(0|[1-9]\d*|\d*[A-Za-z-][0-9A-Za-z-]*)(\.(0|[1-9]\d*|\d*[A-Za-z-][0-9A-Za-z-]*))*)?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`)

type language struct {
	Code     string // data-lang value and the stored choice in localStorage
	HTMLLang string // BCP 47 tag for lang and hreflang
	File     string // file under site/locales
	Path     string // URL path of the page
}

var languages = []language{
	{Code: "en", HTMLLang: "en", File: "en.json", Path: "/"},
	{Code: "zh", HTMLLang: "zh-Hans", File: "zh-Hans.json", Path: "/zh/"},
}

// runtimeKeys are the strings the page scripts set at runtime (download
// button, download source note, code copy button, search palette). They are
// embedded in every page as JSON.
var columnsRE = regexp.MustCompile(` {2,}`)

var placeholderRE = regexp.MustCompile(`\{[a-z]+\}`)

var runtimeKeys = []string{"heroDownloadFor", "sourceGithubNote", "sourceMirrorNote", "copyCode", "copiedCode", "searchEmpty", "searchPageHit"}

// asset is a file served from /assets/ under a content-hashed name.
type asset struct {
	name string // name used by templates
	src  string // path relative to the repository root
	svg  bool   // strip XML comments before publishing
	jpeg bool   // re-encode a WebP source as JPEG (social cards: not every platform reads WebP)
}

var assets = []asset{
	{name: "site.css", src: "site/static/site.css"},
	{name: "docs.css", src: "site/static/docs.css"},
	{name: "site.js", src: "site/static/site.js"},
	{name: "home.js", src: "site/static/home.js"},
	{name: "pail-icon.svg", src: "assets/brand/pail-icon.svg", svg: true},
	{name: "main-light-en.webp", src: "docs/images/main-light-en.webp"},
	{name: "main-light-zh.webp", src: "docs/images/main-light-zh.webp"},
	{name: "main-dark-en.webp", src: "docs/images/main-dark-en.webp"},
	{name: "main-dark-zh.webp", src: "docs/images/main-dark-zh.webp"},
	{name: "social.jpg", src: "docs/images/social.webp", jpeg: true},
	{name: "apple-touch-icon.png", src: "assets/brand/generated/pail-256.png"},
}

// outputs are the top-level entries a site build (including the release mirror
// written by tools/updates under download/ and update/) writes. An existing
// -out directory is replaced only when it holds nothing else.
var outputs = append([]string{"index.html", "zh", "404.html", "assets", "robots.txt", "sitemap.xml", indexNowKey + ".txt", "download", "update"}, docOutputs...)

// indexNowKey identifies the site to IndexNow (Bing, Yandex, Seznam, Naver):
// the build publishes it as /<key>.txt and scripts/indexnow-site.sh submits
// the sitemap's URLs with it after a deployment. It is public by design.
const indexNowKey = "183862db66fbee2cc093276138a015d0"

type config struct {
	root      string // repository root
	out       string
	version   string
	baseURL   string // scheme and host, no trailing slash
	mirrorURL string // download mirror directory holding the release files; empty: GitHub only
}

func main() {
	var c config
	flag.StringVar(&c.out, "out", "", "output directory (created; a previous build there is replaced)")
	flag.StringVar(&c.version, "version", "", "release version the download links point to, e.g. 0.8.0")
	flag.StringVar(&c.root, "root", "", "repository root (default: found from the working directory)")
	flag.StringVar(&c.baseURL, "base-url", "https://pail.download", "public origin for canonical links and the sitemap")
	flag.StringVar(&c.mirrorURL, "mirror-url", defaultMirrorURL, "download mirror directory holding the files of the release; empty links to GitHub only")
	flag.Parse()
	if c.root == "" {
		root, err := findRoot()
		if err != nil {
			fail(err)
		}
		c.root = root
	}
	if err := build(c); err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "site:", err)
	os.Exit(1)
}

var moduleRE = regexp.MustCompile(`(?m)^module github\.com/DejavuMoe/Pail\r?$`)

// findRoot walks up from the working directory to this module's go.mod.
func findRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err == nil && moduleRE.Match(b) {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("repository root not found; pass -root")
		}
		dir = parent
	}
}

// hasInstallers reports whether the release of a version has the Windows
// installers, the macOS disk images and the Linux packages, which 0.8.0 was
// the first to have. The pages of an older release offer its archives only.
func hasInstallers(version string) bool {
	m := versionRE.FindStringSubmatch(version)
	if m == nil {
		return false
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	return major > 0 || minor >= 8
}

// altGroup is the other files of a system in one format, one for each
// architecture.
type altGroup struct {
	Label string
	Files []altFile
}

type altFile struct{ Target, Name string }

// altFiles reads the other files of a system from its catalog text: groups
// separated by "|", each "label~file~name~file~name".
func altFiles(s string) ([]altGroup, error) {
	var groups []altGroup
	for _, g := range strings.Split(s, "|") {
		parts := strings.Split(g, "~")
		if len(parts) < 3 || len(parts)%2 != 1 {
			return nil, fmt.Errorf("%q is not label~file~name…", g)
		}
		group := altGroup{Label: parts[0]}
		for i := 1; i < len(parts); i += 2 {
			group.Files = append(group.Files, altFile{parts[i], parts[i+1]})
		}
		groups = append(groups, group)
	}
	return groups, nil
}

func build(c config) error {
	if c.out == "" {
		return errors.New("-out is required")
	}
	if !versionRE.MatchString(c.version) {
		return fmt.Errorf("-version %q is not x.y.z or x.y.z-suffix", c.version)
	}
	u, err := url.Parse(c.baseURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("-base-url %q must be an https origin", c.baseURL)
	}
	c.baseURL = "https://" + u.Host
	mirrorBase, mirrorLabel := "", ""
	if c.mirrorURL != "" {
		m, err := url.Parse(c.mirrorURL)
		if err != nil || m.Scheme != "https" || m.Host == "" || m.RawQuery != "" || m.Fragment != "" {
			return fmt.Errorf("-mirror-url %q must be an https URL without query or fragment", c.mirrorURL)
		}
		mirrorLabel = m.Host + strings.TrimRight(m.Path, "/")
		mirrorBase = "https://" + mirrorLabel + "/"
	}

	locales, err := loadLocales(c.root)
	if err != nil {
		return err
	}
	released, err := releaseDate(c.root, c.version)
	if err != nil {
		return err
	}
	if err := prepareOut(c.out); err != nil {
		return err
	}
	paths, err := writeAssets(c)
	if err != nil {
		return err
	}

	docs, err := buildDocSet(c.root, locales)
	if err != nil {
		return err
	}
	for _, lang := range languages {
		idx, err := searchIndex(docs, lang, locales)
		if err != nil {
			return err
		}
		if err := writeGenerated(c, paths, "search-"+lang.Code+".json", idx); err != nil {
			return err
		}
	}

	release := githubURL + "/releases/download/v" + c.version
	funcs := template.FuncMap{
		"absoluteAsset": func(name string) (string, error) {
			p, ok := paths[name]
			if !ok {
				return "", fmt.Errorf("unknown asset %q", name)
			}
			return c.baseURL + p, nil
		},
		"asset": func(name string) (string, error) {
			p, ok := paths[name]
			if !ok {
				return "", fmt.Errorf("unknown asset %q", name)
			}
			return p, nil
		},
		"archive": func(target string) string {
			return "Pail-v" + c.version + "-" + target
		},
		"download": func(target string) string {
			return release + "/Pail-v" + c.version + "-" + target
		},
		"termLine": termLine,
		"tl":       func(lang, key string) (string, error) { return lookup(locales, lang, key) },
		// t is bound to the page's language before each render.
		"t":         func(string) (string, error) { return "", errors.New("t used outside a page") },
		"split":     func(s string) []string { return strings.Split(s, "|") },
		"hasPrefix": strings.HasPrefix,
		"altFiles":  altFiles,
		// split2 splits "name~value" into its two parts.
		"split2": func(s string) ([]string, error) {
			a, b, ok := strings.Cut(s, "~")
			if !ok {
				return nil, fmt.Errorf("%q is not name~value", s)
			}
			return []string{a, b}, nil
		},
		// cols splits a line of CLI output into its columns, which are
		// separated by two or more spaces.
		"cols":    func(s string) []string { return columnsRE.Split(strings.TrimSpace(s), -1) },
		"unparen": func(s string) string { return strings.TrimSuffix(strings.TrimPrefix(s, "("), ")") },
		// pick finds key in a "key~value|key~value" list.
		"pick": func(list, key string) (string, error) {
			for _, kv := range strings.Split(list, "|") {
				if k, v, ok := strings.Cut(kv, "~"); ok && k == key {
					return v, nil
				}
			}
			return "", fmt.Errorf("%q not in %q", key, list)
		},
		"split3": func(s string) ([]string, error) {
			p := strings.Split(s, "~")
			if len(p) != 3 {
				return nil, fmt.Errorf("%q is not id~name~value", s)
			}
			return p, nil
		},
		// fill puts a value into the one {placeholder} of a locale string.
		"fill": func(format, value string) (string, error) {
			if !placeholderRE.MatchString(format) {
				return "", fmt.Errorf("%q has no {placeholder}", format)
			}
			return placeholderRE.ReplaceAllLiteralString(format, value), nil
		},
		// appSize writes a size from pail's output the way the desktop app
		// labels it: the same binary steps, named KB, MB and GB.
		"appSize": func(s string) string {
			return strings.NewReplacer("KiB", "KB", "MiB", "MB", "GiB", "GB").Replace(s)
		},
	}

	cli, err := loadCLIDemo(c.root)
	if err != nil {
		return err
	}
	funcs["example"] = func(id string) (cliExample, error) {
		for _, e := range cli.Examples {
			if e.ID == id {
				return e, nil
			}
		}
		return cliExample{}, fmt.Errorf("no recorded CLI example %q", id)
	}
	cliJSON, err := json.Marshal(cli) // escapes <, > and & for use inside <script>
	if err != nil {
		return err
	}

	// common is the data every page of a language gets.
	common := func(lang language) map[string]any {
		other := languages[0]
		if lang.Code == other.Code {
			other = languages[1]
		}
		runtime := map[string]string{}
		for _, k := range runtimeKeys {
			runtime[k] = locales[lang.Code][k]
		}
		js, _ := json.Marshal(runtime) // escapes <, > and & for use inside <script>
		return map[string]any{
			"Lang":          lang.Code,
			"HTMLLang":      lang.HTMLLang,
			"OtherLang":     other.Code,
			"OtherHTMLLang": other.HTMLLang,
			"PathZh":        languages[1].Path,
			"Links":         linksFor(lang),
			"Version":       c.version,
			"GitHub":        githubURL,
			"Runtime":       template.JS(js),
			"SearchIndex":   paths["search-"+lang.Code+".json"],
		}
	}

	pageTmpl, err := parseTemplates(c.root, funcs, "index.html.tmpl", "social.html.tmpl", "chrome.html.tmpl", "panes.html.tmpl")
	if err != nil {
		return err
	}
	for i, lang := range languages {
		other := languages[1-i]
		// The first pages of the guide, in reading order, with the title and
		// opening paragraph of each.
		var learn []learnItem
		for _, key := range learnPages {
			d := docs[key][lang.Code]
			learn = append(learn, learnItem{URL: docURL(docPageByKey(key), lang), Title: d.Title, Lede: d.Lede})
		}
		ld, err := appStructuredData(c.baseURL, lang, locales[lang.Code]["metaDescription"], c.version, released,
			c.baseURL+paths["main-light-"+lang.Code+".webp"], c.baseURL+paths["social.jpg"])
		if err != nil {
			return err
		}
		data := common(lang)
		for k, v := range map[string]any{
			"OtherPath":      other.Path,
			"Canonical":      c.baseURL + lang.Path,
			"SocialTitle":    locales[lang.Code]["metaTitle"],
			"Description":    locales[lang.Code]["metaDescription"],
			"URLEn":          c.baseURL + languages[0].Path,
			"URLZh":          c.baseURL + languages[1].Path,
			"ReleaseBase":    release,
			"Released":       released,
			"ReleasedText":   releasedText(locales[lang.Code]["releasedOn"], released),
			"MirrorBase":     mirrorBase,
			"MirrorLabel":    mirrorLabel,
			"Installers":     hasInstallers(c.version),
			"CLI":            cli,
			"CLIJSON":        template.JS(cliJSON),
			"StructuredData": ld,
			"MoreLinks":      moreLinksFor(lang),
			"Learn":          learn,
		} {
			data[k] = v
		}
		t, err := pageTmpl.Clone()
		if err != nil {
			return err
		}
		code := lang.Code
		t.Funcs(template.FuncMap{"t": func(key string) (string, error) { return lookup(locales, code, key) }})
		if err := render(t, data, filepath.Join(c.out, filepath.FromSlash(strings.TrimPrefix(lang.Path, "/")), "index.html")); err != nil {
			return fmt.Errorf("%s page: %w", lang.Code, err)
		}
	}

	if err := renderDocs(c, docs, locales, funcs, common); err != nil {
		return err
	}

	notFound, err := parseTemplates(c.root, funcs, "404.html.tmpl")
	if err != nil {
		return err
	}
	if err := render(notFound, nil, filepath.Join(c.out, "404.html")); err != nil {
		return fmt.Errorf("404 page: %w", err)
	}

	robots := "User-agent: *\nAllow: /\n\nSitemap: " + c.baseURL + "/sitemap.xml\n"
	if err := os.WriteFile(filepath.Join(c.out, "robots.txt"), []byte(robots), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(c.out, indexNowKey+".txt"), []byte(indexNowKey), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(c.out, "sitemap.xml"), sitemap(c.baseURL), 0o644)
}

func lookup(locales map[string]map[string]string, lang, key string) (string, error) {
	s, ok := locales[lang][key]
	if !ok {
		return "", fmt.Errorf("locale %s has no key %q", lang, key)
	}
	return s, nil
}

// loadLocales reads every language and checks that their key sets match and
// that no string is empty.
func loadLocales(root string) (map[string]map[string]string, error) {
	out := map[string]map[string]string{}
	var first []string
	for _, lang := range languages {
		p := filepath.Join(root, "site", "locales", lang.File)
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		m := map[string]string{}
		if err := json.Unmarshal(b, &m); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		var keys []string
		for k, v := range m {
			if strings.TrimSpace(v) == "" {
				return nil, fmt.Errorf("%s: %q is empty", p, k)
			}
			keys = append(keys, k)
		}
		slices.Sort(keys)
		if first == nil {
			first = keys
		} else if !slices.Equal(first, keys) {
			return nil, fmt.Errorf("%s: keys differ from %s", lang.File, languages[0].File)
		}
		for _, k := range runtimeKeys {
			if _, ok := m[k]; !ok {
				return nil, fmt.Errorf("%s: missing runtime key %q", p, k)
			}
		}
		out[lang.Code] = m
	}
	return out, nil
}

// parseTemplates parses site/templates files; the first one is the page.
func parseTemplates(root string, funcs template.FuncMap, names ...string) (*template.Template, error) {
	files := make([]string, len(names))
	for i, n := range names {
		files[i] = filepath.Join(root, "site", "templates", n)
	}
	return template.New(names[0]).Funcs(funcs).ParseFiles(files...)
}

// releaseDate reads the date of a version from CHANGELOG.md
// ("## [x.y.z] - YYYY-MM-DD"), so builds are reproducible. A version without
// a dated section (a local preview of an unreleased version) has no date.
func releaseDate(root, version string) (string, error) {
	b, err := os.ReadFile(filepath.Join(root, "CHANGELOG.md"))
	if err != nil {
		return "", err
	}
	re := regexp.MustCompile(`(?m)^## \[` + regexp.QuoteMeta(version) + `\] - (\d{4}-\d{2}-\d{2})\r?$`)
	if m := re.FindSubmatch(b); m != nil {
		return string(m[1]), nil
	}
	return "", nil
}

func releasedText(format, date string) string {
	if date == "" {
		return ""
	}
	return strings.ReplaceAll(format, "{date}", date)
}

// prepareOut creates the output directory, or empties one that holds only a
// previous build, so a mistyped -out never deletes unrelated files.
func prepareOut(out string) error {
	entries, err := os.ReadDir(out)
	if errors.Is(err, os.ErrNotExist) {
		return os.MkdirAll(out, 0o755)
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !slices.Contains(outputs, e.Name()) {
			return fmt.Errorf("%s holds %q, which is not from a site build; choose an empty directory", out, e.Name())
		}
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(out, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

var svgCommentRE = regexp.MustCompile(`(?s)[ \t]*<!--.*?-->\r?\n?`)

// writeAssets copies each asset to assets/<stem>.<hash>.<ext> and returns the
// URL path for each name.
func writeAssets(c config) (map[string]string, error) {
	dir := filepath.Join(c.out, "assets")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	paths := map[string]string{}
	for _, a := range assets {
		b, err := os.ReadFile(filepath.Join(c.root, filepath.FromSlash(a.src)))
		if err != nil {
			return nil, err
		}
		if a.svg {
			b = svgCommentRE.ReplaceAll(b, nil)
		}
		if a.jpeg {
			img, err := webp.Decode(bytes.NewReader(b))
			if err != nil {
				return nil, fmt.Errorf("%s: %w", a.src, err)
			}
			var buf bytes.Buffer
			if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 88}); err != nil {
				return nil, err
			}
			b = buf.Bytes()
		}
		sum := sha256.Sum256(b)
		ext := path.Ext(a.name)
		name := strings.TrimSuffix(a.name, ext) + "." + hex.EncodeToString(sum[:5]) + ext
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			return nil, err
		}
		paths[a.name] = "/assets/" + name
	}
	return paths, nil
}

// writeGenerated publishes bytes the build made (not a repository file) under
// /assets/ with a content hash, like writeAssets.
func writeGenerated(c config, paths map[string]string, name string, b []byte) error {
	sum := sha256.Sum256(b)
	ext := path.Ext(name)
	file := strings.TrimSuffix(name, ext) + "." + hex.EncodeToString(sum[:5]) + ext
	if err := os.WriteFile(filepath.Join(c.out, "assets", file), b, 0o644); err != nil {
		return err
	}
	paths[name] = "/assets/" + file
	return nil
}

func render(t *template.Template, data any, dst string) error {
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return os.WriteFile(dst, buf.Bytes(), 0o644)
}

func sitemap(base string) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9" xmlns:xhtml="http://www.w3.org/1999/xhtml">` + "\n")
	entry := func(path func(language) string) {
		for _, lang := range languages {
			fmt.Fprintf(&b, "  <url>\n    <loc>%s</loc>\n", html.EscapeString(base+path(lang)))
			for _, alt := range languages {
				fmt.Fprintf(&b, "    <xhtml:link rel=\"alternate\" hreflang=\"%s\" href=\"%s\"/>\n", alt.HTMLLang, html.EscapeString(base+path(alt)))
			}
			fmt.Fprintf(&b, "    <xhtml:link rel=\"alternate\" hreflang=\"x-default\" href=\"%s\"/>\n", html.EscapeString(base+path(languages[0])))
			b.WriteString("  </url>\n")
		}
	}
	entry(func(l language) string { return l.Path })
	for _, p := range docPages {
		entry(func(l language) string { return docURL(p, l) })
	}
	b.WriteString("</urlset>\n")
	return []byte(b.String())
}
