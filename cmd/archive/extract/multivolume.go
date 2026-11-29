//go:build !plan9

package extract

import (
	"context"
	"errors"
	"fmt"
	"io"
	iofs "io/fs"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/accounting"
)

// sevenZipVolume is one volume of a multi-volume 7z archive. base is the
// cumulative offset of the volume within the concatenated stream.
type sevenZipVolume struct {
	obj  fs.Object
	size int64
	base int64
}

type archiveVolumeScheme struct {
	base string
	kind string
}

func detectArchiveVolumes(srcFile string) (archiveVolumeScheme, bool) {
	lower := strings.ToLower(srcFile)
	if strings.HasSuffix(lower, ".001") {
		return archiveVolumeScheme{base: srcFile[:len(srcFile)-len(".001")], kind: "7z"}, true
	}
	if !strings.HasSuffix(lower, ".rar") {
		return archiveVolumeScheme{}, false
	}
	base := srcFile[:len(srcFile)-len(".rar")]
	stem := path.Base(base)
	if i := strings.LastIndex(strings.ToLower(stem), ".part"); i >= 0 {
		if _, err := strconv.Atoi(stem[i+len(".part"):]); err == nil {
			return archiveVolumeScheme{base: path.Join(path.Dir(srcFile), stem[:i]), kind: "rar-part"}, true
		}
	}
	return archiveVolumeScheme{base: base, kind: "rar-old"}, true
}

func (v archiveVolumeScheme) name(i int) string {
	switch v.kind {
	case "7z":
		return fmt.Sprintf("%s.%03d", v.base, i)
	case "rar-part":
		return fmt.Sprintf("%s.part%d.rar", v.base, i)
	default:
		if i == 1 {
			return v.base + ".rar"
		}
		return fmt.Sprintf("%s.r%02d", v.base, i-2)
	}
}

func (v archiveVolumeScheme) setName() string {
	name := path.Base(v.base)
	if v.kind != "7z" {
		name += ".rar"
	}
	return name
}

// collectArchiveVolumes collects the volumes comprising the archive whose
// first volume is srcFile, in order. Supported names are <base>.NNN,
// <base>.partN.rar and <base>.rar with <base>.rNN companions. All volumes
// must report a known size. The list and total concatenated size are returned.
func collectArchiveVolumes(ctx context.Context, src fs.Fs, srcFile string) ([]sevenZipVolume, int64, error) {
	scheme, ok := detectArchiveVolumes(srcFile)
	if !ok {
		return nil, 0, fmt.Errorf("unrecognised multi-volume archive name %q", srcFile)
	}
	first, err := src.NewObject(ctx, scheme.name(1))
	if err != nil {
		return nil, 0, fmt.Errorf("failed to access first volume %q: %w", srcFile, err)
	}
	firstSize := first.Size()
	if firstSize < 0 {
		return nil, 0, fmt.Errorf("volume %q has unknown size", srcFile)
	}
	volumes := []sevenZipVolume{{obj: first, size: firstSize, base: 0}}
	total := firstSize
	for i := 2; ; i++ {
		if i > 9999 {
			return nil, 0, fmt.Errorf("volume set for %q grows past 9999 volumes", srcFile)
		}
		remote := scheme.name(i)
		obj, err := src.NewObject(ctx, remote)
		if errors.Is(err, fs.ErrorObjectNotFound) {
			if gapErr := archiveVolumeGap(ctx, src, scheme, remote, i); gapErr != nil {
				return nil, 0, gapErr
			}
			break
		}
		if err != nil {
			return nil, 0, fmt.Errorf("failed to stat volume %q: %w", remote, err)
		}
		size := obj.Size()
		if size < 0 {
			return nil, 0, fmt.Errorf("volume %q has unknown size", remote)
		}
		volumes = append(volumes, sevenZipVolume{obj: obj, size: size, base: total})
		total += size
	}
	return volumes, total, nil
}

// archiveVolumeGap turns a missing volume in the middle of a set into a
// named error. A later volume must be found by listing the directory before
// the gap can be told apart from the end of the set.
func archiveVolumeGap(ctx context.Context, src fs.Fs, scheme archiveVolumeScheme, missing string, next int) error {
	dir := path.Dir(scheme.base)
	if dir == "." {
		dir = ""
	}
	entries, err := src.List(ctx, dir)
	if err != nil {
		return nil
	}
	wanted := make(map[string]bool)
	for i := next + 1; i <= 9999; i++ {
		wanted[path.Base(scheme.name(i))] = true
	}
	for _, entry := range entries {
		obj, ok := entry.(fs.Object)
		if !ok {
			continue
		}
		if wanted[path.Base(obj.Remote())] {
			return fmt.Errorf("volume set for %q is missing volume %q (found %q)", scheme.base, missing, obj.Remote())
		}
	}
	return nil
}

func concatFetch(ctx context.Context, volumes []sevenZipVolume, acc *accounting.Transfer, options ...fs.OpenOption) rangeFetch {
	state := &concatState{
		ctx:     ctx,
		volumes: volumes,
		acc:     acc,
		options: options,
		readers: make([]*windowedReader, len(volumes)),
	}
	return func(ctx context.Context, off, want int64) (io.ReadCloser, error) {
		if off < 0 || want < 0 {
			return nil, fmt.Errorf("invalid fetch offset %d, want %d", off, want)
		}
		return &concatVolumesReader{state: state, pos: off, end: off + want}, nil
	}
}

type concatState struct {
	ctx     context.Context
	volumes []sevenZipVolume
	acc     *accounting.Transfer
	options []fs.OpenOption
	readers []*windowedReader
}

func (s *concatState) readerFor(i int) (*windowedReader, error) {
	if s.readers[i] == nil {
		r, err := newWindowedReader(s.ctx, s.volumes[i].obj, 0, s.acc, s.options...)
		if err != nil {
			return nil, err
		}
		r.name = s.volumes[i].obj.Remote()
		s.readers[i] = r
	}
	return s.readers[i], nil
}

// concatVolumesReader yields exactly the bytes in [pos, end) of the
// concatenated volume stream.
type concatVolumesReader struct {
	state *concatState
	pos   int64
	end   int64
}

func (r *concatVolumesReader) Read(p []byte) (int, error) {
	if r.pos >= r.end {
		return 0, io.EOF
	}
	if remaining := r.end - r.pos; int64(len(p)) > remaining {
		p = p[:remaining]
	}
	i := sort.Search(len(r.state.volumes), func(i int) bool {
		return r.state.volumes[i].base+r.state.volumes[i].size > r.pos
	})
	if i >= len(r.state.volumes) {
		return 0, io.EOF
	}
	v := r.state.volumes[i]
	local := r.pos - v.base
	if local+int64(len(p)) > v.size {
		p = p[:v.size-local]
	}
	wr, err := r.state.readerFor(i)
	if err != nil {
		return 0, err
	}
	n, err := wr.ReadAt(p, local)
	r.pos += int64(n)
	if err == nil && n > 0 {
		return n, nil
	}
	if err == nil {
		err = io.EOF
	}
	return n, err
}

// Close closes the reader; the per-volume readers hold no open handles.
func (r *concatVolumesReader) Close() error {
	return nil
}

type archiveSetReader struct{ *windowedReader }

func (r *archiveSetReader) Close() error { return nil }

// remoteFS exposes an rclonex Fs as an io/fs.FS so rardecode can open archive
// volumes by name. Missing volumes are reported as iofs.ErrNotExist so the
// decoder can detect the end of a set.
type remoteFS struct {
	ctx     context.Context
	f       fs.Fs
	acc     *accounting.Transfer
	options []fs.OpenOption
}

// Open opens the named volume on the remote.
func (r remoteFS) Open(name string) (iofs.File, error) {
	clean := path.Clean(name)
	switch {
	case clean == ".", strings.HasPrefix(clean, "/"), clean == "..", strings.HasPrefix(clean, "../"):
		return nil, &iofs.PathError{Op: "open", Path: name, Err: iofs.ErrInvalid}
	}
	obj, err := r.f.NewObject(r.ctx, clean)
	if err != nil {
		if errors.Is(err, fs.ErrorObjectNotFound) {
			return nil, &iofs.PathError{Op: "open", Path: name, Err: iofs.ErrNotExist}
		}
		return nil, &iofs.PathError{Op: "open", Path: name, Err: err}
	}
	rc, err := obj.Open(r.ctx, r.options...)
	if err != nil {
		return nil, &iofs.PathError{Op: "open", Path: name, Err: err}
	}
	if r.acc != nil {
		rc = r.acc.Account(r.ctx, rc)
	}
	return &remoteFile{ctx: r.ctx, name: path.Base(clean), obj: obj, rc: rc, size: obj.Size()}, nil
}

type remoteFile struct {
	ctx  context.Context
	name string
	obj  fs.Object
	rc   io.ReadCloser
	size int64
}

// Read reads bytes from the volume.
func (f *remoteFile) Read(p []byte) (int, error) { return f.rc.Read(p) }

// Close closes the volume.
func (f *remoteFile) Close() error { return f.rc.Close() }

// Stat returns the volume's file info.
func (f *remoteFile) Stat() (iofs.FileInfo, error) {
	if f.size < 0 {
		return nil, fmt.Errorf("volume %q has unknown size", f.name)
	}
	return remoteFileInfo{name: f.name, size: f.size, modTime: f.obj.ModTime(f.ctx)}, nil
}

type remoteFileInfo struct {
	name    string
	size    int64
	modTime time.Time
}

// Name returns the base name of the volume.
func (i remoteFileInfo) Name() string { return i.name }

// Size returns the size of the volume in bytes.
func (i remoteFileInfo) Size() int64 { return i.size }

// Mode returns the volume's mode.
func (i remoteFileInfo) Mode() iofs.FileMode { return 0o444 }

// ModTime returns the volume's modification time.
func (i remoteFileInfo) ModTime() time.Time { return i.modTime }

// IsDir reports whether the volume is a directory.
func (i remoteFileInfo) IsDir() bool { return false }

// Sys returns nil.
func (i remoteFileInfo) Sys() any { return nil }

// ArchiveSet is a multi-volume archive presented as one archive.
type ArchiveSet struct {
	// Reader reads the concatenated volumes as one ranged stream.
	Reader accounting.AccountReadAtSeeker
	// Transfer is sized to the whole set.
	Transfer *accounting.Transfer
	// VolumeFS opens individual volumes by name.
	VolumeFS iofs.FS
	// Name is the name of the set.
	Name string
	// Size is the total size of the volumes.
	Size int64
}

// OpenArchiveSet opens the volume set beginning at srcFile as one archive.
// ok is false when srcFile is not the first volume of a multi-volume set.
func OpenArchiveSet(ctx context.Context, src fs.Fs, srcFile string, options ...fs.OpenOption) (set ArchiveSet, ok bool, err error) {
	scheme, multi := detectArchiveVolumes(srcFile)
	if !multi {
		return set, false, nil
	}
	volumes, total, err := collectArchiveVolumes(ctx, src, srcFile)
	if err != nil {
		return set, true, fmt.Errorf("failed to collect the volume set for %q: %w", srcFile, err)
	}
	if len(volumes) < 2 {
		return set, false, nil
	}
	set.Name = scheme.setName()
	set.Size = total
	set.Transfer = accounting.Stats(ctx).NewTransferRemoteSize(set.Name, total, src, nil)
	set.VolumeFS = remoteFS{ctx: ctx, f: src, acc: set.Transfer, options: options}
	r := &archiveSetReader{windowedReader: newWindowedReaderFromFetch(ctx, total, 0, concatFetch(ctx, volumes, nil, options...))}
	r.name = set.Name
	acc := set.Transfer.Account(ctx, r)
	set.Reader, err = acc.WithReadAtSeeker()
	if err != nil {
		set.Transfer.Done(ctx, err)
		return ArchiveSet{}, true, err
	}
	return set, true, nil
}
