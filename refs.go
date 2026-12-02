package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/mod/module"
)

type refs struct {
	full      map[module.Version]bool
	goModOnly map[module.Version]bool
	sumFiles  int
}

func collectRefs(roots []string) (*refs, error) {
	r := &refs{full: map[module.Version]bool{}, goModOnly: map[module.Version]bool{}}
	for _, root := range roots {
		if _, err := os.Stat(root); err != nil {
			return nil, err
		}
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				fmt.Fprintf(os.Stderr, "modvac: skipping %s: %v\n", p, err)
				return nil
			}
			if d.IsDir() {
				switch d.Name() {
				case ".git", "node_modules", "Pods":
					return filepath.SkipDir
				}
				return nil
			}
			switch d.Name() {
			case "go.sum", "go.work.sum":
				r.readSum(p)
			case "go.mod", "go.work":
				r.readToolchain(p)
			}
			return nil
		})
	}
	return r, nil
}

func (r *refs) readSum(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	r.sumFiles++
	for line := range strings.Lines(string(data)) {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		if ver, ok := strings.CutSuffix(f[1], "/go.mod"); ok {
			r.goModOnly[module.Version{Path: f[0], Version: ver}] = true
		} else {
			r.full[module.Version{Path: f[0], Version: f[1]}] = true
		}
	}
}

func (r *refs) readToolchain(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for line := range strings.Lines(string(data)) {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		var name string
		switch f[0] {
		case "toolchain":
			name = f[1]
		case "go":
			name = "go" + f[1]
		default:
			continue
		}
		r.full[module.Version{
			Path:    "golang.org/toolchain",
			Version: "v0.0.1-" + name + "." + runtime.GOOS + "-" + runtime.GOARCH,
		}] = true
	}
}
