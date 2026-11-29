# rclonex roadmap and task tracking

rclonex is a public fork of rclone/rclone whose only
functional change is an extended `rclonex archive extract` with streaming remote-to-remote
archive extraction. This file tracks the work items. Tasks are tracked in this file and referenced from commits.

## Task list

| ID | Task | Status | Commit |
|----|------|--------|--------|
| T1 | Fork bootstrap: public repo, Calver version, binary renamed `rclonex`, CI (`rclonex.yml`), fork notes | done | 66bd982fc |
| T2 | Windowed verified range-read cache for random-access formats (ZIP, 7z); no silent fallback when remote ignores Range | done | 6bc6d9c7e |
| T3 | Extraction hardening: per-entry integrity check (extracted bytes vs declared size, partial file removed on mismatch), `--archive-password`, `--archive-continue-on-error`, `--archive-window-size`, context-scoped options | done | 6bc6d9c7e |
| T4 | Multi-volume RAR/RAR5 streamed from remotes (rardecode `Name`+`FS` over the source remote, new and old volume naming) | done | 81cc2faa5 |
| T5 | Multi-volume 7z (`.7z.001` split volumes) via the 7-Zip multi-volume callback over ranged remote reads | done | 81cc2faa5 |
| T6 | Test fixtures + integration tests for all six formats, encrypted and multi-volume variants, corrupt-archive and range-ignoring remotes | done | 6bc6d9c7e + 81cc2faa5 |
| T7 | Documentation: fork/design notes, updated `archive extract` page, rebase guide, resource/limits discussion | done | this commit |
| T8 | CI: full-suite regression on push, memory-bounded extraction test job, release workflow wiring (Calver tag → release branch → binaries + checksums) | pending | — |
| T9 | First daily-Calver alpha release `v2026.11.27.1-alpha` from `release/v2026.11.27.1-alpha` (release branch per version; version bumped by the workflow) | pending | — |
| T10 | ISO9660 extraction (Rock Ridge/Joliet long names) via go-diskfs over the windowed range-read cache | done | this commit |
| T11 | RAR4 recovery fallback via a pinned local go-unarr fork, enabled on native linux/amd64 and linux/arm64 releases (`CGO_ENABLED=1 -tags unarr`); built-in decoder stays primary | done | this commit |

T11 adds a RAR4-only second decoder. The built-in rardecode decoder remains
authoritative; unarr is tried only when it reports a classified decoder
failure (for example `ErrBadFileChecksum`), never for remote I/O, destination
I/O, permission, cancellation or infrastructure errors. The fallback reads
ranged windows from the same remote object, streams entries through the
existing `Rcat` output path, and removes files it uploaded if it fails too.
Other release targets keep `CGO_ENABLED=0`, including Termux.

## Requirements coverage

- **ZIP, TAR, TAR.GZ, RAR, RAR5, 7z (incl. multi-volume), ISO9660**: TAR end-to-end verified by tests; ZIP/7z/RAR fixtures committed; multi-volume via T4/T5, listed as one archive by `archive list`; ISO9660 via T10 (Rock Ridge/Joliet long names, `.rclonelink` symlinks with `--links`).
- **Read directly from remotes, no mounting, no local staging**: extraction path never writes the archive to disk; random-access formats use ranged opens; single-pass formats stream.
- **Streamed extraction to destination remotes**: `operations.Rcat` streams the decoded entry to the destination; no full entry buffered (rely on decoder buffering).
- **RAM/storage minimization**: sliding-window cache (default 16 MiB) for random-access formats; hard fetch verification avoids giant spurious buffers; `--archive-window-size 0` available.
- **Random access / solid archives**: ZIP and 7z solid extraction via `io.ReaderAt` + `io.Seeker` over the windowed reader.
- **Progress reporting**: one transfer for the source archive, sized to the sum of all volumes in a multi-volume set, plus per-file transfers created by `Rcat`; `--stats`/`--progress` work unchanged.
- **Integrity**: decoder CRCs/checksums (ZIP CRC32, RAR CRC, 7z CRC, tar header checksum) + extracted-byte-count cross-check per entry + range-read exactness verification + `Rcat` short-write detection; partial files removed on mismatch. (ISO9660 carries no checksums — entries are verified by byte count only. Per-entry uploaded hashes are whatever the destination rclone does by default.)
- **Error handling**: corrupt archives fail with decoder errors; range-ignoring remotes fail with `errRangeNotSupported`-wrapped messages; missing RAR/7z volumes fail with explicit errors; unsupported spanned ZIP / multi-part TAR are rejected with clear messages (documented).
- **Resource limits**: `--bwlimit` and `--low-level-retries` flow through unchanged; window cache bounds RAM; one fetch in flight (decoders are single-threaded); destination upload honors `--buffer-size` as before.
- **Never silently fall back to downloading locally**: enforced by construction — there is no local-staging code path; a remote that can't serve exactly the requested range fails the extraction.
- **Attribution/license**: `COPYING` unchanged; README fork notes; upstream file modifications kept minimal (`extract.go`, `versiontag.go`, `Makefile`, `README.md`, `VERSION`).

## Known limitations (documented in the command help and fork docs)

- Spanned/multi-disk ZIPs and multi-part TAR archives (`.tar.gz.001`) are not supported (upstream decoders don't support them either) — explicit error, no fallback.
- 7z multi-volume requires the volumes to be named `base.7z.001`, `base.7z.002`, ... contiguous from `.001`.
- RAR multi-volume requires sibling volumes of the first volume to share the directory prefix; extraction is decoded by the 7-Zip multi-volume callback, listing opens volumes on the remote by name.
- Writes never happen to the source; destination directories are created as upstream rclone does.

## Release process

1. Merge current work to `main`.
2. The `version` job computes the next daily CalVer from existing tags, bumps `VERSION` and `fs/versiontag.go`, and commits `chore(release): <version> [skip ci]`.
3. The workflow builds the bumped commit for `linux/windows/darwin` (amd64/arm64/386), attaches SHA256 checksums, creates the alpha prerelease and tag, and force-copies `main` to `release/<version>` (one release branch per version).
4. Runs triggered by the release commit skip the workflow, so the bump cannot loop; re-runs on a version tag refresh assets only.
5. Known gap: releases via `gh` CLI may hit the same token permission issue as issues/PRs — if so, binaries/checksums are still produced as workflow artifacts and the release is created manually.
