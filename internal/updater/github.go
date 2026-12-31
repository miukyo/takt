package updater

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/egoist/mygo"
)

const (
	checksumsAssetName = "SHA256SUMS"
	maxReleaseJSONSize = 16 << 20
	maxChecksumsSize   = 1 << 20
)

var checksumLineRe = regexp.MustCompile(`^([0-9a-fA-F]{64}) [ *](.+)$`)

var abiAliases = map[string][]string{
	"arm64-v8a":   {"arm64-v8a", "arm64"},
	"armeabi-v7a": {"armeabi-v7a", "armv7a", "armv7", "arm"},
	"x86_64":      {"x86_64", "amd64"},
	"x86":         {"x86", "386"},
}

var knownABITokens = map[string]struct{}{
	"arm64-v8a":   {},
	"arm64":       {},
	"armeabi-v7a": {},
	"armeabi":     {},
	"armv7a":      {},
	"armv7":       {},
	"arm":         {},
	"x86_64":      {},
	"amd64":       {},
	"x86":         {},
	"386":         {},
	"mips":        {},
	"mips64":      {},
}

// IsNewerVersion reports whether latest is strictly newer than current using MyGo's semver comparator.
func IsNewerVersion(latest, current string) bool {
	latest = strings.TrimSpace(latest)
	current = strings.TrimSpace(current)
	if latest == "" {
		return false
	}
	if current == "" {
		return true
	}
	return mygo.CompareUpdateVersions(latest, current) > 0
}

// FetchLatestRelease requests the latest published release metadata from GitHub Releases.
func FetchLatestRelease(ctx context.Context, client *http.Client, apiBase, repo, userAgent string) (*GitHubRelease, error) {
	if client == nil {
		client = http.DefaultClient
	}
	url := strings.TrimRight(apiBase, "/") + "/repos/" + strings.Trim(repo, "/") + "/releases/latest"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("create release request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch latest release: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNoRelease
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("github releases returned HTTP %d", resp.StatusCode)
	}
	var rel GitHubRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxReleaseJSONSize)).Decode(&rel); err != nil {
		return nil, fmt.Errorf("decode latest release: %w", err)
	}
	if rel.TagName == "" {
		return nil, errors.New("latest release missing tag_name")
	}
	return &rel, nil
}

// SelectAPKAsset picks the best uploaded phone APK for supportedABIs, preferring
// a matching ABI split over a universal APK and never choosing TV or mismatched-ABI APKs.
func SelectAPKAsset(assets []ReleaseAsset, supportedABIs []string) *ReleaseAsset {
	var candidates []ReleaseAsset
	for _, a := range assets {
		if !strings.EqualFold(a.State, "uploaded") || a.BrowserDownloadURL == "" {
			continue
		}
		lowerName := strings.ToLower(a.Name)
		if !strings.HasSuffix(lowerName, ".apk") {
			continue
		}
		stem := strings.TrimSuffix(lowerName, ".apk")
		if isTVAPKStem(stem) {
			continue
		}
		candidates = append(candidates, a)
	}
	if len(candidates) == 0 {
		return nil
	}

	// Pass 1: exact ABI split match in device preference order.
	for _, rawABI := range supportedABIs {
		abi := strings.ToLower(strings.TrimSpace(rawABI))
		if abi == "" {
			continue
		}
		aliases := abiAliases[abi]
		if len(aliases) == 0 {
			aliases = []string{abi}
		}
		for _, alias := range aliases {
			for i := range candidates {
				stem := strings.TrimSuffix(strings.ToLower(candidates[i].Name), ".apk")
				if strings.HasSuffix(stem, "_"+alias) || strings.HasSuffix(stem, "-"+alias) {
					picked := candidates[i]
					return &picked
				}
			}
		}
	}

	// Pass 2: explicit universal APK or filename with no ABI suffix (e.g. takt-0.1.7.apk).
	for i := range candidates {
		stem := strings.TrimSuffix(strings.ToLower(candidates[i].Name), ".apk")
		if strings.HasSuffix(stem, "-universal") || strings.HasSuffix(stem, "_universal") {
			picked := candidates[i]
			return &picked
		}
	}
	for i := range candidates {
		stem := strings.TrimSuffix(strings.ToLower(candidates[i].Name), ".apk")
		if !hasKnownABISuffix(stem) {
			picked := candidates[i]
			return &picked
		}
	}
	return nil
}

func isTVAPKStem(lowerStem string) bool {
	if strings.Contains(lowerStem, "takttv") || strings.Contains(lowerStem, "bitchordtv") || strings.Contains(lowerStem, "androidtv") {
		return true
	}
	for _, tok := range splitStemTokens(lowerStem) {
		if tok == "tv" {
			return true
		}
	}
	return false
}

func hasKnownABISuffix(lowerStem string) bool {
	for tok := range knownABITokens {
		if strings.HasSuffix(lowerStem, "_"+tok) || strings.HasSuffix(lowerStem, "-"+tok) {
			return true
		}
	}
	return false
}

func splitStemTokens(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return r == '-' || r == '_' || r == '.'
	})
}

// ParseSHA256SUMS parses MyGo/sha256sum lines ("<64-hex>  <filename>" or "<64-hex> *<filename>").
func ParseSHA256SUMS(data []byte) map[string]string {
	sums := make(map[string]string)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if m := checksumLineRe.FindStringSubmatch(line); m != nil {
			sums[m[2]] = strings.ToLower(m[1])
		}
	}
	return sums
}

// LookupChecksum finds assetName in sums, matching GitHub's space-to-dot renaming fallback.
func LookupChecksum(sums map[string]string, assetName string) string {
	if sum, ok := sums[assetName]; ok {
		return sum
	}
	dotted := strings.ReplaceAll(assetName, " ", ".")
	if sum, ok := sums[dotted]; ok {
		return sum
	}
	for name, sum := range sums {
		if strings.ReplaceAll(name, " ", ".") == dotted {
			return sum
		}
	}
	return ""
}

// ParseGitHubDigest extracts and validates a lowercase 64-character SHA-256 hex digest
// from GitHub's asset digest field (e.g. "sha256:<64 hex>").
func ParseGitHubDigest(digest string) string {
	d := strings.TrimSpace(digest)
	if len(d) >= 7 && strings.EqualFold(d[:7], "sha256:") {
		d = d[7:]
	}
	if len(d) != 64 {
		return ""
	}
	if _, err := hex.DecodeString(d); err != nil {
		return ""
	}
	return strings.ToLower(d)
}

// ResolveExpectedSHA256 cross-checks MyGo's SHA256SUMS asset and GitHub's native asset digest.
// If both are present and disagree, it returns an explicit integrity mismatch error.
func ResolveExpectedSHA256(
	ctx context.Context,
	client *http.Client,
	userAgent string,
	release *GitHubRelease,
	asset *ReleaseAsset,
) (sha256Hex, source string, err error) {
	if asset == nil {
		return "", "", nil
	}
	if client == nil {
		client = http.DefaultClient
	}

	var fromSums string
	if release != nil {
		for _, a := range release.Assets {
			if a.Name == checksumsAssetName && strings.EqualFold(a.State, "uploaded") && a.BrowserDownloadURL != "" {
				sumsBytes, fetchErr := fetchBytes(ctx, client, a.BrowserDownloadURL, userAgent, maxChecksumsSize)
				if fetchErr != nil {
					return "", "", fmt.Errorf("fetch %s: %w", checksumsAssetName, fetchErr)
				}
				fromSums = LookupChecksum(ParseSHA256SUMS(sumsBytes), asset.Name)
				break
			}
		}
	}

	fromGitHub := ParseGitHubDigest(asset.Digest)

	switch {
	case fromSums != "" && fromGitHub != "":
		if !strings.EqualFold(fromSums, fromGitHub) {
			return "", "", errors.New("SHA-256 mismatch between GitHub asset digest and SHA256SUMS")
		}
		return fromSums, "SHA256SUMS + GitHub", nil
	case fromSums != "":
		return fromSums, "SHA256SUMS", nil
	case fromGitHub != "":
		return fromGitHub, "GitHub digest", nil
	default:
		return "", "", nil
	}
}

func fetchBytes(ctx context.Context, client *http.Client, url, userAgent string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}
