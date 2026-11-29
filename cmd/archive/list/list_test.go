//go:build !plan9

package list

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"github.com/mholt/archives"
	_ "github.com/rclone/rclone/backend/memory"
	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/accounting"
	"github.com/rclone/rclone/fs/operations"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var listMemoryFsCounter int64

func listMemoryFs(t *testing.T) fs.Fs {
	t.Helper()
	listMemoryFsCounter++
	f, err := fs.NewFs(context.Background(), fmt.Sprintf(":memory:list-%d", listMemoryFsCounter))
	require.NoError(t, err)
	return f
}

func TestArchiveListVolumeSet(t *testing.T) {
	for _, tc := range []struct {
		name    string
		first   string
		volumes []string
		setName string
	}{
		{
			name:    "7z",
			first:   "mv-multivolume.7z.001",
			volumes: []string{"mv-multivolume.7z.001", "mv-multivolume.7z.002", "mv-multivolume.7z.003"},
			setName: "mv-multivolume.7z",
		},
		{
			name:    "rar",
			first:   "mv-multivolume.part1.rar",
			volumes: []string{"mv-multivolume.part1.rar", "mv-multivolume.part2.rar", "mv-multivolume.part3.rar"},
			setName: "mv-multivolume.rar",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			src := listMemoryFs(t)
			var wantSize int64
			for _, name := range tc.volumes {
				data, err := os.ReadFile("../extract/testdata/" + name)
				require.NoError(t, err)
				wantSize += int64(len(data))
				_, err = operations.Rcat(ctx, src, name, io.NopCloser(bytes.NewReader(data)), time.Unix(1735689600, 0).UTC(), nil)
				require.NoError(t, err)
			}

			group := "list-set-" + tc.name
			listCtx := accounting.WithStatsGroup(ctx, group)
			stats := accounting.NewStatsGroup(listCtx, group)
			got := map[string]bool{}
			err := ArchiveList(listCtx, src, tc.first, func(ctx context.Context, f archives.FileInfo) error {
				got[f.NameInArchive] = true
				return nil
			})
			require.NoError(t, err)
			assert.True(t, got["hello.txt"])
			assert.True(t, got["payload.bin"])
			assert.True(t, got["sub/dir/nested.txt"])

			snaps := stats.Transferred()
			var found *accounting.TransferSnapshot
			for i := range snaps {
				if snaps[i].Name == tc.setName {
					found = &snaps[i]
				}
			}
			require.NotNil(t, found, "expected a transfer for the whole volume set")
			assert.Equal(t, wantSize, found.Size)
			assert.Greater(t, found.Bytes, int64(0))
		})
	}
}
