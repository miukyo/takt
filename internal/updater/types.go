package updater

import (
	"errors"
	"io"
	"net/http"
	"time"

	"takt/modules/androidupdater"
)

const (
	// DefaultGitHubRepo is the repository hosting Takt releases.
	DefaultGitHubRepo = "miukyo/takt"
	// DefaultAPIBaseURL is the default GitHub REST API base URL.
	DefaultAPIBaseURL = "https://api.github.com"
	// DefaultTagPrefix is the git tag prefix used for releases.
	DefaultTagPrefix = "v"

	defaultMaxRetries     = 5
	defaultRetryBaseDelay = time.Second
)

// ErrNoRelease is returned when a repository has no published latest release (HTTP 404).
var ErrNoRelease = errors.New("updater: no published release found")

// PlatformInstaller abstracts modules/androidupdater.Installer for dependency injection in tests.
type PlatformInstaller interface {
	DeviceInfo() androidupdater.DeviceInfo
	CanRequestPackageInstalls() bool
	OpenInstallPermissionSettings() error
	WatchAppResume(onResume func(canInstall bool)) io.Closer
	VerifyAPKPackage(path string) error
	InstallAPK(path string, bypassPermissionCheck bool) error
}

// Config configures a Service instance.
type Config struct {
	Repo           string
	TagPrefix      string
	CurrentVersion string
	APIBaseURL     string
	HTTPClient     *http.Client
	CacheDir       string
	RequireSHA256  *bool
	RetryBaseDelay time.Duration
	MaxRetries     int
}

func (c *Config) normalize() {
	if c.Repo == "" {
		c.Repo = DefaultGitHubRepo
	}
	if c.TagPrefix == "" {
		c.TagPrefix = DefaultTagPrefix
	}
	if c.APIBaseURL == "" {
		c.APIBaseURL = DefaultAPIBaseURL
	}
	if c.HTTPClient == nil {
		c.HTTPClient = &http.Client{}
	}
	if c.RetryBaseDelay <= 0 {
		c.RetryBaseDelay = defaultRetryBaseDelay
	}
	if c.MaxRetries < 0 {
		c.MaxRetries = 0
	} else if c.MaxRetries == 0 {
		c.MaxRetries = defaultMaxRetries
	}
}

func (c Config) requireSHA256() bool {
	if c.RequireSHA256 == nil {
		return true
	}
	return *c.RequireSHA256
}

// GitHubRelease models the subset of GitHub's latest release REST payload used by the updater.
type GitHubRelease struct {
	TagName    string         `json:"tag_name"`
	HTMLURL    string         `json:"html_url"`
	Body       string         `json:"body"`
	Draft      bool           `json:"draft"`
	Prerelease bool           `json:"prerelease"`
	Assets     []ReleaseAsset `json:"assets"`
}

// ReleaseAsset models one uploaded file attached to a GitHub release.
type ReleaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	State              string `json:"state"`
	Digest             string `json:"digest"`
	Size               int64  `json:"size"`
}
