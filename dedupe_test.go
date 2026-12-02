//go:build darwin || linux

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDedupe(t *testing.T) {
	cache := newCache(t)
	shared := "package text // same in both versions\n"
	mtime := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, ver := range []string{"v0.23.0", "v0.24.0"} {
		dir := mkmod(t, cache, "golang.org/x/text@"+ver, map[string]string{
			"shared.go":  shared,
			"version.go": "package text // " + ver + "\n",
		})
		os.Chtimes(filepath.Join(dir, "shared.go"), mtime, mtime)
	}

	jobs := planClones(dupGroups(loadCache(cache)))
	if len(jobs) != 1 {
		t.Fatalf("planned %d clones, want 1", len(jobs))
	}
	if err := cloneOver(jobs[0].src, jobs[0].dst); err != nil {
		t.Skip("no clone support here:", err)
	}

	dst := jobs[0].dst.path
	if got, _ := os.ReadFile(dst); string(got) != shared {
		t.Errorf("content = %q", got)
	}
	info, _ := os.Stat(dst)
	if info.Mode().Perm() != 0o444 || !info.ModTime().Equal(mtime) {
		t.Errorf("mode %v mtime %v not preserved", info.Mode().Perm(), info.ModTime())
	}
	if dirInfo, _ := os.Stat(filepath.Dir(dst)); dirInfo.Mode().Perm() != 0o555 {
		t.Errorf("dir mode %v not restored", dirInfo.Mode().Perm())
	}
	if exists(filepath.Join(filepath.Dir(dst), ".modvac-tmp")) {
		t.Error("temp file left behind")
	}
	if again := planClones(dupGroups(loadCache(cache))); len(again) != 0 && privateSizeSupported(dst) {
		t.Errorf("re-run planned %d clones, want 0", len(again))
	}
}

func privateSizeSupported(path string) bool {
	_, ok := privateSize(path)
	return ok
}
