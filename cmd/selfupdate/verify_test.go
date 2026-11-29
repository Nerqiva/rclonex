//go:build !noselfupdate

package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVerifyHashsumDownloaded(t *testing.T) {
	ctx := context.Background()
	archive := "rclonex_linux_amd64.tar.gz"
	hash := sha256.Sum256([]byte("archive data"))
	want := hex.EncodeToString(hash[:])
	sums := []byte("0000000000000000000000000000000000000000000000000000000000000000  install.sh\n" +
		want + "  " + archive + "\n")

	t.Run("Match", func(t *testing.T) {
		require.NoError(t, verifyHashsumDownloaded(ctx, sums, archive, hash[:]))
	})
	t.Run("HashMismatch", func(t *testing.T) {
		badHash := hash
		badHash[0] ^= 1
		err := verifyHashsumDownloaded(ctx, sums, archive, badHash[:])
		assert.ErrorContains(t, err, "archive hash mismatch")
	})
	t.Run("MissingName", func(t *testing.T) {
		err := verifyHashsumDownloaded(ctx, sums, "rclonex_windows_amd64.zip", hash[:])
		assert.ErrorContains(t, err, "unable to find hash")
	})
	t.Run("SingleSpaceSeparator", func(t *testing.T) {
		line := []byte(want + " " + archive + "\n")
		require.NoError(t, verifyHashsumDownloaded(ctx, line, archive, hash[:]))
	})
}
