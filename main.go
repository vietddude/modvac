package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

const usage = `modvac: reclaim space in the Go module cache

  modvac prune [-n] [-v] [-min-age 24h] [-private] [root ...]
      remove versions that no go.sum, go.work.sum, go.mod or go.work under the roots
      (default: your home folder) uses; modules GOPROXY doesn't serve (GOPRIVATE,
      GONOPROXY) are kept unless -private, since they may not download again

  modvac dedupe [-n] [-v] [-new]
      store identical files once, as copy-on-write clones (APFS, btrfs, XFS)

  modvac stats
      real disk use of the cache: du counts every clone in full

  modvac init [fish]
      print a shell function that runs dedupe -new after every go command;
      add eval "$(modvac init)" to ~/.zshrc or ~/.bashrc,
      or modvac init fish | source to ~/.config/fish/config.fish

  -n    dry run, only report
  -v    list each version or file
  -new  only versions downloaded since the last dedupe
`

const shellInit = `go() { command go "$@"; local s=$?; (modvac dedupe -new >/dev/null 2>&1 &); return $s; }
`

const fishInit = `function go --wraps go
    command go $argv
    set -l s $status
    command modvac dedupe -new >/dev/null 2>&1 &
    disown
    return $s
end
`

func main() {
	flags := flag.NewFlagSet("modvac", flag.ExitOnError)
	flags.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	dry := flags.Bool("n", false, "")
	verbose := flags.Bool("v", false, "")
	onlyNew := flags.Bool("new", false, "")
	private := flags.Bool("private", false, "")
	minAge := flags.Duration("min-age", 24*time.Hour, "")
	if len(os.Args) < 2 {
		flags.Usage()
		os.Exit(2)
	}
	args := parseAnywhere(flags, os.Args[2:])

	switch os.Args[1] {
	case "prune":
		prune(args, *dry, *verbose, *private, *minAge)
	case "dedupe":
		dedupe(goModCache(), *dry, *verbose, *onlyNew)
	case "stats":
		stats(goModCache())
	case "init":
		if len(args) > 0 && args[0] == "fish" {
			fmt.Print(fishInit)
		} else {
			fmt.Print(shellInit)
		}
	default:
		flags.Usage()
		os.Exit(2)
	}
}

// parseAnywhere lets flags follow arguments, as in modvac prune ~/src -v; the flag package stops at the first
// argument. Everything after -- is an argument.
func parseAnywhere(flags *flag.FlagSet, args []string) []string {
	var out []string
	for {
		flags.Parse(args)
		rest := flags.Args()
		if len(rest) == 0 {
			return out
		}
		if n := len(args) - len(rest); n > 0 && args[n-1] == "--" {
			return append(out, rest...)
		}
		out = append(out, rest[0])
		args = rest[1:]
	}
}

// Folders in home that hold tool state, never projects, and are slow to walk. Other hidden folders can
// hold projects (~/.go/src, agent worktrees), so they are searched.
var toolDirs = []string{
	"Library", ".Trash", ".cache", ".npm", ".bun", ".gradle", ".android", ".m2",
	".cargo", ".rustup", ".rbenv", ".pyenv", ".nvm", ".docker",
	".local/share/cargo", ".local/share/rustup", ".local/share/Trash",
}

func prune(roots []string, dry, verbose, private bool, minAge time.Duration) {
	home, err := os.UserHomeDir()
	check(err)
	if len(roots) == 0 {
		roots = []string{home}
	}
	var skip []string
	for _, d := range toolDirs {
		skip = append(skip, filepath.Join(home, d))
	}
	for i, r := range roots {
		abs, err := filepath.Abs(r)
		check(err)
		_, err = os.Stat(abs)
		check(err)
		roots[i] = abs
	}
	root := goModCache()
	u := findUsed(roots, append(skip, root))
	if u.sums == 0 {
		die("no go.sum files under", roots)
	}

	if !dry {
		unlock, ok := lock(root)
		if !ok {
			die("modvac dedupe is running on this cache; try again when it finishes")
		}
		defer unlock()
	}
	c := loadCache(root)
	viaProxy := proxyFilter()
	refetchable := func(path string) bool { return private || viaProxy(path) }
	unused, keptPrivate := findUnused(c, u, minAge, refetchable)
	var total int64
	for _, v := range unused {
		total += v.size
	}

	fmt.Printf("%d versions in %s, %d used by %d go.sum files\n", len(c.vers), c.root, len(u.keep), u.sums)
	for _, v := range unused {
		if verbose {
			fmt.Printf("%10s  %s\n", human(v.size), v.mod)
		}
		if !dry {
			check(c.remove(v, u.keepMod[v.mod]))
		}
	}
	verb := "removed"
	if dry {
		verb = "would remove"
	}
	fmt.Printf("%s %d versions, %s\n", verb, len(unused), human(total))
	if keptPrivate > 0 {
		fmt.Printf("kept %d unused versions GOPROXY doesn't serve; -private prunes them too, if their repos still exist\n", keptPrivate)
	}
	if len(unused) > 0 && !dry {
		os.Remove(filepath.Join(indexDir(root), "stamp"))
	}
}

func findUnused(c *cache, u used, minAge time.Duration, refetchable func(string) bool) (out []*version, keptPrivate int) {
	for m, v := range c.vers {
		if u.keep[m] || time.Since(v.mtime) < minAge {
			continue
		}
		if !refetchable(m.Path) {
			keptPrivate++
			continue
		}
		out = append(out, v)
	}
	addDirSizes(out)
	sort.Slice(out, func(i, j int) bool { return out[i].size > out[j].size })
	return out, keptPrivate
}

func human(n int64) string {
	switch {
	case n < 0:
		return "-" + human(-n)
	case n >= 1e9:
		return fmt.Sprintf("%.2f GB", float64(n)/1e9)
	case n >= 1e6:
		return fmt.Sprintf("%.1f MB", float64(n)/1e6)
	case n >= 1e3:
		return fmt.Sprintf("%.1f KB", float64(n)/1e3)
	}
	return fmt.Sprintf("%d B", n)
}

func check(err error) {
	if err != nil {
		die(err)
	}
}

func die(v ...any) {
	fmt.Fprintln(os.Stderr, append([]any{"modvac:"}, v...)...)
	os.Exit(1)
}
