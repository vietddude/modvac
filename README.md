# modvac

Vacuum for the Go module cache. Go keeps every module version it ever downloaded, and `go clean -modcache` can only wipe all of it.

```sh
go install github.com/vietddude/modvac@latest

modvac prune -n ~/code    # what would go
modvac prune ~/code       # remove versions no project uses
modvac dedupe -n          # how much identical files waste
modvac dedupe             # store each identical file once
```

## prune

Every `go.sum`, `go.work.sum`, `go.mod` and `go.work` under the roots marks what is in use. Every other version loses its extracted directory and its `.zip`. Its `.mod` and `.info` stay when some `go.sum` still lists the version's `/go.mod`, since Go reads those during version resolution.

Anything removed is downloaded again by the next `go build` that needs it. Versions touched in the last 24h are kept (`-min-age`), and `node_modules`, `Pods` and `.git` are skipped.

## dedupe

Most files don't change between two versions of a module, but Go stores each version as a full copy. `dedupe` hashes every file and turns each duplicate into a copy-on-write clone of one original (`clonefile` on APFS, `FICLONE` on btrfs and XFS). Paths, contents, modes and mtimes stay the same, so `go build` and `go mod verify` see no difference.

Each swap is a clone to a temp file plus an atomic rename, so a build running at the same time never sees a partial file. On macOS, files already sharing their data are skipped, so a re-run only touches new downloads.

On a 1.2 GB copy of `golang.org/x` it freed 1.03 GB.
