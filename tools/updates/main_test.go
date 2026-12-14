package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DejavuMoe/Pail/internal/selfupdate"
	"github.com/DejavuMoe/Pail/internal/updatefmt"
)

func TestSigningKeyMustMatchPublicKey(t *testing.T) {
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := signingKey(base64.StdEncoding.EncodeToString(key)); err == nil {
		t.Fatal("accepted a key that is not the half of selfupdate.PublicKey")
	}
	if _, err := signingKey(""); err == nil {
		t.Fatal("accepted no key")
	}
}

// app writes an app of target with content that changes a little per version.
func app(t *testing.T, dir, target, version string, noise []byte) {
	t.Helper()
	files := map[string]string{"pail": string(noise[:32<<10]) + version, "pail-desktop": version + string(noise[32<<10:])}
	if strings.HasPrefix(target, "darwin-") {
		dir = filepath.Join(dir, "Pail.app", "Contents", "MacOS")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func archive(t *testing.T, dir, target string) []byte {
	t.Helper()
	entries := []string{"Pail.app"}
	if !strings.HasPrefix(target, "darwin-") {
		entries = []string{"pail", "pail-desktop"}
	}
	var b bytes.Buffer
	if err := updatefmt.WriteArchive(&b, dir, entries); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestSignVerifyMirror(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	pubKey := base64.StdEncoding.EncodeToString(pub)
	noise := make([]byte, 64<<10)
	rand.Read(noise)
	targets := []string{"linux-amd64", "darwin-arm64"}

	// What GitHub serves: by path, and the latest release under /latest/.
	served := map[string][]byte{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := served[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	}))
	defer srv.Close()
	releaseURL := func(v string) string { return srv.URL + "/v" + v + "/" }
	latest := srv.URL + "/latest/"
	sign1 := func(b []byte) string { s := sha256.Sum256(b); return updatefmt.Sign(key, s[:]) }

	// 0.6.9 and 0.6.8 are published; 0.6.8 is the previous of 0.6.9.
	for _, target := range targets {
		var prev []updatefmt.Archive
		for _, v := range []string{"0.6.8", "0.6.9"} {
			dir := t.TempDir()
			app(t, dir, target, v, noise)
			b := archive(t, dir, target)
			name := selfupdate.ArchiveName(v, target)
			served["/v"+v+"/"+name] = b
			m := updatefmt.Manifest{Version: v, URL: releaseURL(v) + name, Size: int64(len(b)), Signature: sign1(b), Previous: prev}
			mb, _ := json.Marshal(m)
			served["/latest/"+selfupdate.ManifestName(target)] = mb
			prev = []updatefmt.Archive{{Version: v, URL: m.URL, Size: m.Size, Signature: m.Signature}}
		}
	}

	// 0.7.0 is being released.
	dist := t.TempDir()
	for _, target := range targets {
		dir := t.TempDir()
		app(t, dir, target, "0.7.0", noise)
		if err := os.WriteFile(filepath.Join(dist, selfupdate.ArchiveName("0.7.0", target)), archive(t, dir, target), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := sign(dist, "0.7.0", targets, key, latest, releaseURL("0.7.0")); err != nil {
		t.Fatal(err)
	}
	if err := verify(dist, "0.7.0", targets, pubKey, releaseURL("0.7.0")); err != nil {
		t.Fatal(err)
	}
	for _, target := range targets {
		m, err := readManifest(filepath.Join(dist, selfupdate.ManifestName(target)))
		if err != nil {
			t.Fatal(err)
		}
		if len(m.Deltas) != 2 || m.Deltas[0].From != "0.6.9" || m.Deltas[1].From != "0.6.8" {
			t.Errorf("%s: deltas %+v", target, m.Deltas)
		}
		if len(m.Previous) != 2 || m.Previous[0].Version != "0.6.9" {
			t.Errorf("%s: previous %+v", target, m.Previous)
		}
	}
	// Another key's signature does not verify.
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	if err := verify(dist, "0.7.0", targets, base64.StdEncoding.EncodeToString(other), releaseURL("0.7.0")); err == nil {
		t.Error("verified with another key")
	}

	// Publish 0.7.0 with its user archives, then mirror it.
	var sums strings.Builder
	for _, target := range targets {
		// The archive of the target, and one of the other files of a release.
		names := []string{"Pail-v0.7.0-" + target + ".zip", "Pail-v0.7.0-" + target + "-setup.exe"}
		if strings.HasPrefix(target, "linux-") {
			names = []string{"Pail-v0.7.0-" + target + ".tar.gz", "Pail-v0.7.0-" + target + ".deb"}
		}
		for _, name := range names {
			body := []byte("user file " + name)
			served["/v0.7.0/"+name] = body
			fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256(body), name)
		}
	}
	served["/v0.7.0/SHA256SUMS"] = []byte(sums.String())
	entries, _ := os.ReadDir(dist)
	for _, e := range entries {
		b, _ := os.ReadFile(filepath.Join(dist, e.Name()))
		served["/v0.7.0/"+e.Name()] = b
	}
	out, cache := t.TempDir(), t.TempDir()
	for _, d := range []string{"v0.6.9", "v0.6.9.partial", "vendor"} {
		if err := os.MkdirAll(filepath.Join(cache, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(cache, "versions.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	for range 2 { // the second time from the cache
		if err := mirror("0.7.0", targets, releaseURL("0.7.0"), cache, out, "https://pail.download/update/", pubKey); err != nil {
			t.Fatal(err)
		}
	}
	for _, old := range []string{"v0.6.9", "v0.6.9.partial"} {
		if _, err := os.Stat(filepath.Join(cache, old)); err == nil {
			t.Errorf("the cache keeps an older release %s", old)
		}
	}
	for _, keep := range []string{"vendor", "versions.txt"} {
		if _, err := os.Stat(filepath.Join(cache, keep)); err != nil {
			t.Errorf("unrelated cache entry %s was deleted: %v", keep, err)
		}
	}
	for _, name := range []string{"download/SHA256SUMS", "download/Pail-v0.7.0-linux-amd64.tar.gz", "download/Pail-v0.7.0-linux-amd64.deb", "update/pail-update-0.7.0-darwin-arm64.tar.gz", "update/pail-update-0.6.8-to-0.7.0-linux-amd64.delta"} {
		if _, err := os.Stat(filepath.Join(out, name)); err != nil {
			t.Error(err)
		}
	}
	m, err := readManifest(filepath.Join(out, "update", selfupdate.ManifestName("linux-amd64")))
	if err != nil {
		t.Fatal(err)
	}
	if m.URL != "https://pail.download/update/pail-update-0.7.0-linux-amd64.tar.gz" || m.Deltas[0].URL != "https://pail.download/update/pail-update-0.6.9-to-0.7.0-linux-amd64.delta" {
		t.Errorf("mirror manifest URLs: %s, %s", m.URL, m.Deltas[0].URL)
	}

	// A file that does not match SHA256SUMS fails the mirror.
	served["/v0.7.0/Pail-v0.7.0-linux-amd64.deb"] = []byte("tampered")
	if err := mirror("0.7.0", targets, releaseURL("0.7.0"), t.TempDir(), t.TempDir(), "https://pail.download/update/", pubKey); err == nil {
		t.Error("mirrored a tampered archive")
	}
}

// inParallel returns the errors by index, whichever call finishes first.
func TestInParallelReturnsErrorsByIndex(t *testing.T) {
	const n = 8
	var running, peak atomic.Int32
	errs := inParallel(n, func(i int) error {
		now := running.Add(1)
		for {
			p := peak.Load()
			if now <= p || peak.CompareAndSwap(p, now) {
				break
			}
		}
		// The first calls take the longest, so they finish last.
		time.Sleep(time.Duration(n-i) * 15 * time.Millisecond)
		running.Add(-1)
		if i%3 == 0 {
			return fmt.Errorf("call %d", i)
		}
		return nil
	})
	if len(errs) != n {
		t.Fatalf("%d errors, want %d", len(errs), n)
	}
	for i, err := range errs {
		if want := i%3 == 0; (err != nil) != want || want && err.Error() != fmt.Sprintf("call %d", i) {
			t.Errorf("errs[%d] = %v", i, err)
		}
	}
	if peak.Load() < 2 {
		t.Errorf("the calls ran %d at a time, want them together", peak.Load())
	}
}

// The deltas are made at the same time, but the manifests list them, and the
// files are, as one at a time would make them: the newest base first.
func TestSignIsDeterministicUnderConcurrentDeltas(t *testing.T) {
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	noise := make([]byte, 64<<10)
	rand.Read(noise)
	targets := []string{"windows-amd64", "linux-arm64", "darwin-arm64", "linux-amd64"}
	versions := []string{"0.6.6", "0.6.7", "0.6.8", "0.6.9"}

	served := map[string][]byte{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := served[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	}))
	defer srv.Close()
	release := func(v string) string { return srv.URL + "/v" + v + "/" }
	for _, target := range targets {
		var previous []updatefmt.Archive
		for _, v := range versions {
			dir := t.TempDir()
			app(t, dir, target, v, noise)
			b := archive(t, dir, target)
			name := selfupdate.ArchiveName(v, target)
			served["/v"+v+"/"+name] = b
			sum := sha256.Sum256(b)
			a := updatefmt.Archive{Version: v, URL: release(v) + name, Size: int64(len(b)), Signature: updatefmt.Sign(key, sum[:])}
			m := updatefmt.Manifest{Version: v, URL: a.URL, Size: a.Size, Signature: a.Signature, Previous: slices.Clone(previous)}
			mb, _ := json.Marshal(m)
			served["/latest/"+selfupdate.ManifestName(target)] = mb
			previous = append([]updatefmt.Archive{a}, previous...)
			previous = previous[:min(len(previous), maxDeltas-1)]
		}
	}
	dist := t.TempDir()
	for _, target := range targets {
		dir := t.TempDir()
		app(t, dir, target, "0.7.0", noise)
		if err := os.WriteFile(filepath.Join(dist, selfupdate.ArchiveName("0.7.0", target)), archive(t, dir, target), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// What a run wrote: every manifest, and the delta files with their hashes.
	run := func() map[string]string {
		t.Helper()
		if err := sign(dist, "0.7.0", targets, key, srv.URL+"/latest/", release("0.7.0")); err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, target := range targets {
			m, err := readManifest(filepath.Join(dist, selfupdate.ManifestName(target)))
			if err != nil {
				t.Fatal(err)
			}
			m.Date = ""
			var from []string
			for _, d := range m.Deltas {
				from = append(from, d.From)
			}
			if want := []string{"0.6.9", "0.6.8", "0.6.7"}; !slices.Equal(from, want) {
				t.Errorf("%s: deltas from %v, want %v", target, from, want)
			}
			b, _ := json.Marshal(m)
			got[target] = string(b)
			for _, d := range m.Deltas {
				_, sum, err := hashFile(filepath.Join(dist, selfupdate.DeltaName(d.From, "0.7.0", target)))
				if err != nil {
					t.Fatal(err)
				}
				got[target+" "+d.From] = fmt.Sprintf("%x", sum)
			}
		}
		return got
	}
	first := run()
	for range 2 {
		if again := run(); !maps.Equal(first, again) {
			t.Fatalf("signing again gave other files:\n%v\n%v", first, again)
		}
	}
	pubKey := base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey))
	if err := verify(dist, "0.7.0", targets, pubKey, release("0.7.0")); err != nil {
		t.Fatal(err)
	}
}
