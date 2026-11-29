This command downloads the latest release of rclonex from
[GitHub](https://github.com/Nerqiva/rclonex/releases) and replaces the
currently running binary. The download is verified against the
`checksums.txt` file published alongside the release.

rclonex releases are prereleases tagged like `v2026.11.28.2-alpha`. The
command lists the releases on GitHub and selects the newest one. It downloads
the archive built for your OS and CPU, `rclonex_<goos>_<goarch>.tar.gz`, or
`rclonex_windows_<goarch>.zip` on Windows. The archive contains the `rclonex`
binary, or `rclonex.exe` on Windows.

Without flags, the newest release is installed. You can check what would be
installed with `--check`: with no other flags it compares the installed
version with the newest release; with other flags it reports which version
and path the update would use. Omit `--check` to perform the update.

The `--version VER` flag installs a specific release tag, with or without the
leading `v`, instead of the newest one.

rclonex publishes no `.deb` or `.rpm` packages, so `--package deb` and
`--package rpm` return an error. The default `--package zip` updates only the
executable.

Upon successful update rclonex prints a message that contains the previous
version number. You will need it if you later decide to revert the update.
Then note the previous version and run `rclonex selfupdate --version OLDVER`.
A locally built rclonex reports a version ending in `-DEV`; such a build
cannot be distributed and must be rebuilt instead.

`selfupdate` refuses to update if it would discard the mount FUSE capability
of the running binary.

Note: Windows forbids deletion of a currently running executable, so this
command renames the old binary to `rclonex.old.exe` upon success.
