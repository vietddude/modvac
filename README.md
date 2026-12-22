# modvac

[![ci](https://github.com/vietddude/modvac/actions/workflows/ci.yml/badge.svg)](https://github.com/vietddude/modvac/actions/workflows/ci.yml)

pnpm-style storage for the Go module cache, for macOS and Linux.

Go keeps every module version it ever downloaded, each as a full copy, and `go clean -modcache` can only wipe all of it. On a typical machine most of that space is old versions nothing uses and files that are identical across versions.

```sh
modvac prune -n          # what no project uses (scans your home folder)
modvac prune             # remove it
modvac dedupe            # store each identical file once
modvac stats             # what du says vs what is really on disk
eval "$(modvac init)"    # in ~/.zshrc or ~/.bashrc: keep it that way automatically
```

On one real cache, prune removed 308 unused versions (2.93 GB), then:

```
$ modvac stats
modules   1274 versions, 260179 files
du says   6.69 GB
on disk   4.45 GB (dedupe saves 2.24 GB, 33%)
```

## Install

```sh
brew install vietddude/tap/modvac
# or
go install github.com/vietddude/modvac@latest
```

Prebuilt binaries for macOS and Linux (amd64, arm64) are on the [releases page](https://github.com/vietddude/modvac/releases). Building from source needs Go 1.26 or newer; `go install` fetches it for you if yours is older.

## prune

Every `go.sum`, `go.work.sum`, `go.mod` and `go.work` under the roots marks what is in use; the default root is your home folder, minus the module cache itself, `~/Library`, and folders that hold other tools' state, never projects, such as `~/.cache`, `~/.gradle`, `~/.cargo` or `~/.local/share/Trash`. Other hidden folders are searched, since some do hold projects (`~/.go/src`, agent worktrees). Pass roots explicitly to scan anywhere else. Every other version loses its extracted directory and its `.zip`. Its `.mod` and `.info` stay when some `go.sum` still lists the version's `/go.mod`, since Go reads those during version resolution.

Anything removed is downloaded again, and checked against `go.sum`, by the next `go build` that needs it. That only holds for modules a proxy serves: the proxy keeps copies even of deleted repos. Modules Go fetches directly (`GOPRIVATE`, `GONOPROXY`, or no proxy in `GOPROXY`) are gone for good if their repo or tag is, so prune keeps them unless you pass `-private`. Versions touched in the last 24h are kept (`-min-age`), `node_modules`, `Pods` and `.git` are skipped. The `go` and `toolchain` lines keep their toolchains too; a line like `go 1.23` keeps `go1.23.0`, the toolchain Go downloads for it.

## dedupe

Most files don't change between two versions of a module. `dedupe` hashes every file and turns each duplicate into a copy-on-write clone of one original (`clonefile` on APFS, `FICLONE` on btrfs and XFS). Paths, contents, modes and mtimes stay the same, so `go build` and `go mod verify` see no difference. Clones, unlike hard links, never let a change to one copy reach another.

`dedupe` needs a filesystem with clones: APFS on macOS, XFS or btrfs on Linux (CI tests all three). On ext4 it stops with an error and changes nothing. Files already sharing their data, with a btrfs snapshot say, are still deduped: dedupe checks where each file's data sits, not just whether it is shared.

Like pnpm's store, an index in `$GOMODCACHE/cache/modvac` maps each content hash to the file new copies get cloned from. `dedupe -new` only looks at versions downloaded since the last run and takes under a second when nothing changed. `go clean -modcache` removes the index along with everything else.

Each swap clones into `cache/modvac` and renames over the duplicate, so a concurrent build sees the old file or the clone, never a partial one, and a crash leaves nothing inside module directories.

## stats

`du` counts every clone in full, so it can't show what dedupe saved. `modvac stats` asks the filesystem which bytes each file shares (`getattrlist` on APFS, `FIEMAP` on Linux) and counts shared data once.

## modvac init

Go has no hooks, so `modvac init` prints a shell function that runs the real `go`, keeps its exit code, then runs `modvac dedupe -new` in the background:

```sh
go() { command go "$@"; local s=$?; (modvac dedupe -new >/dev/null 2>&1 &); return $s; }
```

For fish, add `modvac init fish | source` to `~/.config/fish/config.fish`.

`prune` is not automatic, same as `pnpm store prune`: run it when you want space back.

## License

MIT
