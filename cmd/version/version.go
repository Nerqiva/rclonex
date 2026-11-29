// Package version provides the version command.
package version

import (
	"context"
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"runtime/debug"
	"strings"
	"time"

	"github.com/coreos/go-semver/semver"
	"github.com/rclone/rclone/cmd"
	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/config/flags"
	"github.com/rclone/rclone/fs/fshttp"
	"github.com/spf13/cobra"
)

const releasesPageURL = "https://github.com/Nerqiva/rclonex/releases"

// ReleasesAPIURL is the GitHub API endpoint that lists rclonex releases.
var ReleasesAPIURL = "https://api.github.com/repos/Nerqiva/rclonex/releases?per_page=100"

var prereleaseTag = regexp.MustCompile(`^v.*-`)

var (
	check = false
	deps  = false
)

func init() {
	cmd.Root.AddCommand(commandDefinition)
	cmdFlags := commandDefinition.Flags()
	flags.BoolVarP(cmdFlags, &check, "check", "", false, "Check for new version", "")
	flags.BoolVarP(cmdFlags, &deps, "deps", "", false, "Show the Go dependencies", "")
}

var commandDefinition = &cobra.Command{
	Use:   "version",
	Short: `Show the version number.`,
	Long: `Show the rclonex version number, the go version, the build target
OS and architecture, the runtime OS and kernel version and bitness,
build tags and the type of executable (static or dynamic).

For example:

` + "```console" + `
$ rclonex version
rclonex v2026.11.28.2-alpha
- os/version: ubuntu 18.04 (64 bit)
- os/kernel: 4.15.0-136-generic (x86_64)
- os/type: linux
- os/arch: amd64
- go/version: go1.16
- go/linking: static
- go/tags: none
` + "```" + `

Note: before rclone version 1.55 the os/type and os/arch lines were merged,
      and the "go/version" line was tagged as "go version".

If you supply the --check flag, then it will do an online check to compare
your version with the latest rclonex release on GitHub.

` + "```console" + `
$ rclonex version --check
yours:  v2026.11.28.1-alpha
latest: 2026.11.28.2-alpha          (released 2026-11-28)
  upgrade: https://github.com/Nerqiva/rclonex/releases/tag/v2026.11.28.2-alpha
` + "```" + `

If you supply the --deps flag then rclonex will print a list of all the
packages it depends on and their versions along with some other
information about the build.`,
	Annotations: map[string]string{
		"versionIntroduced": "v1.33",
	},
	RunE: func(command *cobra.Command, args []string) error {
		ctx := context.Background()
		cmd.CheckArgs(0, 0, command, args)
		if deps {
			return printDependencies()
		}
		if check {
			CheckVersion(ctx)
		} else {
			cmd.ShowVersion()
		}
		return nil
	},
}

// ReleaseAsset is a downloadable file attached to a rclonex release.
type ReleaseAsset struct {
	// Name is the file name of the asset.
	Name string
	// URL is the browser download URL of the asset.
	URL string
}

// Release is a rclonex release listed by the GitHub releases API.
type Release struct {
	// Tag is the release tag, for example v2026.11.28.2-alpha.
	Tag string
	// Date is the publication time of the release.
	Date time.Time
	// Assets are the files attached to the release.
	Assets []ReleaseAsset
}

type githubAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type githubRelease struct {
	TagName     string        `json:"tag_name"`
	PublishedAt time.Time     `json:"published_at"`
	Assets      []githubAsset `json:"assets"`
}

// strip a leading v off the string
func stripV(s string) string {
	if len(s) > 0 && s[0] == 'v' {
		return s[1:]
	}
	return s
}

// GetVersion gets the version available for download
func GetVersion(ctx context.Context, url string) (v *semver.Version, vs string, date time.Time, err error) {
	resp, err := fshttp.NewClient(ctx).Get(url)
	if err != nil {
		return v, vs, date, err
	}
	defer fs.CheckClose(resp.Body, &err)
	if resp.StatusCode != http.StatusOK {
		return v, vs, date, errors.New(resp.Status)
	}
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return v, vs, date, err
	}
	vs = strings.TrimSpace(string(bodyBytes))
	vs = strings.TrimPrefix(vs, "rclonex ")
	vs = strings.TrimPrefix(vs, "rclone ")
	vs = strings.TrimRight(vs, "β")
	date, err = http.ParseTime(resp.Header.Get("Last-Modified"))
	if err != nil {
		return v, vs, date, err
	}
	v, err = semver.NewVersion(stripV(vs))
	return v, vs, date, err
}

// GetReleases lists rclonex releases from the GitHub releases API.
func GetReleases(ctx context.Context) (releases []Release, err error) {
	resp, err := fshttp.NewClient(ctx).Get(ReleasesAPIURL)
	if err != nil {
		return nil, err
	}
	defer fs.CheckClose(resp.Body, &err)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed with %s listing rclonex releases", resp.Status)
	}
	var raw []githubRelease
	if err = json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, fmt.Errorf("failed to decode rclonex releases: %w", err)
	}
	for _, r := range raw {
		release := Release{Tag: r.TagName, Date: r.PublishedAt}
		for _, asset := range r.Assets {
			release.Assets = append(release.Assets, ReleaseAsset{Name: asset.Name, URL: asset.BrowserDownloadURL})
		}
		releases = append(releases, release)
	}
	return releases, nil
}

// LatestRelease returns the rclonex prerelease with the highest version.
func LatestRelease(releases []Release) (Release, error) {
	var latest Release
	var latestVersion *semver.Version
	for _, release := range releases {
		if !prereleaseTag.MatchString(release.Tag) {
			continue
		}
		version, err := fs.Semver(release.Tag)
		if err != nil {
			continue
		}
		if latestVersion == nil || version.Compare(*latestVersion) > 0 {
			latestVersion = version
			latest = release
		}
	}
	if latestVersion == nil {
		return Release{}, errors.New("no rclonex prerelease found")
	}
	return latest, nil
}

// CheckVersion checks the installed version against available downloads
func CheckVersion(ctx context.Context) {
	vCurrent, err := fs.Semver(fs.Version)
	if err != nil {
		fs.Errorf(nil, "Failed to parse version: %v", err)
		return
	}
	releases, err := GetReleases(ctx)
	if err != nil {
		fs.Errorf(nil, "Failed to list rclonex releases: %v", err)
		return
	}
	release, err := LatestRelease(releases)
	if err != nil {
		fs.Errorf(nil, "Failed to find latest rclonex release: %v", err)
		return
	}
	v, err := fs.Semver(release.Tag)
	if err != nil {
		fs.Errorf(nil, "Failed to parse version %q: %v", release.Tag, err)
		return
	}
	const timeFormat = "2006-01-02"
	fmt.Printf("yours:  %-13s\n", fs.Version)
	fmt.Printf("%-8s%-40v %20s\n", "latest:", release.Tag, "(released "+release.Date.Format(timeFormat)+")")
	if v.Compare(*vCurrent) > 0 {
		fmt.Printf("  upgrade: %s/tag/%s\n", releasesPageURL, release.Tag)
	}
	if strings.HasSuffix(fs.Version, "-DEV") {
		fmt.Println("Your version is compiled from git so comparisons may be wrong.")
	}
}

// Print info about a build module
func printModule(module *debug.Module) {
	if module.Replace != nil {
		fmt.Printf("- %s %s (replaced by %s %s)\n",
			module.Path, module.Version, module.Replace.Path, module.Replace.Version)
	} else {
		fmt.Printf("- %s %s\n", module.Path, module.Version)
	}
}

// printDependencies shows the packages we use in a format like go.mod
func printDependencies() error {
	info, err := buildinfo.ReadFile(os.Args[0])
	if err != nil {
		return fmt.Errorf("error reading build info: %w", err)
	}
	fmt.Println("Go Version:")
	fmt.Printf("- %s\n", info.GoVersion)
	fmt.Println("Main package:")
	printModule(&info.Main)
	fmt.Println("Binary path:")
	fmt.Printf("- %s\n", info.Path)
	fmt.Println("Settings:")
	for _, setting := range info.Settings {
		fmt.Printf("- %s: %s\n", setting.Key, setting.Value)
	}
	fmt.Println("Dependencies:")
	for _, dep := range info.Deps {
		printModule(dep)
	}
	return nil
}
