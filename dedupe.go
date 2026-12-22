//go:build darwin || linux

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

type file struct {
	rel    string
	size   int64
	alloc  int64
	ino    uint64
	mode   fs.FileMode
	mtime  time.Time
	hash   string
	shared bool
}

type clone struct {
	src string
	dst *file
}

// index maps a content hash to the cached file that later copies get cloned from, like pnpm's store.
type index struct {
	root   string
	byHash map[string]string
	stamp  time.Time
}

func dedupe(root string, dry, verbose, onlyNew bool) {
	start := time.Now()
	if !dry {
		unlock, ok := lock(root)
		if !ok {
			if onlyNew {
				return
			}
			die("another modvac dedupe is running")
		}
		defer unlock()
	}

	ix := loadIndex(root)
	full := !onlyNew || ix.stamp.IsZero()
	if full {
		ix.byHash = map[string]string{}
	}
	var dirs []string
	for _, d := range versionDirs(root) {
		if info, err := os.Stat(d); full || (err == nil && !info.ModTime().Before(ix.stamp)) {
			dirs = append(dirs, d)
		}
	}

	jobs, added := plan(ix, scanFiles(root, dirs, full), full)
	var total int64
	for _, j := range jobs {
		total += j.dst.size
	}
	if dry {
		fmt.Printf("%d duplicate files in %d versions, up to %s\n", len(jobs), len(dirs), human(total))
		return
	}

	before := freeBytes(root)
	for _, j := range jobs {
		check(cloneOver(root, j))
		if verbose {
			fmt.Println("cloned", j.dst.rel)
		}
	}
	check(ix.save(added, full, start.Add(-time.Minute)))
	fmt.Printf("cloned %d files in %d versions, freed %s\n", len(jobs), len(dirs), human(freeBytes(root)-before))
}

func stats(root string) {
	versions, files, apparent, onDisk := measure(root)
	fmt.Printf("cache     %s\n", root)
	fmt.Printf("modules   %d versions, %d files\n", versions, files)
	fmt.Printf("du says   %s\n", human(apparent))
	saved := apparent - onDisk
	pct := 0.0
	if apparent > 0 {
		pct = 100 * float64(saved) / float64(apparent)
	}
	fmt.Printf("on disk   %s (dedupe saves %s, %.0f%%)\n", human(onDisk), human(saved), pct)
}

// du counts every clone in full; on disk counts unshared bytes, plus each piece of shared data once. Shared data
// is told apart by where it sits (dataKey), so a file only shared with a snapshot still counts in full; by hash
// only where that is unknown. Not by the index, which loses sources when prune deletes them.
func measure(root string) (versions, files int, apparent, onDisk int64) {
	dirs := versionDirs(root)
	lists := make([][]*file, len(dirs))
	parallel(len(dirs), func(i int) { lists[i] = listFiles(root, dirs[i]) })
	var all []*file
	for _, l := range lists {
		all = append(all, l...)
	}
	priv := make([]int64, len(all))
	known := make([]bool, len(all))
	parallel(len(all), func(i int) {
		p := filepath.Join(root, all[i].rel)
		priv[i], known[i] = privateSize(p)
		if known[i] && priv[i] == 0 {
			if key, _ := dataKey(p); key != "" {
				all[i].hash = "at " + key
			} else {
				all[i].hash = hashFile(p)
			}
		}
	})

	counted := map[string]bool{}
	for i, f := range all {
		apparent += f.alloc
		switch {
		case !known[i]:
			onDisk += f.alloc
		case priv[i] > 0:
			onDisk += priv[i]
		case f.hash == "":
			onDisk += f.alloc
		case !counted[f.hash]:
			counted[f.hash] = true
			onDisk += f.alloc
		}
	}
	return len(dirs), len(all), apparent, onDisk
}

// Every file is hashed; whether one already shares its data is only asked on a full run, to pick sources.
func scanFiles(root string, dirs []string, full bool) []*file {
	lists := make([][]*file, len(dirs))
	parallel(len(dirs), func(i int) { lists[i] = listFiles(root, dirs[i]) })
	var files []*file
	for _, l := range lists {
		files = append(files, l...)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].rel < files[j].rel })
	parallel(len(files), func(i int) {
		p := filepath.Join(root, files[i].rel)
		if full {
			n, ok := privateSize(p)
			files[i].shared = ok && n == 0
		}
		files[i].hash = hashFile(p)
	})
	return files
}

// A file already sharing its data becomes the source, so a full re-run only touches new downloads.
func plan(ix *index, files []*file, full bool) (jobs []clone, added []*file) {
	if full {
		for _, f := range files {
			if f.shared && f.hash != "" && ix.byHash[f.hash] == "" {
				ix.byHash[f.hash] = f.rel
				added = append(added, f)
			}
		}
	}
	for _, f := range files {
		if f.hash == "" {
			continue
		}
		src, ok := ix.byHash[f.hash]
		if ok && src == f.rel {
			continue
		}
		info, err := os.Lstat(filepath.Join(ix.root, src))
		if !ok || err != nil || info.Size() != f.size {
			ix.byHash[f.hash] = f.rel
			added = append(added, f)
			continue
		}
		if uint64(info.Sys().(*syscall.Stat_t).Ino) == f.ino {
			continue
		}
		// Being shared is not enough: on btrfs a snapshot shares every file, cloned or not.
		key, shareable := dataKey(filepath.Join(ix.root, f.rel))
		if !shareable {
			continue
		}
		if key != "" {
			if srcKey, _ := dataKey(filepath.Join(ix.root, src)); srcKey == key {
				continue
			}
		} else if n, ok := privateSize(filepath.Join(ix.root, f.rel)); ok && n == 0 {
			continue // where the data sits is unknown: trust that a fully shared file was cloned before
		}
		jobs = append(jobs, clone{src, f})
	}
	return jobs, added
}

// Clone into cache/modvac, then rename over the duplicate: a build sees the old file or the clone, never half
// of one, and a crash leaves nothing inside the module directory.
func cloneOver(root string, j clone) error {
	dst := filepath.Join(root, j.dst.rel)
	tmp := filepath.Join(indexDir(root), "tmp")
	os.Remove(tmp)
	if err := cloneFile(filepath.Join(root, j.src), tmp); err != nil {
		return fmt.Errorf("clone %s: %w (needs APFS, btrfs or XFS)", j.dst.rel, err)
	}
	if err := os.Chmod(tmp, j.dst.mode); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Chtimes(tmp, j.dst.mtime, j.dst.mtime); err != nil {
		os.Remove(tmp)
		return err
	}

	dir := filepath.Dir(dst)
	info, err := os.Stat(dir)
	if err == nil {
		err = os.Chmod(dir, info.Mode().Perm()|0o200)
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	err = os.Rename(tmp, dst)
	if e := os.Chmod(dir, info.Mode().Perm()); err == nil {
		err = e
	}
	if e := os.Chtimes(dir, info.ModTime(), info.ModTime()); err == nil {
		err = e
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

func loadIndex(root string) *index {
	ix := &index{root: root, byHash: map[string]string{}}
	if info, err := os.Stat(filepath.Join(indexDir(root), "stamp")); err == nil {
		ix.stamp = info.ModTime()
	}
	data, _ := os.ReadFile(filepath.Join(indexDir(root), "index"))
	for line := range strings.Lines(string(data)) {
		if hash, rel, ok := strings.Cut(strings.TrimSuffix(line, "\n"), " "); ok {
			ix.byHash[hash] = rel
		}
	}
	return ix
}

// The index is append-only between full runs; later lines win, and entries for pruned files are replaced lazily.
func (ix *index) save(added []*file, full bool, stamp time.Time) error {
	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if full {
		flags = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	}
	f, err := os.OpenFile(filepath.Join(indexDir(ix.root), "index"), flags, 0o644)
	if err != nil {
		return err
	}
	var b strings.Builder
	for _, a := range added {
		b.WriteString(a.hash)
		b.WriteString(" ")
		b.WriteString(a.rel)
		b.WriteString("\n")
	}
	if _, err := f.WriteString(b.String()); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	p := filepath.Join(indexDir(ix.root), "stamp")
	os.WriteFile(p, nil, 0o644)
	return os.Chtimes(p, stamp, stamp)
}

func lock(root string) (func(), bool) {
	check(os.MkdirAll(indexDir(root), 0o755))
	f, err := os.OpenFile(filepath.Join(indexDir(root), "lock"), os.O_CREATE|os.O_RDWR, 0o644)
	check(err)
	if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		f.Close()
		return nil, false
	}
	return func() { f.Close() }, true
}

func listFiles(root, dir string) []*file {
	var out []*file
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() == 0 {
			return nil
		}
		st := info.Sys().(*syscall.Stat_t)
		out = append(out, &file{
			rel: p[len(root)+1:], size: info.Size(), alloc: int64(st.Blocks) * 512,
			ino: uint64(st.Ino), mode: info.Mode().Perm(), mtime: info.ModTime(),
		})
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
	return hex.EncodeToString(h.Sum(nil))
}

func freeBytes(path string) int64 {
	var st syscall.Statfs_t
	if syscall.Statfs(path, &st) != nil {
		return 0
	}
	return int64(st.Bavail) * int64(st.Bsize)
}
