package version

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"testing"

	"github.com/rclone/rclone/cmd"
	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVersionWorksWithoutAccessibleConfigFile(t *testing.T) {
	// create temp config file
	tempFile, err := os.CreateTemp("", "unreadable_config.conf")
	assert.NoError(t, err)
	path := tempFile.Name()
	defer func() {
		err := os.Remove(path)
		assert.NoError(t, err)
	}()
	assert.NoError(t, tempFile.Close())
	if runtime.GOOS != "windows" {
		assert.NoError(t, os.Chmod(path, 0000))
	}
	// re-wire
	oldOsStdout := os.Stdout
	oldConfigPath := config.GetConfigPath()
	assert.NoError(t, config.SetConfigPath(path))
	os.Stdout = nil
	defer func() {
		os.Stdout = oldOsStdout
		assert.NoError(t, config.SetConfigPath(oldConfigPath))
	}()

	cmd.Root.SetArgs([]string{"version"})
	assert.NotPanics(t, func() {
		assert.NoError(t, cmd.Root.Execute())
	})

	// This causes rclonex to exit and the tests to stop!
	// cmd.Root.SetArgs([]string{"--version"})
	// assert.NotPanics(t, func() {
	// 	assert.NoError(t, cmd.Root.Execute())
	// })
}

func TestGetReleasesAndLatest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `[{"tag_name":"v1.2.3","assets":[]},`+
			`{"tag_name":"v2026.11.28.2-alpha","published_at":"2026-11-28T10:00:00Z",`+
			`"assets":[{"name":"checksums.txt","browser_download_url":"http://example/checksums.txt"}]},`+
			`{"tag_name":"v2026.11.28.10-alpha","published_at":"2026-11-28T11:00:00Z","assets":[]}]`)
	}))
	defer server.Close()
	oldURL := ReleasesAPIURL
	ReleasesAPIURL = server.URL
	defer func() { ReleasesAPIURL = oldURL }()

	releases, err := GetReleases(context.Background())
	require.NoError(t, err)
	require.Len(t, releases, 3)
	assert.Equal(t, "v1.2.3", releases[0].Tag)
	assert.Equal(t, "checksums.txt", releases[1].Assets[0].Name)
	assert.Equal(t, "http://example/checksums.txt", releases[1].Assets[0].URL)
	assert.Equal(t, 2026, releases[1].Date.Year())

	latest, err := LatestRelease(releases)
	require.NoError(t, err)
	assert.Equal(t, "v2026.11.28.10-alpha", latest.Tag)

	_, err = LatestRelease(releases[:1])
	assert.ErrorContains(t, err, "no rclonex prerelease found")
}

func TestCheckVersionReportsUpgrade(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `[{"tag_name":"v2026.12.01.1-alpha",`+
			`"published_at":"2026-12-01T10:00:00Z","assets":[]}]`)
	}))
	defer server.Close()
	oldURL := ReleasesAPIURL
	ReleasesAPIURL = server.URL
	defer func() { ReleasesAPIURL = oldURL }()
	oldVersion := fs.Version
	fs.Version = "v2026.11.28.2-alpha"
	defer func() { fs.Version = oldVersion }()

	readEnd, writeEnd, err := os.Pipe()
	require.NoError(t, err)
	oldStdout := os.Stdout
	os.Stdout = writeEnd
	defer func() { os.Stdout = oldStdout }()

	CheckVersion(context.Background())
	require.NoError(t, writeEnd.Close())
	out, err := io.ReadAll(readEnd)
	require.NoError(t, err)
	require.NoError(t, readEnd.Close())

	assert.Contains(t, string(out), "yours:  v2026.11.28.2-alpha")
	assert.Contains(t, string(out), "latest: v2026.12.01.1-alpha")
	assert.Contains(t, string(out), "(released 2026-12-01)")
	assert.Contains(t, string(out), "upgrade: https://github.com/Nerqiva/rclonex/releases/tag/v2026.12.01.1-alpha")
}
