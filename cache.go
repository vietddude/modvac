package main

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
)

type version struct {
	mod     module.Version
	escPath string
	escVer  string
	dir     string
	size    int64
	zipSize int64
	mtime   time.Time
}

type cache struct {
	root string
	vers map[module.Version]*version
}

type used struct {
	keep    map[module.Version]bool
	keepMod map[module.Version]bool
	sums    int
}

func goEnv(key string) string {
	out, err := exec.Command("go", "env", key).Output()
	check(err)
	return strings.TrimSpace(string(out))
}

// Cleaned: a trailing slash would shift every path cut from it by one byte.
func goModCache() string { return filepath.Clean(goEnv("GOMODCACHE")) }

func indexDir(root string) string { return filepath.Join(root, "cache", "modvac") }

// After prune a module downloads again only through a real proxy, which keeps copies even of
// deleted repos; direct modules (GONOPROXY, GOPRIVATE) die with their repo.
func proxyFilter() func(path string) bool {
	noProxy := goEnv("GONOPROXY")
	hasProxy := false
	for _, p := range strings.FieldsFunc(goEnv("GOPROXY"), func(r rune) bool { return r == ',' || r == '|' }) {
		hasProxy = hasProxy || strings.HasPrefix(p, "https://") || strings.HasPrefix(p, "http://")
	}
	return func(path string) bool { return hasProxy && !module.MatchPrefixPatterns(noProxy, path) }
}

func versionDirs(root string) []string {
	var dirs []string
	skip := filepath.Join(root, "cache")
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() || p == root {
			return nil
		}
		if p == skip {
			return filepath.SkipDir
		}
		if strings.Contains(d.Name(), "@") {
			dirs = append(dirs, p)
			return filepath.SkipDir
		}
		return nil
	})
	return dirs
}

func loadCache(root string) *cache {
	c := &cache{root, map[module.Version]*version{}}

	for _, dir := range versionDirs(root) {
		rel := filepath.ToSlash(dir[len(root)+1:])
		i := strings.LastIndexByte(rel, '@')
		if v := c.add(rel[:i], rel[i+1:], dir); v != nil {
			v.dir = dir
		}
	}

	dl := filepath.Join(root, "cache", "download")
	filepath.WalkDir(dl, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".zip") || filepath.Base(filepath.Dir(p)) != "@v" {
			return nil
		}
		modDir := filepath.Dir(filepath.Dir(p))
		if modDir == dl {
			return nil
		}
		if v := c.add(filepath.ToSlash(modDir[len(dl)+1:]), strings.TrimSuffix(d.Name(), ".zip"), p); v != nil {
			if info, err := d.Info(); err == nil {
				v.zipSize = info.Size()
				v.size = info.Size()
			}
		}
		return nil
	})
	return c
}

func (c *cache) add(escPath, escVer, path string) *version {
	modPath, err1 := module.UnescapePath(escPath)
	ver, err2 := module.UnescapeVersion(escVer)
	if err1 != nil || err2 != nil {
		return nil
	}
	m := module.Version{Path: modPath, Version: ver}
	v := c.vers[m]
	if v == nil {
		v = &version{mod: m, escPath: escPath, escVer: escVer}
		c.vers[m] = v
	}
	if info, err := os.Stat(path); err == nil && info.ModTime().After(v.mtime) {
		v.mtime = info.ModTime()
	}
	return v
}

// Keeps .mod/.info when a go.sum still lists the version's go.mod: Go reads them during version resolution.
func (c *cache) remove(v *version, keepMod bool) error {
	if v.dir != "" {
		filepath.WalkDir(v.dir, func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				os.Chmod(p, 0o755)
			}
			return nil
		})
		if err := os.RemoveAll(v.dir); err != nil {
			return err
		}
		for d := filepath.Dir(v.dir); d != c.root && os.Remove(d) == nil; d = filepath.Dir(d) {
		}
	}
	base := filepath.Join(c.root, "cache", "download", filepath.FromSlash(v.escPath), "@v", v.escVer)
	exts := []string{".zip", ".ziphash", ".partial"}
	if !keepMod {
		exts = append(exts, ".mod", ".info", ".lock")
	}
	for _, ext := range exts {
		os.Remove(base + ext)
	}
	return nil
}

// skip holds absolute paths never searched, above all the module cache: every cached module has its own go.sum.
func findUsed(roots, skip []string) used {
	u := used{map[module.Version]bool{}, map[module.Version]bool{}, 0}
	skipped := map[string]bool{}
	for _, s := range skip {
		skipped[s] = true
	}
	for _, root := range roots {
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() && (skipped[p] || d.Name() == ".git" || d.Name() == "node_modules" || d.Name() == "Pods") {
				return filepath.SkipDir
			}
			switch d.Name() {
			case "go.sum", "go.work.sum":
				u.sums++
				u.readSum(p)
			case "go.mod", "go.work":
				u.readMod(p)
			}
			return nil
		})
	}
	return u
}

func (u *used) readSum(path string) {
	data, _ := os.ReadFile(path)
	for line := range strings.Lines(string(data)) {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		if ver, ok := strings.CutSuffix(f[1], "/go.mod"); ok {
			u.keepMod[module.Version{Path: f[0], Version: ver}] = true
		} else {
			u.keep[module.Version{Path: f[0], Version: f[1]}] = true
		}
	}
}

// go.mod requires count too: a fresh go get may not have reached go.sum through a build yet.
// replace, go and toolchain lines are read by hand, in go.mod and go.work alike: ParseLax drops them,
// and strict Parse fails on directives x/mod doesn't know yet.
func (u *used) readMod(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	if filepath.Base(path) == "go.mod" {
		if f, err := modfile.ParseLax(path, data, nil); err == nil {
			for _, r := range f.Require {
				u.keep[r.Mod] = true
			}
		}
	}
	for line := range strings.Lines(string(data)) {
		line, _, _ = strings.Cut(line, "//")
		if _, rhs, ok := strings.Cut(line, "=>"); ok {
			if f := strings.Fields(rhs); len(f) == 2 {
				u.keep[module.Version{Path: f[0], Version: f[1]}] = true
			}
			continue
		}
		f := strings.Fields(line)
		if len(f) == 2 && f[0] == "go" {
			u.keepToolchain("go" + goLineToolchain(f[1]))
		}
		if len(f) == 2 && f[0] == "toolchain" {
			u.keepToolchain(f[1])
		}
	}
}

// From Go 1.21 a go line naming only a language version, like "go 1.22", makes Go fetch that line's first
// release, go1.22.0: no toolchain is named go1.22 (golang.org/issue/62278).
func goLineToolchain(v string) string {
	major, minor, ok := strings.Cut(v, ".")
	n, err := strconv.Atoi(minor)
	if ok && major == "1" && err == nil && n >= 21 {
		return v + ".0"
	}
	return v
}

func (u *used) keepToolchain(name string) {
	ver := "v0.0.1-" + name + "." + runtime.GOOS + "-" + runtime.GOARCH
	u.keep[module.Version{Path: "golang.org/toolchain", Version: ver}] = true
}

// Sizing walks every file, so it runs only for the versions prune is about to report.
func addDirSizes(vs []*version) {
	parallel(len(vs), func(i int) {
		if vs[i].dir != "" {
			vs[i].size = vs[i].zipSize + dirSize(vs[i].dir)
		}
	})
}

func dirSize(dir string) int64 {
	var n int64
	filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n
}

func parallel(n int, fn func(int)) {
	var wg sync.WaitGroup
	next := make(chan int)
	for range runtime.NumCPU() {
		wg.Go(func() {
			for i := range next {
				fn(i)
			}
		})
	}
	for i := range n {
		next <- i
	}
	close(next)
	wg.Wait()
}
