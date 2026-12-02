//go:build darwin || linux

package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"time"
)

type file struct {
	path   string
	size   int64
	ino    uint64
	mode   fs.FileMode
	mtime  time.Time
	shared bool
}

type clone struct {
	src, dst *file
}

func dedupe(c *cache, dry, verbose bool) {
	jobs := planClones(dupGroups(c))
	var total int64
	for _, j := range jobs {
		total += j.dst.size
	}
	if dry {
		fmt.Printf("%d duplicate files, up to %s\n", len(jobs), human(total))
		return
	}
	before := freeBytes(c.root)
	for _, j := range jobs {
		check(cloneOver(j.src, j.dst))
		if verbose {
			fmt.Println("cloned", j.dst.path)
		}
	}
	fmt.Printf("cloned %d files, freed %s\n", len(jobs), human(freeBytes(c.root)-before))
}

func dupGroups(c *cache) [][]*file {
	var dirs []string
	for _, v := range c.vers {
		if v.dir != "" {
			dirs = append(dirs, v.dir)
		}
	}
	lists := make([][]*file, len(dirs))
	parallel(len(dirs), func(i int) { lists[i] = listFiles(dirs[i]) })

	bySize := map[int64][]*file{}
	for _, l := range lists {
		for _, f := range l {
			bySize[f.size] = append(bySize[f.size], f)
		}
	}
	var cands []*file
	for _, g := range bySize {
		if len(g) > 1 {
			cands = append(cands, g...)
		}
	}
	sums := make([]string, len(cands))
	parallel(len(cands), func(i int) {
		sums[i] = hashFile(cands[i].path)
		n, ok := privateSize(cands[i].path)
		cands[i].shared = ok && n == 0
	})

	byHash := map[string][]*file{}
	for i, f := range cands {
		if sums[i] != "" {
			byHash[sums[i]] = append(byHash[sums[i]], f)
		}
	}
	var groups [][]*file
	for _, g := range byHash {
		if len(g) > 1 {
			sort.Slice(g, func(i, j int) bool { return g[i].path < g[j].path })
			groups = append(groups, g)
		}
	}
	return groups
}

// Clones from a file already sharing its data, so re-runs only touch new downloads.
func planClones(groups [][]*file) []clone {
	var jobs []clone
	for _, g := range groups {
		src := g[0]
		for _, f := range g {
			if f.shared {
				src = f
				break
			}
		}
		for _, f := range g {
			if f != src && f.ino != src.ino && !f.shared {
				jobs = append(jobs, clone{src, f})
			}
		}
	}
	return jobs
}

// Clone to a temp file, then rename: a concurrent build sees the old file or the clone, never half of one.
func cloneOver(src, dst *file) error {
	dir := filepath.Dir(dst.path)
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	os.Chmod(dir, info.Mode().Perm()|0o200)
	defer os.Chmod(dir, info.Mode().Perm())

	tmp := filepath.Join(dir, ".modvac-tmp")
	os.Remove(tmp)
	if err := cloneFile(src.path, tmp); err != nil {
		return fmt.Errorf("clone %s: %w (needs APFS, btrfs or XFS)", dst.path, err)
	}
	os.Chmod(tmp, dst.mode)
	os.Chtimes(tmp, dst.mtime, dst.mtime)
	if err := os.Rename(tmp, dst.path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

func listFiles(dir string) []*file {
	var out []*file
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() == 0 {
			return nil
		}
		ino := uint64(info.Sys().(*syscall.Stat_t).Ino)
		out = append(out, &file{p, info.Size(), ino, info.Mode().Perm(), info.ModTime(), false})
		return nil
	})
	return out
}

func hashFile(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return string(h.Sum(nil))
}

func freeBytes(path string) int64 {
	var st syscall.Statfs_t
	if syscall.Statfs(path, &st) != nil {
		return 0
	}
	return int64(st.Bavail) * int64(st.Bsize)
}
