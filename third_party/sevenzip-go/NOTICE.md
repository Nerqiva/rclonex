# lib7zip notices

The cgo binding in this directory is the NyaMisty fork of `github.com/itchio/sevenzip-go` (MIT). `build-libs.sh` downloads NyaMisty/libc7zip (MIT) and the 7-Zip 26.06 source (7-Zip LGPL 2.1 plus the 7-Zip extra terms), then builds `libc7zip.so` from libc7zip and `7z.so` from the 7-Zip source.

The `linux/amd64` release archive bundles these dynamically linked LGPL components. Full licence texts are in `licenses/`. The corresponding source for the exact versions used is available from https://github.com/NyaMisty/libc7zip (tag v1.8.0) and from the 7-Zip 26.06 source archive that `build-libs.sh` downloads during configuration. You may modify and relink the libraries; `build-libs.sh` reproduces the build used for the release.

The 7-Zip RAR codec has extra terms that restrict its use. The `7z.so` built by `build-libs.sh` includes RAR decoders.
