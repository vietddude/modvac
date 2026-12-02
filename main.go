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

usage:
  modvac scan  [-v] [-min-age 24h] [root ...]   report cache size and what prune would remove
  modvac prune [-v] [-min-age 24h] root ...     remove versions no go.sum under the roots uses
  modvac dedupe [-n] [-v]                       store identical files once (APFS, btrfs, XFS clones)

Every go.sum, go.work.sum, go.mod and go.work under the roots marks what to keep.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "scan":
		err = run(os.Args[2:], false)
	case "prune":
		err = run(os.Args[2:], true)
	case "dedupe":
		err = runDedupe(os.Args[2:])
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "modvac:", err)
		os.Exit(1)
	}
}

func run(args []string, prune bool) error {
	flags := flag.NewFlagSet("modvac", flag.ExitOnError)
	verbose := flags.Bool("v", false, "list every version")
	minAge := flags.Duration("min-age", 24*time.Hour, "keep versions downloaded more recently than this")
	flags.Parse(args)

	roots := flags.Args()
	if prune && len(roots) == 0 {
		return fmt.Errorf("prune needs at least one project root, e.g. modvac prune ~/code")
	}
	for i, r := range roots {
		abs, err := filepath.Abs(r)
		if err != nil {
			return err
		}
		roots[i] = abs
	}

	root, err := goModCache()
	if err != nil {
		return err
	}
	c, err := openCache(root)
	if err != nil {
		return err
	}

	var dirs, zips int
	var dirBytes, zipBytes int64
	for _, v := range c.versions {
		if v.dir != "" {
			dirs++
			dirBytes += v.dirSize
		}
		if v.zipSize > 0 {
			zips++
			zipBytes += v.zipSize
		}
	}
	fmt.Printf("cache     %s\n", root)
	fmt.Printf("versions  %d extracted (%s), %d zips (%s)\n", dirs, human(dirBytes), zips, human(zipBytes))
	if len(roots) == 0 {
		fmt.Println("\npass project roots to see what prune would remove: modvac scan ~/code")
		return nil
	}

	r, err := collectRefs(roots)
	if err != nil {
		return err
	}
	fmt.Printf("in use    %d versions from %d go.sum files\n", len(r.full), r.sumFiles)

	victims := plan(c, r, *minAge, time.Now())
	var total int64
	for _, v := range victims {
		total += v.size()
	}

	if !prune {
		fmt.Printf("prunable  %d versions, %s\n", len(victims), human(total))
		if *verbose {
			for _, v := range victims {
				fmt.Printf("  %9s  %s\n", human(v.size()), v.mod)
			}
		}
		return nil
	}

	var freed int64
	var removed int
	for _, v := range victims {
		if err := c.remove(v, r.goModOnly[v.mod]); err != nil {
			fmt.Fprintf(os.Stderr, "modvac: %s: %v\n", v.mod, err)
			continue
		}
		removed++
		freed += v.size()
		if *verbose {
			fmt.Printf("  removed %9s  %s\n", human(v.size()), v.mod)
		}
	}
	fmt.Printf("removed   %d versions, freed %s\n", removed, human(freed))
	return nil
}

func runDedupe(args []string) error {
	flags := flag.NewFlagSet("modvac dedupe", flag.ExitOnError)
	dryRun := flags.Bool("n", false, "only report what would be reclaimed")
	verbose := flags.Bool("v", false, "list every directory touched")
	flags.Parse(args)

	root, err := goModCache()
	if err != nil {
		return err
	}
	c, err := openCache(root)
	if err != nil {
		return err
	}
	fmt.Printf("cache     %s\n", root)
	return dedupe(c, *dryRun, *verbose)
}

func plan(c *cache, r *refs, minAge time.Duration, now time.Time) []*version {
	var out []*version
	for mv, v := range c.versions {
		if r.full[mv] || now.Sub(v.modTime) < minAge {
			continue
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].size() > out[j].size() })
	return out
}

func human(n int64) string {
	switch {
	case n >= 1e9:
		return fmt.Sprintf("%.2f GB", float64(n)/1e9)
	case n >= 1e6:
		return fmt.Sprintf("%.1f MB", float64(n)/1e6)
	case n >= 1e3:
		return fmt.Sprintf("%.1f KB", float64(n)/1e3)
	}
	return fmt.Sprintf("%d B", n)
}
