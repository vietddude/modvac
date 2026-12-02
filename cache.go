package main

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"golang.org/x/mod/module"
)

type version struct {
	mod     module.Version
	escPath string
	escVer  string
	dir     string
	size    int64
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

func goModCache() string {
	out, err := exec.Command("go", "env", "GOMODCACHE").Output()
	check(err)
	return strings.TrimSpace(string(out))
}

func loadCache(root string) *cache {
	c := &cache{root, map[module.Version]*version{}}

	var extracted []*version
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() || p == root {
			return nil
		}
		rel := filepath.ToSlash(p[len(root)+1:])
		if rel == "cache" {
			return filepath.SkipDir
		}
		i := strings.LastIndexByte(rel, '@')
		if i < 0 {
			return nil
		}
		if v := c.add(rel[:i], rel[i+1:], d); v != nil {
			v.dir = p
			extracted = append(extracted, v)
		}
		return filepath.SkipDir
	})
	parallel(len(extracted), func(i int) { extracted[i].size += dirSize(extracted[i].dir) })

	dl := filepath.Join(root, "cache", "download")
	filepath.WalkDir(dl, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".zip") || filepath.Base(filepath.Dir(p)) != "@v" {
			return nil
		}
		modDir := filepath.Dir(filepath.Dir(p))
		if modDir == dl {
			return nil
		}
		if v := c.add(filepath.ToSlash(modDir[len(dl)+1:]), strings.TrimSuffix(d.Name(), ".zip"), d); v != nil {
			if info, err := d.Info(); err == nil {
				v.size += info.Size()
			}
		}
		return nil
	})
	return c
}

func (c *cache) add(escPath, escVer string, d fs.DirEntry) *version {
	path, err1 := module.UnescapePath(escPath)
	ver, err2 := module.UnescapeVersion(escVer)
	if err1 != nil || err2 != nil {
		return nil
	}
	m := module.Version{Path: path, Version: ver}
	v := c.vers[m]
	if v == nil {
		v = &version{mod: m, escPath: escPath, escVer: escVer}
		c.vers[m] = v
	}
	if info, err := d.Info(); err == nil && info.ModTime().After(v.mtime) {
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
		exts = append(exts, ".mod", ".info")
	}
	for _, ext := range exts {
		os.Remove(base + ext)
	}
	return nil
}

func findUsed(roots []string) used {
	u := used{map[module.Version]bool{}, map[module.Version]bool{}, 0}
	for _, root := range roots {
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			switch d.Name() {
			case ".git", "node_modules", "Pods":
				if d.IsDir() {
					return filepath.SkipDir
				}
			case "go.sum", "go.work.sum":
				u.sums++
				u.read(p, true)
			case "go.mod", "go.work":
				u.read(p, false)
			}
			return nil
		})
	}
	return u
}

func (u *used) read(path string, isSum bool) {
	data, _ := os.ReadFile(path)
	for line := range strings.Lines(string(data)) {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		if isSum {
			if ver, ok := strings.CutSuffix(f[1], "/go.mod"); ok {
				u.keepMod[module.Version{Path: f[0], Version: ver}] = true
			} else {
				u.keep[module.Version{Path: f[0], Version: f[1]}] = true
			}
			continue
		}
		name := ""
		switch f[0] {
		case "go":
			name = "go" + f[1]
		case "toolchain":
			name = f[1]
		default:
			continue
		}
		ver := "v0.0.1-" + name + "." + runtime.GOOS + "-" + runtime.GOARCH
		u.keep[module.Version{Path: "golang.org/toolchain", Version: ver}] = true
	}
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
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				fn(i)
			}
		}()
	}
	for i := range n {
		next <- i
	}
	close(next)
	wg.Wait()
}
