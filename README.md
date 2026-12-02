# modvac

Vacuum for the Go module cache. Go keeps every module version it ever downloaded and has no way to drop only the unused ones; `go clean -modcache` wipes everything.

`modvac` keeps exactly what your projects use: every `go.sum`, `go.work.sum`, `go.mod` and `go.work` under the roots you pass marks a version as in use. Everything else goes.

```sh
go install github.com/vietddude/modvac@latest

modvac scan ~/code          # what would be removed
modvac scan -v ~/code       # list every version
modvac prune ~/code         # remove it
```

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
