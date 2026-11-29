# rclonex

rclonex copies files and directories between local storage and cloud storage.
It is a fork of [rclone](https://github.com/rclone/rclone). The one addition is
`rclonex archive extract`, which extracts archives from a source remote to a
destination remote.

> **Personal project warning.** rclonex is a personal passion project. It is
> nowhere near production ready. Use it at your own risk. It is an independent
> fork and is not affiliated with or endorsed by the rclone project.

## What rclonex inherits

rclonex keeps rclone's commands, backends, config format, and docs. The
`rclonex` binary runs all of them, including bisync, crypt, chunker, FUSE
mounts, and HTTP, WebDAV, FTP, SFTP, and DLNA serving. Every storage backend
that rclone supports works in rclonex.

See the [rclone overview](https://rclone.org/overview/) for the list of storage
providers and the [rclone docs](https://rclone.org/docs/) for command help.
Upstream rclone binaries are at [rclone.org/downloads](https://rclone.org/downloads/).

The fork keeps the Go module path `github.com/rclone/rclone`, so rebases do not
change import paths. The rclonex code stays in `cmd/archive/extract/`.

## Install

### Linux, macOS, and Termux

```console
curl -fsSL https://raw.githubusercontent.com/Nerqiva/rclonex/main/bin/install-rclonex.sh | sudo bash
```

On Termux, run the copy of the script attached to the release. No sudo is
needed.

```console
curl -fsSL https://github.com/Nerqiva/rclonex/releases/latest/download/install.sh | bash
```

The script picks the newest rclonex pre-release, checks the archive against
`checksums.txt`, and installs `rclonex` into `/usr/local/bin`. On Termux it
installs into `$PREFIX/bin`. Linux amd64 and arm64 archives also contain the
7-Zip libraries that `archive extract` needs, and the script installs them
beside the binary. On other platforms, see the note under
[Build from source](#build-from-source). Re-running the script leaves an
up-to-date install alone.

### Windows

Download the `.zip` for your platform from the
[rclonex releases page](https://github.com/Nerqiva/rclonex/releases).

### Build from source

Building needs Go 1.26 or later. The archive extractor needs cgo and the 7-Zip
engine at runtime.

```sh
git clone https://github.com/Nerqiva/rclonex.git
cd rclonex
go build -o rclonex .
sudo install -m 0755 rclonex /usr/local/bin/rclonex
rclonex version
```

`make` builds the same binary. `archive extract` needs the 7-Zip library beside
the binary: `libc7zip.so` on Linux, `libc7zip.dylib` on macOS, and `c7zip.dll`
on Windows. Set `RCLONE_7ZIP_LIB` to the library path if you keep it elsewhere.
Release archives for Linux amd64 and arm64 include the library. Other release
archives do not, so `archive extract` needs a library built for that platform.

`go install github.com/rclone/rclone@latest` installs upstream rclone, not
rclonex. The module path stays unchanged.

### Check the install

```console
rclonex version
rclonex archive extract --help
```

## Extract archives between remotes

`rclonex archive extract` reads an archive from a source and writes its entries
into a destination directory. The source and the destination can each be local
or remote. rclonex never downloads the archive to local disk and creates no
mount.

```console
rclonex archive extract remote:archive.zip dest:extracted
```

### Formats

The bundled 7-Zip engine detects the format from the archive name.

| Format | How it reads | Notes |
| ------ | ------------ | ----- |
| ZIP | Random access through the ranged read cache | `--archive-window-size` limits the cache |
| TAR, TAR.GZ, and other compressed TAR variants | Single pass, sequential | Modtimes and directory entries are preserved |
| RAR and RAR5 | Streamed through the 7-Zip engine | Solid archives work. Use `--archive-password` for encrypted archives |
| 7z | Random access through the ranged read cache | Use `--archive-password` for encrypted archives |
| ISO9660 (`.iso`) | Random access through the ranged read cache | Rock Ridge and Joliet names work. The format has no checksums |
| Multi-volume RAR (`.part1.rar`, `.part2.rar`, or old-style `.rar` and `.r00`) | Volumes stream in order | Point at the first volume. Password applies to the whole set |
| Split 7z (`.7z.001`, `.7z.002`, ...) | Volumes read through ranged reads in order | Start at `.001` and keep the volumes contiguous |

Other formats the 7-Zip engine reads, such as CAB, CPIO, and AR, use the same
ranged read cache when the format needs random access.

Spanned or multi-disk ZIPs and multi-part TAR archives are not supported. They
fail with an explicit error.

### Examples

```console
# Extract a ZIP from a remote to a remote
rclonex archive extract remote:archive.zip dest:extracted

# Multi-volume RAR, starting at the first volume
rclonex archive extract remote:mv.part1.rar dest:extracted
rclonex archive extract remote:oldname.rar dest:extracted

# Split 7z, starting at the .001 file
rclonex archive extract remote:split.7z.001 dest:extracted

# Encrypted RAR or 7z, including multi-volume sets
rclonex archive extract --archive-password 's3cret' remote:enc.rar dest:extracted

# Extract only some files
rclonex archive extract --include "docs/**" remote:archive.zip dest:extracted

# Shrink the cache, or disable it
rclonex archive extract --archive-window-size 4194304 remote:archive.zip dest:extracted
rclonex archive extract --archive-window-size 0 remote:archive.zip dest:extracted
```

### Flags added by rclonex

| Flag | Default | Meaning |
| ----- | ------- | ------- |
| `--archive-password` | empty | Password for encrypted RAR and 7z archives, including multi-volume sets |
| `--archive-window-size` | `16777216` (16 MiB) | Ranged read cache size in bytes. Smaller values cut peak memory for TAR, store ZIP, ISO, CAB, CPIO, and AR. `0` fetches only the requested span and can slow ZIP. Native 7z and RAR memory comes from the 7-Zip dictionary, not this flag |
| `--archive-skip-existing` | `true` | Skip an entry when the destination already holds an object of the same size. Set it to `false` to extract over existing files |

Upstream flags such as `--include`, `--exclude`, `--dry-run`, `--stats`, and
`--progress` work as documented in rclone. See `rclonex archive extract --help`
for the full option list.

### Guarantees and limits

- No local staging. Random access formats use a sliding window of ranged
  reads. Single pass formats stream.
- Verified ranged reads. A remote must return the exact number of bytes
  requested. A remote that ignores the range request fails with
  `remote does not appear to support range reads` instead of serving bad data.
- Bounded cache memory. `--archive-window-size` caps the ranged read cache.
  With `0`, each read fetches only its requested span and retains nothing.
  The 7-Zip dictionary is separate. For 7z and RAR5, budget the dictionary
  size plus 35 to 45 MiB.
- Integrity checks. The 7-Zip engine checks format checksums where the format
  has them. rclonex also compares each extracted entry's byte count with the
  archive header and removes partial files on mismatch. ISO9660 has no
  checksums, so rclonex checks only byte counts there.
- Clear password errors. A missing or wrong password for an encrypted 7z
  archive produces an error that names `--archive-password`.
- One transfer per archive, plus per-file transfers for extracted entries.
  A multi-volume set is sized to the sum of its volumes.
- rclonex sanitizes entry names against path traversal, the same way upstream
  rclone does.
- Extraction stops at the first failing entry.

## Fork details

- The binary is named `rclonex`.
- Releases use daily CalVer tags such as `v2026.11.28.3-alpha`. The release
  job in `.github/workflows/rclonex.yml` bumps `VERSION` and
  `fs/versiontag.go` on pushes to `main`.
- The workflow builds each release from a `release/<tag>` branch. It publishes
  tags with a suffix such as `-alpha` as pre-releases, and the install script
  selects the newest pre-release.
- To rebase, run `git fetch upstream && git rebase upstream/master main`, then
  `go test -short -timeout 20m ./...`.
- Report rclonex bugs at
  [Nerqiva/rclonex/issues](https://github.com/Nerqiva/rclonex/issues). Report
  bugs in other rclone features to the upstream rclone project.

## Credits and license

rclonex uses rclone and many other open source projects. Thanks to each project
and its community. This repo preserves their copyright notices and license
terms.

rclone uses the MIT license. The upstream maintainer and contributors keep the
copyright to the rclone code. The license in [COPYING](COPYING) and all upstream
copyright notices stay unchanged.

Archive extraction uses the 7-Zip engine from the 7-Zip and p7zip projects.
The bundled libraries have their own licenses, including LGPL 2.1 and the
7-Zip extra terms. Their notices and license texts are in
`third_party/sevenzip-go/NOTICE.md`, `third_party/sevenzip-go/licenses/`, and
the release archives.

The complete list of Go modules is in `go.mod` and `go.sum`. Each module keeps
its license upstream. Bundled third party code is in `third_party/`.

The rclonex changes are copyright 2026 the rclonex contributors and use the same
MIT license. rclonex is not an official rclone release, and the rclone project
does not endorse it.
