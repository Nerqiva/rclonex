//go:build !noselfupdate

package selfupdate

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	versionCmd "github.com/rclone/rclone/cmd/version"
	"github.com/rclone/rclone/fs"
	_ "github.com/rclone/rclone/fstest" // needed to run under integration tests
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type apiAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type apiRelease struct {
	TagName     string     `json:"tag_name"`
	PublishedAt string     `json:"published_at"`
	Assets      []apiAsset `json:"assets"`
}

type releaseSpec struct {
	tag   string
	files map[string][]byte
}

func serveReleases(t *testing.T, specs ...releaseSpec) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var requests []string
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.URL.Path)
		mu.Unlock()
		if r.URL.Path == "/releases" {
			var releases []apiRelease
			for _, spec := range specs {
				release := apiRelease{TagName: spec.tag, PublishedAt: "2026-11-28T10:00:00Z"}
				for name := range spec.files {
					release.Assets = append(release.Assets, apiAsset{
						Name:               name,
						BrowserDownloadURL: server.URL + "/download/" + spec.tag + "/" + name,
					})
				}
				releases = append(releases, release)
			}
			w.Header().Set("Content-Type", "application/json")
			if err := json.NewEncoder(w).Encode(releases); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
			}
			return
		}
		for _, spec := range specs {
			prefix := "/download/" + spec.tag + "/"
			if !strings.HasPrefix(r.URL.Path, prefix) {
				continue
			}
			if data, ok := spec.files[strings.TrimPrefix(r.URL.Path, prefix)]; ok {
				_, _ = w.Write(data)
				return
			}
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	oldURL := versionCmd.ReleasesAPIURL
	versionCmd.ReleasesAPIURL = server.URL + "/releases"
	t.Cleanup(func() { versionCmd.ReleasesAPIURL = oldURL })
	return server, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), requests...)
	}
}

func platformArchive(t *testing.T, binary []byte) (asset string, archive []byte) {
	t.Helper()
	var buf bytes.Buffer
	if runtime.GOOS == "windows" {
		asset = fmt.Sprintf("rclonex_windows_%s.zip", runtime.GOARCH)
		zipWriter := zip.NewWriter(&buf)
		entry, err := zipWriter.Create("rclonex.exe")
		require.NoError(t, err)
		_, err = entry.Write(binary)
		require.NoError(t, err)
		require.NoError(t, zipWriter.Close())
		return asset, buf.Bytes()
	}
	asset = fmt.Sprintf("rclonex_%s_%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	gzWriter := gzip.NewWriter(&buf)
	tarWriter := tar.NewWriter(gzWriter)
	require.NoError(t, tarWriter.WriteHeader(&tar.Header{Name: "rclonex", Mode: 0755, Size: int64(len(binary))}))
	_, err := tarWriter.Write(binary)
	require.NoError(t, err)
	require.NoError(t, tarWriter.Close())
	require.NoError(t, gzWriter.Close())
	return asset, buf.Bytes()
}

func checksumsFor(files map[string][]byte) []byte {
	var buf bytes.Buffer
	for name, data := range files {
		sum := sha256.Sum256(data)
		fmt.Fprintf(&buf, "%s  %s\n", hex.EncodeToString(sum[:]), name)
	}
	return buf.Bytes()
}

func pinVersion(t *testing.T, version string) {
	t.Helper()
	old := fs.Version
	fs.Version = version
	t.Cleanup(func() { fs.Version = old })
}

func TestGetVersionSelectsNewestRelease(t *testing.T) {
	asset, archive := platformArchive(t, []byte("binary"))
	files := map[string][]byte{
		asset:           archive,
		"checksums.txt": checksumsFor(map[string][]byte{asset: archive}),
	}
	serveReleases(t,
		releaseSpec{tag: "v1.2.3", files: files},
		releaseSpec{tag: "v2026.11.28.2-alpha", files: files},
		releaseSpec{tag: "v2026.11.28.10-alpha", files: files},
		releaseSpec{tag: "v2026.11.27.1-alpha", files: files},
	)

	ctx := context.Background()
	version, siteURL, err := GetVersion(ctx, false, "")
	require.NoError(t, err)
	assert.Equal(t, "v2026.11.28.10-alpha", version)
	assert.True(t, strings.HasSuffix(siteURL, "/download/v2026.11.28.10-alpha"), siteURL)

	version, _, err = GetVersion(ctx, false, "2026.11.27.1-alpha")
	require.NoError(t, err)
	assert.Equal(t, "v2026.11.27.1-alpha", version)

	_, _, err = GetVersion(ctx, false, "v2030.01.01.1-alpha")
	assert.ErrorContains(t, err, "rclonex release v2030.01.01.1-alpha not found")
}

func TestInstallUpdateFromGitHubRelease(t *testing.T) {
	ctx := context.Background()
	asset, archive := platformArchive(t, []byte("rclonex release binary"))
	files := map[string][]byte{
		asset:           archive,
		"checksums.txt": checksumsFor(map[string][]byte{asset: archive}),
	}
	_, requests := serveReleases(t, releaseSpec{tag: "v2026.11.28.2-alpha", files: files})
	pinVersion(t, "v2026.11.27.1-alpha")

	dir := t.TempDir()
	path := filepath.Join(dir, "rclonex")
	require.NoError(t, os.WriteFile(path, []byte("old"), 0644))
	require.NoError(t, os.Chmod(path, 0644))

	require.NoError(t, InstallUpdate(ctx, &Options{Output: path}))

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "rclonex release binary", string(data))
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0644), info.Mode().Perm())
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, entries, 1)
	assert.Contains(t, requests(), "/download/v2026.11.28.2-alpha/"+asset)
	assert.Contains(t, requests(), "/download/v2026.11.28.2-alpha/checksums.txt")

	fs.Version = "v2026.11.28.2-alpha"
	countDownloads := func() int {
		count := 0
		for _, path := range requests() {
			if strings.Contains(path, "/download/") {
				count++
			}
		}
		return count
	}
	before := countDownloads()
	require.NoError(t, InstallUpdate(ctx, &Options{Output: path}))
	assert.Equal(t, before, countDownloads(), "an up-to-date binary must not download again")
}

func TestInstallUpdateRejectsBadChecksum(t *testing.T) {
	ctx := context.Background()
	asset, archive := platformArchive(t, []byte("real release binary"))
	files := map[string][]byte{
		asset:           archive,
		"checksums.txt": checksumsFor(map[string][]byte{asset: []byte("other data")}),
	}
	serveReleases(t, releaseSpec{tag: "v2026.11.28.2-alpha", files: files})
	pinVersion(t, "v2026.11.27.1-alpha")

	dir := t.TempDir()
	path := filepath.Join(dir, "rclonex")
	require.NoError(t, os.WriteFile(path, []byte("old"), 0644))

	err := InstallUpdate(ctx, &Options{Output: path})
	assert.ErrorContains(t, err, "archive hash mismatch")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "old", string(data))
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, entries, 1)
}

func TestInstallUpdateRejectsPackages(t *testing.T) {
	_, requests := serveReleases(t)
	for _, pkg := range []string{"deb", "rpm"} {
		err := InstallUpdate(context.Background(), &Options{Package: pkg})
		assert.ErrorContains(t, err, "rclonex does not publish "+pkg+" packages")
	}
	assert.Empty(t, requests())
}
