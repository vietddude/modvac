//go:build darwin || linux

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDedupe(t *testing.T) {
	cache := t.TempDir()
	t.Cleanup(func() { removeReadOnlyTree(cache) })

	shared := "package text // identical in both versions\n"
	oldMtime := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, ver := range []string{"v0.23.0", "v0.24.0"} {
		dir := filepath.Join(cache, "golang.org", "x", "text@"+ver)
		write(t, filepath.Join(dir, "shared.go"), shared)
		write(t, filepath.Join(dir, "version.go"), "package text // "+ver+"\n")
		os.Chtimes(filepath.Join(dir, "shared.go"), oldMtime, oldMtime)
		os.Chmod(dir, 0o555)
	}

	c, err := openCache(cache)
	if err != nil {
		t.Fatal(err)
	}
	jobs, files, _ := planClones(findDuplicates(c))
	if files != 1 {
		t.Fatalf("planned %d clones, want 1", files)
	}

	dst := filepath.Join(cache, "golang.org", "x", "text@v0.24.0", "shared.go")
	for dir, js := range jobs {
		if _, err := cloneInto(dir, js); err != nil {
			if isCloneUnsupported(err) {
				t.Skipf("filesystem has no clone support: %v", err)
			}
			t.Fatal(err)
		}
	}

	got, err := os.ReadFile(dst)
	if err != nil || string(got) != shared {
		t.Fatalf("content after clone = %q, %v", got, err)
	}
	info, _ := os.Stat(dst)
	if info.Mode().Perm() != 0o444 {
		t.Errorf("file mode = %v, want 0444", info.Mode().Perm())
	}
	if !info.ModTime().Equal(oldMtime) {
		t.Errorf("mtime = %v, want %v", info.ModTime(), oldMtime)
	}
	dirInfo, _ := os.Stat(filepath.Dir(dst))
	if dirInfo.Mode().Perm() != 0o555 {
		t.Errorf("dir mode = %v, want 0555 restored", dirInfo.Mode().Perm())
	}
	leftovers, _ := filepath.Glob(filepath.Join(filepath.Dir(dst), ".modvac-*"))
	if len(leftovers) > 0 {
		t.Errorf("temp files left behind: %v", leftovers)
	}
	if v, _ := os.ReadFile(filepath.Join(cache, "golang.org", "x", "text@v0.24.0", "version.go")); string(v) != "package text // v0.24.0\n" {
		t.Errorf("unique file changed: %q", v)
	}
}
