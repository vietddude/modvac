# modvac

Vacuum for the Go module cache. Go keeps every module version it ever downloaded and has no way to drop only the unused ones; `go clean -modcache` wipes everything.

`modvac` keeps exactly what your projects use: every `go.sum`, `go.work.sum`, `go.mod` and `go.work` under the roots you pass marks a version as in use. Everything else goes.

```sh
go install github.com/vietddude/modvac@latest

modvac scan ~/code          # what would be removed
modvac scan -v ~/code       # list every version
modvac prune ~/code         # remove it
modvac dedupe -n            # how much identical files waste
modvac dedupe               # store each identical file once
```

## What dedupe does

Most files don't change between two versions of a module, yet Go stores every version as a full copy. `dedupe` hashes every file in the cache and turns each duplicate into a copy-on-write clone of one original (`clonefile` on APFS, `FICLONE` on btrfs/XFS). Paths, contents, modes and mtimes stay exactly the same, so `go build` and `go mod verify` see no difference; the duplicates just stop taking space.

On a 1.2 GB `golang.org/x` cache it freed 1.04 GB. On macOS, files that already share their data with a clone are skipped, so re-running only touches newly downloaded versions.

Each swap is a clone to a temp file plus an atomic rename, so a build running at the same time sees either the old file or the clone, never a partial one.

## What prune removes

For each version that no `go.sum` under the roots lists:

- the extracted module directory
- its `.zip`, `.ziphash` and `.partial` in `cache/download`
- its `.mod` and `.info` too, unless some `go.sum` still lists the version's `/go.mod` (Go reads those during version resolution, so keeping them avoids network round-trips)

Toolchains (`golang.org/toolchain`) stay when a `go` or `toolchain` line under the roots names them.

## Safety

- Anything removed is re-downloaded on demand by the next `go build`.
- Versions touched in the last 24h are kept (`-min-age`), so a download in progress or a fresh `go get` is never pulled out from under a running build.
- `node_modules`, `Pods` and `.git` are skipped when looking for `go.sum` files.
