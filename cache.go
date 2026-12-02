package main

import (
	"errors"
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
	dirSize int64
	zipSize int64
	modTime time.Time
}

func (v *version) size() int64 { return v.dirSize + v.zipSize }

type cache struct {
	root     string
	versions map[module.Version]*version
}

func goModCache() (string, error) {
	out, err := exec.Command("go", "env", "GOMODCACHE").Output()
	if err != nil {
		return "", errors.New("cannot run `go env GOMODCACHE`: " + err.Error())
	}
	return strings.TrimSpace(string(out)), nil
}

func openCache(root string) (*cache, error) {
	c := &cache{root: root, versions: map[module.Version]*version{}}
	if err := c.scanExtracted(); err != nil {
		return nil, err
	}
	if err := c.scanDownloads(); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *cache) get(escPath, escVer string) *version {
	path, err := module.UnescapePath(escPath)
	if err != nil {
		return nil
	}
	ver, err := module.UnescapeVersion(escVer)
	if err != nil {
		return nil
	}
	mv := module.Version{Path: path, Version: ver}
	if v, ok := c.versions[mv]; ok {
		return v
	}
	v := &version{mod: mv, escPath: escPath, escVer: escVer}
	c.versions[mv] = v
	return v
}

func (c *cache) scanExtracted() error {
	var found []*version
	err := filepath.WalkDir(c.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() || p == c.root {
			return nil
		}
		rel := filepath.ToSlash(p[len(c.root)+1:])
		if rel == "cache" {
			return filepath.SkipDir
		}
		at := strings.LastIndexByte(rel, '@')
		if at < 0 {
			return nil
		}
		if v := c.get(rel[:at], rel[at+1:]); v != nil {
			v.dir = p
			if info, err := d.Info(); err == nil {
				v.modTime = info.ModTime()
			}
			found = append(found, v)
		}
		return filepath.SkipDir
	})
	if err != nil {
		return err
	}
	parallel(len(found), func(i int) { found[i].dirSize = dirSize(found[i].dir) })
	return nil
}

func (c *cache) scanDownloads() error {
	dl := filepath.Join(c.root, "cache", "download")
	if _, err := os.Stat(dl); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return filepath.WalkDir(dl, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() || !strings.HasSuffix(name, ".zip") || filepath.Base(filepath.Dir(p)) != "@v" {
			return nil
		}
		modDir := filepath.Dir(filepath.Dir(p))
		if modDir == dl {
			return nil
		}
		v := c.get(filepath.ToSlash(modDir[len(dl)+1:]), strings.TrimSuffix(name, ".zip"))
		if v == nil {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		v.zipSize = info.Size()
		if info.ModTime().After(v.modTime) {
			v.modTime = info.ModTime()
		}
		return nil
	})
}

func (c *cache) downloadBase(v *version) string {
	return filepath.Join(c.root, "cache", "download", filepath.FromSlash(v.escPath), "@v", v.escVer)
}

func (c *cache) remove(v *version, keepGoMod bool) error {
	if v.dir != "" {
		if err := removeReadOnlyTree(v.dir); err != nil {
			return err
		}
		removeEmptyParents(filepath.Dir(v.dir), c.root)
	}
	exts := []string{".zip", ".ziphash", ".partial"}
	if !keepGoMod {
		exts = append(exts, ".mod", ".info")
	}
	base := c.downloadBase(v)
	for _, ext := range exts {
		if err := os.Remove(base + ext); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func removeReadOnlyTree(dir string) error {
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			os.Chmod(p, 0o755)
		}
		return nil
	})
	return os.RemoveAll(dir)
}

func removeEmptyParents(dir, stop string) {
	for dir != stop && strings.HasPrefix(dir, stop) {
		if os.Remove(dir) != nil {
			return
		}
		dir = filepath.Dir(dir)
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
