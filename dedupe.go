//go:build darwin || linux

package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

type fileInfo struct {
	path   string
	size   int64
	alloc  int64
	ino    uint64
	mode   fs.FileMode
	mtime  time.Time
	shared bool
}

type cloneJob struct {
	src, dst fileInfo
}

func listFiles(dir string) []fileInfo {
	var out []fileInfo
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() == 0 {
			return nil
		}
		st := info.Sys().(*syscall.Stat_t)
		out = append(out, fileInfo{
			path:  p,
			size:  info.Size(),
			alloc: int64(st.Blocks) * 512,
			ino:   uint64(st.Ino),
			mode:  info.Mode().Perm(),
			mtime: info.ModTime(),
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
	return string(h.Sum(nil))
}

func findDuplicates(c *cache) [][]fileInfo {
	var dirs []string
	for _, v := range c.versions {
		if v.dir != "" {
			dirs = append(dirs, v.dir)
		}
	}
	perDir := make([][]fileInfo, len(dirs))
	parallel(len(dirs), func(i int) { perDir[i] = listFiles(dirs[i]) })

	bySize := map[int64][]fileInfo{}
	for _, files := range perDir {
		for _, f := range files {
			bySize[f.size] = append(bySize[f.size], f)
		}
	}
	var candidates []fileInfo
	for _, g := range bySize {
		if len(g) > 1 {
			candidates = append(candidates, g...)
		}
	}
	sums := make([]string, len(candidates))
	parallel(len(candidates), func(i int) { sums[i] = hashFile(candidates[i].path) })

	byHash := map[string][]fileInfo{}
	for i, f := range candidates {
		if sums[i] != "" {
			byHash[sums[i]] = append(byHash[sums[i]], f)
		}
	}
	var groups [][]fileInfo
	var members []*fileInfo
	for _, g := range byHash {
		if len(g) > 1 {
			sort.Slice(g, func(i, j int) bool { return g[i].path < g[j].path })
			groups = append(groups, g)
			for i := range g {
				members = append(members, &g[i])
			}
		}
	}
	parallel(len(members), func(i int) {
		n, ok := privateSize(members[i].path)
		members[i].shared = ok && n == 0
	})
	return groups
}

func planClones(groups [][]fileInfo) (map[string][]cloneJob, int, int64) {
	jobs := map[string][]cloneJob{}
	var files int
	var bytes int64
	for _, g := range groups {
		src := g[0]
		for _, f := range g {
			if f.shared {
				src = f
				break
			}
		}
		for _, dst := range g {
			if dst.path == src.path || dst.ino == src.ino || dst.shared {
				continue
			}
			dir := filepath.Dir(dst.path)
			jobs[dir] = append(jobs[dir], cloneJob{src, dst})
			files++
			bytes += dst.alloc
		}
	}
	return jobs, files, bytes
}

func cloneInto(dir string, jobs []cloneJob) (int, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return 0, err
	}
	if mode := info.Mode().Perm(); mode&0o200 == 0 {
		if err := os.Chmod(dir, mode|0o200); err != nil {
			return 0, err
		}
		defer os.Chmod(dir, mode)
	}
	done := 0
	for _, j := range jobs {
		tmp := filepath.Join(dir, ".modvac-"+filepath.Base(j.dst.path))
		os.Remove(tmp)
		if err := cloneFile(j.src.path, tmp); err != nil {
			return done, err
		}
		os.Chmod(tmp, j.dst.mode)
		os.Chtimes(tmp, j.dst.mtime, j.dst.mtime)
		if err := os.Rename(tmp, j.dst.path); err != nil {
			os.Remove(tmp)
			return done, err
		}
		done++
	}
	return done, nil
}

func freeBytes(path string) int64 {
	var st unix.Statfs_t
	if unix.Statfs(path, &st) != nil {
		return 0
	}
	return int64(st.Bavail) * int64(st.Bsize)
}

func isCloneUnsupported(err error) bool {
	return errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EOPNOTSUPP) ||
		errors.Is(err, unix.EXDEV) || errors.Is(err, unix.EINVAL)
}

func dedupe(c *cache, dryRun, verbose bool) error {
	jobs, files, bytes := planClones(findDuplicates(c))
	if dryRun {
		fmt.Printf("duplicate %d files, up to %s reclaimable\n", files, human(bytes))
		return nil
	}

	dirs := make([]string, 0, len(jobs))
	for d := range jobs {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)

	before := freeBytes(c.root)
	var mu sync.Mutex
	var cloned int
	var firstErr error
	parallel(len(dirs), func(i int) {
		n, err := cloneInto(dirs[i], jobs[dirs[i]])
		mu.Lock()
		defer mu.Unlock()
		cloned += n
		if err != nil && firstErr == nil {
			firstErr = err
		}
		if verbose && n > 0 {
			fmt.Printf("  cloned %4d  %s\n", n, dirs[i])
		}
	})
	after := freeBytes(c.root)

	if firstErr != nil && isCloneUnsupported(firstErr) && cloned == 0 {
		return fmt.Errorf("this filesystem does not support file clones (needs APFS, btrfs or XFS): %w", firstErr)
	}
	fmt.Printf("cloned    %d of %d duplicate files, disk free %s\n", cloned, files, signedHuman(after-before))
	return firstErr
}

func signedHuman(n int64) string {
	if n < 0 {
		return "-" + human(-n)
	}
	return "+" + human(n)
}
