package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o444); err != nil {
		t.Fatal(err)
	}
}

func extract(t *testing.T, cache, escPathAtVer string) string {
	t.Helper()
	dir := filepath.Join(cache, filepath.FromSlash(escPathAtVer))
	write(t, filepath.Join(dir, "go.mod"), "module x\n")
	write(t, filepath.Join(dir, "sub", "a.go"), "package sub\n")
	os.Chmod(filepath.Join(dir, "sub"), 0o555)
	os.Chmod(dir, 0o555)
	return dir
}

func download(t *testing.T, cache, escPath, escVer string, exts ...string) {
	t.Helper()
	for _, ext := range exts {
		write(t, filepath.Join(cache, "cache", "download", filepath.FromSlash(escPath), "@v", escVer+ext), "x")
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func age(t *testing.T, cache string) {
	t.Helper()
	old := time.Now().Add(-48 * time.Hour)
	filepath.WalkDir(cache, func(p string, d os.DirEntry, err error) error {
		os.Chtimes(p, old, old)
		return nil
	})
}

func TestPrune(t *testing.T) {
	cache := t.TempDir()
	t.Cleanup(func() { removeReadOnlyTree(cache) })

	keepDir := extract(t, cache, "github.com/!foo/bar@v1.1.0")
	download(t, cache, "github.com/!foo/bar", "v1.1.0", ".zip", ".ziphash", ".mod", ".info")

	modOnlyDir := extract(t, cache, "github.com/!foo/bar@v1.0.0")
	download(t, cache, "github.com/!foo/bar", "v1.0.0", ".zip", ".ziphash", ".mod", ".info")

	goneDir := extract(t, cache, "example.com/old@v0.9.0")
	download(t, cache, "example.com/old", "v0.9.0", ".zip", ".ziphash", ".mod", ".info")

	toolchain := "golang.org/toolchain@v0.0.1-go1.26.1." + runtime.GOOS + "-" + runtime.GOARCH
	toolchainDir := extract(t, cache, toolchain)
	staleToolchainDir := extract(t, cache, "golang.org/toolchain@v0.0.1-go1.20.0."+runtime.GOOS+"-"+runtime.GOARCH)

	age(t, cache)
	freshDir := extract(t, cache, "example.com/fresh@v0.1.0")

	root := t.TempDir()
	write(t, filepath.Join(root, "app", "go.sum"),
		"github.com/Foo/bar v1.1.0 h1:abc=\n"+
			"github.com/Foo/bar v1.1.0/go.mod h1:abc=\n"+
			"github.com/Foo/bar v1.0.0/go.mod h1:abc=\n")
	write(t, filepath.Join(root, "app", "go.mod"), "module app\n\ngo 1.24\n\ntoolchain go1.26.1\n")
	write(t, filepath.Join(root, "node_modules", "dep", "go.sum"), "example.com/old v0.9.0 h1:abc=\n")

	c, err := openCache(cache)
	if err != nil {
		t.Fatal(err)
	}
	r, err := collectRefs([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range plan(c, r, 24*time.Hour, time.Now()) {
		if err := c.remove(v, r.goModOnly[v.mod]); err != nil {
			t.Fatal(err)
		}
	}

	dl := filepath.Join(cache, "cache", "download")
	checks := []struct {
		path string
		want bool
	}{
		{keepDir, true},
		{filepath.Join(dl, "github.com/!foo/bar/@v/v1.1.0.zip"), true},
		{modOnlyDir, false},
		{filepath.Join(dl, "github.com/!foo/bar/@v/v1.0.0.zip"), false},
		{filepath.Join(dl, "github.com/!foo/bar/@v/v1.0.0.mod"), true},
		{filepath.Join(dl, "github.com/!foo/bar/@v/v1.0.0.info"), true},
		{goneDir, false},
		{filepath.Join(dl, "example.com/old/@v/v0.9.0.zip"), false},
		{filepath.Join(dl, "example.com/old/@v/v0.9.0.mod"), false},
		{filepath.Join(cache, "example.com", "old@v0.9.0"), false},
		{toolchainDir, true},
		{staleToolchainDir, false},
		{freshDir, true},
	}
	for _, c := range checks {
		if got := exists(c.path); got != c.want {
			t.Errorf("%s exists=%v, want %v", c.path, got, c.want)
		}
	}
}

func TestScanSizes(t *testing.T) {
	cache := t.TempDir()
	t.Cleanup(func() { removeReadOnlyTree(cache) })
	extract(t, cache, "github.com/!foo/bar@v1.0.0")
	download(t, cache, "github.com/!foo/bar", "v1.0.0", ".zip")

	c, err := openCache(cache)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.versions) != 1 {
		t.Fatalf("got %d versions, want 1", len(c.versions))
	}
	for mv, v := range c.versions {
		if mv.Path != "github.com/Foo/bar" || mv.Version != "v1.0.0" {
			t.Errorf("unescaped to %v", mv)
		}
		if v.dirSize != int64(len("module x\n")+len("package sub\n")) || v.zipSize != 1 {
			t.Errorf("sizes dir=%d zip=%d", v.dirSize, v.zipSize)
		}
	}
}
