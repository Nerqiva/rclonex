//go:build !plan9

package extract

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/rclone/rclone/backend/memory"
	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/hash"
	"github.com/rclone/rclone/fs/operations"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	fs.SetLogger(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	t.Cleanup(func() { fs.SetLogger(slog.Default().Handler()) })
	ci := fs.GetConfig(context.Background())
	oldLevel := ci.LogLevel
	t.Cleanup(func() { ci.LogLevel = oldLevel })
	ci.LogLevel = fs.LogLevelDebug
	return &buf
}

type stubRemoveObject struct {
	fs.Object
	removeErr error
}

func (o *stubRemoveObject) Remove(context.Context) error { return o.removeErr }

func (o *stubRemoveObject) String() string { return "stubRemoveObject" }

func TestRemovePartialLogsWarning(t *testing.T) {
	ctx := context.Background()

	t.Run("remove failure warns", func(t *testing.T) {
		buf := captureLog(t)
		removePartial(ctx, "partial.txt", &stubRemoveObject{removeErr: errors.New("remove failed")})
		log := buf.String()
		assert.Contains(t, log, "level=WARN")
		assert.Contains(t, log, "Failed to remove incomplete")
		assert.Contains(t, log, "partial.txt")
		assert.Contains(t, log, "remove failed")
	})

	t.Run("nil object logs nothing", func(t *testing.T) {
		buf := captureLog(t)
		removePartial(ctx, "partial.txt", nil)
		assert.Empty(t, buf.String())
	})

	t.Run("missing object logs nothing", func(t *testing.T) {
		buf := captureLog(t)
		removePartial(ctx, "partial.txt", &stubRemoveObject{removeErr: fs.ErrorObjectNotFound})
		assert.Empty(t, buf.String())
	})
}

func TestDestPath(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		dstDir   string
		expected string
		wantErr  bool
	}{
		{
			name:     "sanitized name returned",
			input:    "./subdir/file.txt",
			expected: "subdir/file.txt",
		},
		{
			name:     "joined onto destination directory",
			input:    "file.txt",
			dstDir:   "safe/prefix",
			expected: "safe/prefix/file.txt",
		},
		{
			name:     "archive root entry skipped",
			input:    "./",
			expected: "",
		},
		{
			name:    "leading dot-dot rejected",
			input:   "../etc/passwd",
			wantErr: true,
		},
		{
			name:    "interior dot-dot rejected with destination",
			input:   "dir/../../escaped.txt",
			dstDir:  "safe/prefix",
			wantErr: true,
		},
		{
			name:    "backslash dot-dot rejected",
			input:   `..\escaped.txt`,
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := destPath(tc.input, tc.dstDir)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.expected, got)
		})
	}
}

type testArchiveEntry struct {
	name    string
	data    []byte
	dir     bool
	modTime time.Time
}

func testArchiveEntries() []testArchiveEntry {
	mt := time.Unix(1735689600, 0).UTC() // 2025-01-01T00:00:00Z
	mt2 := time.Unix(1735776000, 0).UTC()
	mt3 := time.Unix(1735862400, 0).UTC()
	payload := make([]byte, 0, 256*64)
	for i := 0; i < 256*64; i++ {
		payload = append(payload, byte(i%256))
	}
	return []testArchiveEntry{
		{name: "hello.txt", data: []byte("hello rclonex\n"), modTime: mt},
		{name: "payload.bin", data: payload, modTime: mt2},
		{name: "sub/", dir: true, modTime: mt3},
		{name: "sub/dir/", dir: true, modTime: mt3},
		{name: "sub/dir/nested.txt", data: []byte("nested rclonex\n"), modTime: mt3},
	}
}

func makeZip(t *testing.T, entries []testArchiveEntry) []byte {
	t.Helper()
	buf := &bytes.Buffer{}
	zw := zip.NewWriter(buf)
	for _, e := range entries {
		if e.dir {
			_, err := zw.Create(e.name)
			require.NoError(t, err)
			continue
		}
		hdr := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		hdr.Modified = e.modTime
		w, err := zw.CreateHeader(hdr)
		require.NoError(t, err)
		_, err = w.Write(e.data)
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

func makeTarGz(t *testing.T, entries []testArchiveEntry) []byte {
	t.Helper()
	buf := &bytes.Buffer{}
	gw := gzip.NewWriter(buf)
	tw := tar.NewWriter(gw)
	for _, e := range entries {
		if e.dir {
			require.NoError(t, tw.WriteHeader(&tar.Header{
				Name:     e.name,
				Typeflag: tar.TypeDir,
				Mode:     0o755,
				ModTime:  e.modTime,
			}))
			continue
		}
		require.NoError(t, tw.WriteHeader(&tar.Header{
			Name:     e.name,
			Typeflag: tar.TypeReg,
			Mode:     0o644,
			Size:     int64(len(e.data)),
			ModTime:  e.modTime,
		}))
		_, err := tw.Write(e.data)
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, gw.Close())
	return buf.Bytes()
}

func checkExtracted(t *testing.T, ctx context.Context, dst fs.Fs, entries []testArchiveEntry) {
	t.Helper()
	found := 0
	for _, e := range entries {
		if e.dir {
			continue
		}
		obj, err := dst.NewObject(ctx, e.name)
		require.NoError(t, err, "entry %q", e.name)
		in, err := obj.Open(ctx)
		require.NoError(t, err)
		got, err := io.ReadAll(in)
		require.NoError(t, err)
		require.NoError(t, in.Close())
		assert.Equal(t, e.data, got, "entry %q", e.name)
		mt := obj.ModTime(ctx)
		assert.Equal(t, e.modTime.Unix(), mt.Unix(), "entry %q modtime", e.name)
		found++
	}
	assert.Greater(t, found, 0)
}

func TestArchiveExtractZip(t *testing.T) {
	requireLib7zip(t)
	ctx := context.Background()
	src := memoryFs(t, "src")
	dst := memoryFs(t, "dst")
	entries := testArchiveEntries()

	_, err := operations.Rcat(ctx, src, "archive.zip", io.NopCloser(bytes.NewReader(makeZip(t, entries))), time.Unix(1735689600, 0).UTC(), nil)
	require.NoError(t, err)

	logBuf := captureLog(t)
	require.NoError(t, ArchiveExtract(ctx, dst, "", src, "archive.zip", DefaultExtractOptions()))
	checkExtracted(t, ctx, dst, entries)
	assert.Contains(t, logBuf.String(), "Extracting hello.txt")
	assert.Contains(t, logBuf.String(), "object=archive.zip")
	assert.Contains(t, logBuf.String(), "Extracted 3 files")
}

func TestArchiveExtractZipWindowSizeZero(t *testing.T) {
	requireLib7zip(t)
	ctx := context.Background()
	src := memoryFs(t, "src")
	dst := memoryFs(t, "dst")
	entries := testArchiveEntries()

	_, err := operations.Rcat(ctx, src, "archive.zip", io.NopCloser(bytes.NewReader(makeZip(t, entries))), time.Unix(1735689600, 0).UTC(), nil)
	require.NoError(t, err)

	require.NoError(t, ArchiveExtract(ctx, dst, "", src, "archive.zip", ExtractOptions{WindowSize: 0}))
	checkExtracted(t, ctx, dst, entries)
}

func TestArchiveExtractSkipExistingSameSize(t *testing.T) {
	requireLib7zip(t)
	ctx := context.Background()
	src := memoryFs(t, "src")
	dst := memoryFs(t, "dst")
	entries := testArchiveEntries()
	mt := time.Unix(1735689600, 0).UTC()

	_, err := operations.Rcat(ctx, src, "archive.zip", io.NopCloser(bytes.NewReader(makeZip(t, entries))), mt, nil)
	require.NoError(t, err)

	hello := entries[0]
	placeholder := strings.Repeat("X", len(hello.data))
	_, err = operations.Rcat(ctx, dst, hello.name, io.NopCloser(strings.NewReader(placeholder)), mt, nil)
	require.NoError(t, err)

	logBuf := captureLog(t)
	err = ArchiveExtract(ctx, dst, "", src, "archive.zip", ExtractOptions{WindowSize: defaultWindowSize, SkipExisting: true})
	require.NoError(t, err)
	assert.Contains(t, logBuf.String(), "Skipping existing hello.txt")

	obj, err := dst.NewObject(ctx, hello.name)
	require.NoError(t, err)
	in, err := obj.Open(ctx)
	require.NoError(t, err)
	got, err := io.ReadAll(in)
	require.NoError(t, err)
	require.NoError(t, in.Close())
	assert.Equal(t, placeholder, string(got), "same-size entry must be left untouched")

	_, err = dst.NewObject(ctx, "payload.bin")
	require.NoError(t, err, "other entries must still be extracted")
}

func TestArchiveExtractSkipExistingSizeMismatch(t *testing.T) {
	requireLib7zip(t)
	ctx := context.Background()
	src := memoryFs(t, "src")
	dst := memoryFs(t, "dst")
	entries := testArchiveEntries()
	mt := time.Unix(1735689600, 0).UTC()

	_, err := operations.Rcat(ctx, src, "archive.zip", io.NopCloser(bytes.NewReader(makeZip(t, entries))), mt, nil)
	require.NoError(t, err)

	_, err = operations.Rcat(ctx, dst, entries[0].name, io.NopCloser(strings.NewReader("short")), mt, nil)
	require.NoError(t, err)

	err = ArchiveExtract(ctx, dst, "", src, "archive.zip", ExtractOptions{WindowSize: defaultWindowSize, SkipExisting: true})
	require.NoError(t, err)
	checkExtracted(t, ctx, dst, entries)
}

func TestArchiveExtractTarGz(t *testing.T) {
	requireLib7zip(t)
	ctx := context.Background()
	src := memoryFs(t, "src")
	dst := memoryFs(t, "dst")
	entries := testArchiveEntries()

	_, err := operations.Rcat(ctx, src, "archive.tar.gz", io.NopCloser(bytes.NewReader(makeTarGz(t, entries))), time.Unix(1735689600, 0).UTC(), nil)
	require.NoError(t, err)

	require.NoError(t, ArchiveExtract(ctx, dst, "", src, "archive.tar.gz", DefaultExtractOptions()))
	checkExtracted(t, ctx, dst, entries)
}

func TestArchiveExtractCorruptZip(t *testing.T) {
	requireLib7zip(t)
	ctx := context.Background()
	src := memoryFs(t, "src")
	dst := memoryFs(t, "dst")
	entries := testArchiveEntries()
	data := makeZip(t, entries)

	_, err := operations.Rcat(ctx, src, "corrupt.zip", io.NopCloser(bytes.NewReader(data[:len(data)/2])), time.Unix(1735689600, 0).UTC(), nil)
	require.NoError(t, err)

	logBuf := captureLog(t)
	err = ArchiveExtract(ctx, dst, "", src, "corrupt.zip", DefaultExtractOptions())
	assert.Error(t, err)
	assert.NotContains(t, logBuf.String(), "Extracted ")
}

type rangeIgnoringFs struct {
	data []byte
}

func (f *rangeIgnoringFs) Name() string             { return "rangeignore" }
func (f *rangeIgnoringFs) Root() string             { return "" }
func (f *rangeIgnoringFs) String() string           { return "rangeIgnoring fs" }
func (f *rangeIgnoringFs) Precision() time.Duration { return time.Nanosecond }
func (f *rangeIgnoringFs) Hashes() hash.Set         { return hash.NewHashSet() }
func (f *rangeIgnoringFs) Features() *fs.Features   { return &fs.Features{} }
func (f *rangeIgnoringFs) List(ctx context.Context, dir string) (fs.DirEntries, error) {
	return nil, fs.ErrorDirNotFound
}
func (f *rangeIgnoringFs) Put(ctx context.Context, in io.Reader, src fs.ObjectInfo, options ...fs.OpenOption) (fs.Object, error) {
	return nil, errors.New("not implemented")
}
func (f *rangeIgnoringFs) Mkdir(ctx context.Context, dir string) error { return nil }
func (f *rangeIgnoringFs) Rmdir(ctx context.Context, dir string) error {
	return errors.New("not implemented")
}

func (f *rangeIgnoringFs) NewObject(ctx context.Context, remote string) (fs.Object, error) {
	if remote != "archive.zip" {
		return nil, fs.ErrorObjectNotFound
	}
	return &rangeIgnoringObject{data: f.data}, nil
}

func TestArchiveExtractRangeNotSupported(t *testing.T) {
	requireLib7zip(t)
	ctx := context.Background()
	src := &rangeIgnoringFs{data: makeZip(t, testArchiveEntries())}
	dst := memoryFs(t, "dst")

	err := ArchiveExtract(ctx, dst, "", src, "archive.zip", DefaultExtractOptions())
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "range")
}

func TestArchiveExtractPassword(t *testing.T) {
	requireLib7zip(t)
	for _, name := range []string{"encrypted.7z", "encrypted-files.7z", "encrypted.rar"} {
		for _, tc := range []struct {
			name     string
			password string
			wantErr  bool
		}{
			{"no password", "", true},
			{"wrong password", "wrong", true},
			{"correct password", "rclonex", false},
		} {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				ctx := context.Background()
				src := memoryFs(t, "src")
				dst := memoryFs(t, "dst")
				archiveData, err := os.ReadFile("testdata/" + name)
				require.NoError(t, err)
				_, err = operations.Rcat(ctx, src, name, io.NopCloser(bytes.NewReader(archiveData)), time.Unix(1735689600, 0).UTC(), nil)
				require.NoError(t, err)

				err = ArchiveExtract(ctx, dst, "", src, name, ExtractOptions{Password: tc.password})
				if tc.wantErr {
					assert.Error(t, err)
					if strings.HasSuffix(name, ".7z") {
						assert.Contains(t, err.Error(), "--archive-password")
					}
					return
				}
				require.NoError(t, err)
				for _, e := range testArchiveEntries() {
					if e.dir {
						continue
					}
					obj, err := dst.NewObject(ctx, e.name)
					require.NoError(t, err)
					in, err := obj.Open(ctx)
					require.NoError(t, err)
					got, err := io.ReadAll(in)
					require.NoError(t, err)
					require.NoError(t, in.Close())
					assert.Equal(t, e.data, got, "entry %q", e.name)
				}
			})
		}
	}
}

func TestLib7zipSupportsPassword(t *testing.T) {
	for _, tc := range []struct {
		name string
		want bool
	}{
		{"archive.7z", true},
		{"archive.7z.001", true},
		{"archive.rar", true},
		{"archive.part1.rar", true},
		{"archive.r00", false},
		{"archive.zip", false},
		{"archive.tar.gz", false},
		{"archive.iso", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, lib7zipSupportsPassword(tc.name))
		})
	}
}
