package app

import (
	"context"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestPackageDependencyBoundaries enforces the unidirectional package graph:
//
//	cmd/* -> internal/app -> internal/{storage,cloud,rules,safepath,trash}
//
// UI and CLI packages never talk to the S3 SDK or storage layer directly, and
// leaf internal packages never import internal/app or cmd/*.
func TestPackageDependencyBoundaries(t *testing.T) {
	t.Parallel()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	const modPrefix = "github.com/DejavuMoe/Pail/"
	fset := token.NewFileSet()

	checkPkg := func(dir string, imports []string, file string) {
		switch {
		case dir == "cmd/pail" || dir == "cmd/pail-desktop" || strings.HasPrefix(dir, "cmd/"):
			for _, imp := range imports {
				if strings.HasPrefix(imp, "github.com/aws/") {
					t.Errorf("%s imports AWS SDK directly (%s); go through internal/app", file, imp)
				}
				switch strings.TrimPrefix(imp, modPrefix) {
				case "internal/storage", "internal/safepath", "internal/trash", "internal/updatefmt", "internal/s3test":
					t.Errorf("%s imports %s directly; go through internal/app", file, imp)
				}
			}
		case dir == "internal/app":
			for _, imp := range imports {
				rel := strings.TrimPrefix(imp, modPrefix)
				if strings.HasPrefix(rel, "cmd/") || rel == "internal/updatefmt" || rel == "internal/demo" || rel == "internal/s3test" {
					t.Errorf("%s imports forbidden package %s", file, imp)
				}
			}
		case dir == "internal/storage" || dir == "internal/cloud" || dir == "internal/rules" ||
			strings.HasPrefix(dir, "internal/rules/") || dir == "internal/safepath" ||
			dir == "internal/trash" || dir == "internal/buildstamp" ||
			dir == "internal/updatefmt" || dir == "internal/selfupdate":
			for _, imp := range imports {
				rel := strings.TrimPrefix(imp, modPrefix)
				if rel == "internal/app" || strings.HasPrefix(rel, "cmd/") {
					t.Errorf("leaf package file %s imports %s", file, imp)
				}
			}
		}
	}

	for _, top := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
				return nil
			}
			f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			relFile, _ := filepath.Rel(root, path)
			relFile = filepath.ToSlash(relFile)
			relDir := filepath.ToSlash(filepath.Dir(relFile))
			var imports []string
			for _, spec := range f.Imports {
				p, err := strconv.Unquote(spec.Path.Value)
				if err == nil {
					imports = append(imports, p)
				}
			}
			checkPkg(relDir, imports, relFile)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// TestPublishedUserDataFormats locks down persisted user-facing format
// identifiers, metadata keys, keyring service name, default config directory,
// and setup-link scheme so compatibility is verified mechanically.
func TestPublishedUserDataFormats(t *testing.T) {
	t.Cleanup(func() {
		if t.Failed() {
			t.Log("these names are in users' config directories, keychains and object metadata: a change must keep reading the old name, write the new one, and never delete user data")
		}
	})
	if keyringService != "Pail" {
		t.Errorf("keyringService = %q, want %q", keyringService, "Pail")
	}
	if configDirName != "Pail" {
		t.Errorf("configDirName = %q, want %q", configDirName, "Pail")
	}
	if vaultFormat != "pail-vault" {
		t.Errorf("vaultFormat = %q, want %q", vaultFormat, "pail-vault")
	}
	if mtimeMetaKey != "pail-mtime" {
		t.Errorf("mtimeMetaKey = %q, want %q", mtimeMetaKey, "pail-mtime")
	}
	if compressionMetaKey != "pail-compression" {
		t.Errorf("compressionMetaKey = %q, want %q", compressionMetaKey, "pail-compression")
	}
	if syMetaSize != "pail-size" || syMetaSHA != "pail-sha256" || syMetaBodySHA != "pail-body-sha256" {
		t.Errorf("sync metadata keys = (%q, %q, %q)", syMetaSize, syMetaSHA, syMetaBodySHA)
	}

	link := SetupLink{Name: "Prod", Provider: ProviderAWS}.URL()
	if !strings.HasPrefix(link, "pail://account?") || (!strings.Contains(link, "?v=1&") && !strings.Contains(link, "&v=1")) {
		t.Errorf("SetupLink URL = %q, want scheme pail://account? with v=1", link)
	}

	tmpBase := t.TempDir()
	origDir := userConfigDir
	userConfigDir = func() (string, error) { return tmpBase, nil }
	t.Cleanup(func() { userConfigDir = origDir })

	svc, err := New(Options{Keyring: NewMemoryKeyring()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Shutdown(context.Background()) })

	wantDir := filepath.Join(tmpBase, "Pail")
	if svc.dir != wantDir {
		t.Errorf("default config dir = %q, want %q", svc.dir, wantDir)
	}
}
