package main

import (
	"flag"
	"fmt"
	"os"
	"sort"
	"time"
)

const usage = `modvac: reclaim space in the Go module cache

  modvac prune [-n] [-v] [-min-age 24h] root ...
      remove versions that no go.sum, go.work.sum, go.mod or go.work under the roots uses

  modvac dedupe [-n] [-v]
      store identical files once, as copy-on-write clones (APFS, btrfs, XFS)

  -n  dry run, only report
  -v  list each version or file
`

func main() {
	flags := flag.NewFlagSet("modvac", flag.ExitOnError)
	flags.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	dry := flags.Bool("n", false, "")
	verbose := flags.Bool("v", false, "")
	minAge := flags.Duration("min-age", 24*time.Hour, "")
	if len(os.Args) < 2 {
		flags.Usage()
		os.Exit(2)
	}
	flags.Parse(os.Args[2:])

	switch os.Args[1] {
	case "prune":
		prune(flags.Args(), *dry, *verbose, *minAge)
	case "dedupe":
		dedupe(loadCache(goModCache()), *dry, *verbose)
	default:
		flags.Usage()
		os.Exit(2)
	}
}

func prune(roots []string, dry, verbose bool, minAge time.Duration) {
	if len(roots) == 0 {
		die("prune needs project roots, e.g. modvac prune ~/code")
	}
	for _, r := range roots {
		_, err := os.Stat(r)
		check(err)
	}
	u := findUsed(roots)
	if u.sums == 0 {
		die("no go.sum files under", roots)
	}

	c := loadCache(goModCache())
	unused := findUnused(c, u, minAge)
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
}

func findUnused(c *cache, u used, minAge time.Duration) []*version {
	var out []*version
	for m, v := range c.vers {
		if !u.keep[m] && time.Since(v.mtime) >= minAge {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].size > out[j].size })
	return out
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
