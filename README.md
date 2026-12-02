# modvac

pnpm-style storage for the Go module cache.

Go keeps every module version it ever downloaded, each as a full copy, and `go clean -modcache` can only wipe all of it. On a typical machine most of that space is old versions nothing uses and files that are identical across versions.

```sh
go install github.com/vietddude/modvac@latest

modvac prune -n          # what no project uses (scans your home folder)
modvac prune             # remove it
modvac dedupe            # store each identical file once
eval "$(modvac init)"    # in ~/.zshrc or ~/.bashrc: keep it that way automatically
```

On one real cache (8.3 GB extracted, 1,580 versions), prune finds 2.9 GB unused and dedupe 3.5 GB of duplicate files.

## prune

Every `go.sum`, `go.work.sum`, `go.mod` and `go.work` under the roots marks what is in use; the default root is your home folder, minus the module cache itself, `~/Library` and `~/.Trash`. Every other version loses its extracted directory and its `.zip`. Its `.mod` and `.info` stay when some `go.sum` still lists the version's `/go.mod`, since Go reads those during version resolution.

Anything removed is downloaded again, and checked against `go.sum`, by the next `go build` that needs it. Versions touched in the last 24h are kept (`-min-age`), and `node_modules`, `Pods` and `.git` are skipped.

## dedupe

Most files don't change between two versions of a module. `dedupe` hashes every file and turns each duplicate into a copy-on-write clone of one original (`clonefile` on APFS, `FICLONE` on btrfs and XFS). Paths, contents, modes and mtimes stay the same, so `go build` and `go mod verify` see no difference. Clones, unlike hard links, never let a change to one copy reach another.

Like pnpm's store, an index in `$GOMODCACHE/cache/modvac` maps each content hash to the file new copies get cloned from. `dedupe -new` only looks at versions downloaded since the last run and takes under a second when nothing changed. `go clean -modcache` removes the index along with everything else.

Each swap clones into `cache/modvac` and renames over the duplicate, so a concurrent build sees the old file or the clone, never a partial one, and a crash leaves nothing inside module directories.

## modvac init

Go has no hooks, so `modvac init` prints a shell function that runs the real `go`, keeps its exit code, then runs `modvac dedupe -new` in the background:

```sh
go() { command go "$@"; local s=$?; (modvac dedupe -new >/dev/null 2>&1 &); return $s; }
```

`prune` is not automatic, same as `pnpm store prune`: run it when you want space back.

## License

MIT
