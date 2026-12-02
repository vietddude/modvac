package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/mod/module"
)

func put(t *testing.T, path, content string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(content), 0o444); err != nil {
		t.Fatal(err)
	}
}

func mkmod(t *testing.T, cache, escPathAtVer string, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(cache, filepath.FromSlash(escPathAtVer))
	for name, content := range files {
		put(t, filepath.Join(dir, name), content)
	}
	os.Chmod(dir, 0o555)
	return dir
}

func download(t *testing.T, cache, escPath, escVer string) {
	t.Helper()
	for _, ext := range []string{".zip", ".ziphash", ".mod", ".info"} {
		put(t, filepath.Join(cache, "cache", "download", filepath.FromSlash(escPath), "@v", escVer+ext), "x")
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func newCache(t *testing.T) string {
	cache := t.TempDir()
	t.Cleanup(func() {
		filepath.WalkDir(cache, func(p string, d os.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				os.Chmod(p, 0o755)
			}
			return nil
		})
	})
	return cache
}

func TestPrune(t *testing.T) {
	cache := newCache(t)
	src := map[string]string{"go.mod": "module x\n", "sub/a.go": "package sub\n"}
	tc := "golang.org/toolchain@v0.0.1-go%s." + runtime.GOOS + "-" + runtime.GOARCH

	keep := mkmod(t, cache, "github.com/!foo/bar@v1.1.0", src)
	download(t, cache, "github.com/!foo/bar", "v1.1.0")
	modOnly := mkmod(t, cache, "github.com/!foo/bar@v1.0.0", src)
	download(t, cache, "github.com/!foo/bar", "v1.0.0")
	secret := mkmod(t, cache, "github.com/acme/secret@v1.0.0", src)
	gone := mkmod(t, cache, "example.com/old@v0.9.0", src)
	required := mkmod(t, cache, "example.com/new@v0.2.0", src)
	replaced := mkmod(t, cache, "example.com/fork@v1.0.1", src)
	workReplaced := mkmod(t, cache, "example.com/workfork@v2.0.0", src)
	futureReplaced := mkmod(t, cache, "example.com/futurefork@v3.0.0", src)
	futureRequired := mkmod(t, cache, "example.com/futuredep@v0.3.0", src)
	download(t, cache, "example.com/old", "v0.9.0")
	toolchain := mkmod(t, cache, fmt.Sprintf(tc, "1.26.1"), src)
	oldToolchain := mkmod(t, cache, fmt.Sprintf(tc, "1.20.0"), src)

	old := time.Now().Add(-48 * time.Hour)
	filepath.WalkDir(cache, func(p string, d os.DirEntry, err error) error {
		os.Chtimes(p, old, old)
		return nil
	})
	fresh := mkmod(t, cache, "example.com/fresh@v0.1.0", src)

	root := t.TempDir()
	put(t, filepath.Join(root, "app", "go.sum"), "github.com/Foo/bar v1.1.0 h1:x=\ngithub.com/Foo/bar v1.0.0/go.mod h1:x=\n")
	put(t, filepath.Join(root, "app", "go.mod"), "module app\n\ngo 1.24\n\ntoolchain go1.26.1\n\n"+
		"require (\n\texample.com/new v0.2.0\n)\n\nreplace example.com/up => example.com/fork v1.0.1\n")
	put(t, filepath.Join(root, "go.work"), "go 1.24\n\nuse ./app\n\nreplace example.com/lib => example.com/workfork v2.0.0\n")
	put(t, filepath.Join(root, "future", "go.mod"), "module future\n\ngo 1.24\n\nfrobnicate on\n\n"+
		"require example.com/futuredep v0.3.0\n\nreplace example.com/x => example.com/futurefork v3.0.0 // fork\n")
	put(t, filepath.Join(root, "node_modules", "dep", "go.sum"), "example.com/old v0.9.0 h1:x=\n")
	put(t, filepath.Join(cache, "example.com", "go.sum"), "example.com/old v0.9.0 h1:x=\n")

	c := loadCache(cache)
	v := c.vers[module.Version{Path: "github.com/Foo/bar", Version: "v1.1.0"}]
	if v == nil || v.size != 1 {
		t.Fatalf("v1.1.0 should load with its zip size only: %+v", v)
	}
	addDirSizes([]*version{v})
	addDirSizes([]*version{v})
	if v.size != int64(len("module x\npackage sub\n")+1) {
		t.Fatalf("v1.1.0 dir+zip size = %d", v.size)
	}
	u := findUsed([]string{root, cache}, []string{cache})
	public := func(path string) bool { return !strings.HasPrefix(path, "github.com/acme/") }
	unused, keptPrivate := findUnused(c, u, 24*time.Hour, public)
	if keptPrivate != 1 {
		t.Errorf("kept %d private versions, want 1", keptPrivate)
	}
	for _, v := range unused {
		if err := c.remove(v, u.keepMod[v.mod]); err != nil {
			t.Fatal(err)
		}
	}

	dl := filepath.Join(cache, "cache", "download")
	for path, want := range map[string]bool{
		keep: true,
		filepath.Join(dl, "github.com/!foo/bar/@v/v1.1.0.zip"): true,
		modOnly: false,
		filepath.Join(dl, "github.com/!foo/bar/@v/v1.0.0.zip"): false,
		filepath.Join(dl, "github.com/!foo/bar/@v/v1.0.0.mod"): true,
		gone: false,
		filepath.Join(dl, "example.com/old/@v/v0.9.0.mod"): false,
		filepath.Join(cache, "example.com", "old@v0.9.0"):  false,
		toolchain:      true,
		oldToolchain:   false,
		fresh:          true,
		secret:         true,
		required:       true,
		replaced:       true,
		workReplaced:   true,
		futureReplaced: true,
		futureRequired: true,
	} {
		if exists(path) != want {
			t.Errorf("%s exists=%v, want %v", path, !want, want)
		}
	}
}

func TestGoModCacheTrailingSlash(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOMODCACHE", dir+"/")
	if got := goModCache(); got != dir {
		t.Errorf("goModCache() = %q, want %q", got, dir)
	}
}

func TestToolDirsKeepProjectFolders(t *testing.T) {
	for _, d := range toolDirs {
		for _, project := range []string{".go", ".codex", ".cursor", ".claude", ".config", ".local", ".ghq", ".gvm"} {
			if d == project {
				t.Errorf("%s can hold Go projects and must not be skipped", d)
			}
		}
	}
}
