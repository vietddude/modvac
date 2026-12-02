//go:build darwin || linux

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDedupe(t *testing.T) {
	cache := newCache(t)
	probe := filepath.Join(cache, "probe")
	put(t, probe, "x")
	if err := cloneFile(probe, probe+".clone"); err != nil {
		if os.Getenv("MODVAC_REQUIRE_CLONE") != "" {
			t.Fatal("clone failed where it must work:", err)
		}
		t.Skip("no clone support here:", err)
	}
	os.Remove(probe)
	os.Remove(probe + ".clone")

	// Bigger than btrfs's 2 KB inline limit: inline data lives in metadata and can never be shared.
	shared := "package text\n" + strings.Repeat("// same in every version\n", 400)
	mtime := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	text := func(ver string) string {
		dir := mkmod(t, cache, "golang.org/x/text@"+ver, map[string]string{
			"shared.go":  shared,
			"version.go": "package text // " + ver + "\n",
		})
		os.Chtimes(filepath.Join(dir, "shared.go"), mtime, mtime)
		return dir
	}
	text("v0.23.0")
	v24 := text("v0.24.0")
	dirInfo, _ := os.Stat(v24)

	dedupe(cache, false, false, false)

	dst := filepath.Join(v24, "shared.go")
	if got, _ := os.ReadFile(dst); string(got) != shared {
		t.Errorf("content = %q", got)
	}
	info, _ := os.Stat(dst)
	if info.Mode().Perm() != 0o444 || !info.ModTime().Equal(mtime) {
		t.Errorf("file mode %v mtime %v not preserved", info.Mode().Perm(), info.ModTime())
	}
	if after, _ := os.Stat(v24); after.Mode().Perm() != 0o555 || !after.ModTime().Equal(dirInfo.ModTime()) {
		t.Errorf("dir mode %v mtime %v not restored", after.Mode().Perm(), after.ModTime())
	}
	if n, ok := privateSize(dst); ok && n != 0 {
		t.Errorf("v0.24.0 shared.go still has %d private bytes", n)
	}
	index, _ := os.ReadFile(filepath.Join(indexDir(cache), "index"))
	if strings.Count(string(index), "\n") != 3 {
		t.Errorf("index should hold 3 unique files:\n%s", index)
	}

	v25 := text("v0.25.0")
	dedupe(cache, false, false, true)
	if n, ok := privateSize(filepath.Join(v25, "shared.go")); ok && n != 0 {
		t.Errorf("-new did not clone v0.25.0 shared.go (%d private bytes)", n)
	}
	if _, ok := privateSize(filepath.Join(v25, "shared.go")); ok {
		if _, _, apparent, onDisk := measure(cache); onDisk >= apparent {
			t.Errorf("on disk %d should be below du's %d after dedupe", onDisk, apparent)
		}
	}
	if strings.Contains(strings.Join(versionDirs(cache), " "), "modvac") {
		t.Error("index dir listed as a module version")
	}
}
