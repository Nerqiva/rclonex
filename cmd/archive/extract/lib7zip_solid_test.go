//go:build cgo && !plan9

package extract

import (
	"bytes"
	"context"
	"io"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/itchio/sevenzip-go/sz"
	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/operations"
	"github.com/stretchr/testify/require"
)

type readerAtCloser struct {
	r io.ReaderAt
}

func (c readerAtCloser) ReadAt(p []byte, off int64) (int, error) { return c.r.ReadAt(p, off) }

func (c readerAtCloser) Close() error { return nil }

func openSolidFixture(t *testing.T) ([]byte, *sz.InStream, *sz.Archive, *sz.Lib) {
	t.Helper()
	lib, err := lib7zipLibrary()
	require.NoError(t, err)
	data, err := os.ReadFile("testdata/solid.7z")
	require.NoError(t, err)
	in, err := sz.NewInStream(readerAtCloser{r: bytes.NewReader(data)}, "7z", int64(len(data)))
	require.NoError(t, err)
	in.Stats = &sz.ReadStats{}
	archive, err := lib.OpenArchiveEx(in, "", true)
	require.NoError(t, err)
	return data, in, archive, lib
}

func solidCollectHandler(mu *sync.Mutex, got map[string][]byte, modTimes map[string]time.Time, skip map[string]bool) entryHandler {
	return func(nameInArchive string, size int64, modTime time.Time, isDir bool, open func() (io.ReadCloser, error)) error {
		if isDir {
			return nil
		}
		if skip != nil && skip[nameInArchive] {
			return nil
		}
		r, err := open()
		if err != nil {
			return err
		}
		data, err := io.ReadAll(r)
		if err != nil {
			_ = r.Close()
			return err
		}
		_ = r.Close()
		mu.Lock()
		got[nameInArchive] = data
		modTimes[nameInArchive] = modTime
		mu.Unlock()
		return nil
	}
}

func TestLib7zipSolidArchiveSingleSourcePass(t *testing.T) {
	if _, err := lib7zipLibrary(); err != nil {
		t.Skipf("lib7zip engine unavailable: %v", err)
	}

	data, in, archive, lib := openSolidFixture(t)
	defer in.Free()
	defer archive.Free()
	defer archive.Close()
	sourceSize := int64(len(data))

	in.Stats.Reads = nil

	var mu sync.Mutex
	got := map[string][]byte{}
	modTimes := map[string]time.Time{}
	args := lib7zipArgs{
		ctx:     context.Background(),
		srcFile: "solid.7z",
		handle:  solidCollectHandler(&mu, got, modTimes, nil),
	}
	require.NoError(t, extractItems(args, lib, archive, 0))

	require.Equal(t, "hello rclonex\n", string(got["hello.txt"]))
	require.Equal(t, "the quick brown fox jumps over the lazy dog\n", string(got["payload.txt"]))
	require.Equal(t, "nested content here\n", string(got["sub/dir/nested.txt"]))
	require.Equal(t, "second file in subdirectory\n", string(got["sub/second.txt"]))
	require.Len(t, got["big.txt"], 3000)
	for _, name := range []string{"hello.txt", "payload.txt", "sub/dir/nested.txt", "sub/second.txt", "big.txt"} {
		require.False(t, modTimes[name].IsZero(), "modtime of %q", name)
	}

	var totalRead int64
	for _, op := range in.Stats.Reads {
		totalRead += op.Size
	}
	require.LessOrEqual(t, totalRead, sourceSize+sourceSize/4,
		"solid archive source re-read: reads=%d totalRead=%d sourceSize=%d", len(in.Stats.Reads), totalRead, sourceSize)
}

func TestLib7zipSolidArchiveFilter(t *testing.T) {
	if _, err := lib7zipLibrary(); err != nil {
		t.Skipf("lib7zip engine unavailable: %v", err)
	}

	_, in, archive, lib := openSolidFixture(t)
	defer in.Free()
	defer archive.Free()
	defer archive.Close()

	var mu sync.Mutex
	got := map[string][]byte{}
	modTimes := map[string]time.Time{}
	args := lib7zipArgs{
		ctx:     context.Background(),
		srcFile: "solid.7z",
		handle:  solidCollectHandler(&mu, got, modTimes, map[string]bool{"payload.txt": true, "big.txt": true}),
	}
	require.NoError(t, extractItems(args, lib, archive, 0))

	require.Equal(t, "hello rclonex\n", string(got["hello.txt"]))
	require.Equal(t, "nested content here\n", string(got["sub/dir/nested.txt"]))
	require.Equal(t, "second file in subdirectory\n", string(got["sub/second.txt"]))
	_, ok := got["payload.txt"]
	require.False(t, ok, "filtered-out entry extracted")
	_, ok = got["big.txt"]
	require.False(t, ok, "filtered-out entry extracted")
}

func TestLib7zipSolidArchiveShortEntry(t *testing.T) {
	if _, err := lib7zipLibrary(); err != nil {
		t.Skipf("lib7zip engine unavailable: %v", err)
	}

	data, err := os.ReadFile("testdata/solid.7z")
	require.NoError(t, err)
	data[60] ^= 0xff

	ctx := context.Background()
	src := memoryFs(t, "src")
	dst := memoryFs(t, "dst")
	_, err = rcatSolid(t, ctx, src, data)
	require.NoError(t, err)
	err = ArchiveExtract(ctx, dst, "", src, "solid.7z", DefaultExtractOptions())
	require.Error(t, err)
	require.Contains(t, err.Error(), "archive may be corrupt")
}

func rcatSolid(t *testing.T, ctx context.Context, src fs.Fs, data []byte) (fs.Object, error) {
	t.Helper()
	return operations.Rcat(ctx, src, "solid.7z", io.NopCloser(bytes.NewReader(data)), time.Unix(1735689600, 0).UTC(), nil)
}
