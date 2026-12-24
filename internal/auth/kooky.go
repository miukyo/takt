package auth

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/browserutils/kooky"
	_ "github.com/browserutils/kooky/browser/all"

	"takt/internal/domain"
)

var browserOrder = map[string]int{
	"firefox":  0,
	"chrome":   1,
	"edge":     2,
	"brave":    3,
	"opera":    4,
	"chromium": 5,
	"safari":   6,
}

var browserDisplayNames = map[string]string{
	"firefox":  "Firefox",
	"chrome":   "Google Chrome",
	"edge":     "Microsoft Edge",
	"brave":    "Brave",
	"opera":    "Opera",
	"chromium": "Chromium",
	"safari":   "Safari",
}

type browserCandidate struct {
	Browser          string
	Profile          string
	FilePath         string
	IsDefaultProfile bool
	Size             int64
	ModTime          time.Time
	IsModernNetwork  bool
}

// DiscoverBrowserProfiles scans installed desktop browsers for local cookie stores,
// deduplicating legacy/modern paths and duplicate browser+profile entries.
func DiscoverBrowserProfiles(ctx context.Context) []domain.BrowserProfile {
	stores := kooky.FindAllCookieStores(ctx)
	candidates := make([]browserCandidate, 0, len(stores))

	for _, store := range stores {
		browser := strings.ToLower(strings.TrimSpace(store.Browser()))
		profile := strings.TrimSpace(store.Profile())
		filePath := strings.TrimSpace(store.FilePath())
		isDefault := store.IsDefaultProfile()
		_ = store.Close()

		if filePath == "" {
			continue
		}
		info, err := os.Stat(filePath)
		if err != nil || info.IsDir() || info.Size() == 0 {
			continue
		}

		candidates = append(candidates, browserCandidate{
			Browser:          browser,
			Profile:          profile,
			FilePath:         filePath,
			IsDefaultProfile: isDefault,
			Size:             info.Size(),
			ModTime:          info.ModTime(),
			IsModernNetwork:  isModernNetworkPath(filePath),
		})
	}

	return normalizeBrowserProfiles(candidates)
}

func isModernNetworkPath(filePath string) bool {
	return strings.EqualFold(filepath.Base(filepath.Dir(filepath.Clean(filePath))), "Network")
}

func physicalProfileDir(filePath string) string {
	dir := filepath.Dir(filepath.Clean(filePath))
	if strings.EqualFold(filepath.Base(dir), "Network") {
		dir = filepath.Dir(dir)
	}
	return dir
}

func candidateBeats(a, b browserCandidate) bool {
	if a.IsModernNetwork != b.IsModernNetwork {
		return a.IsModernNetwork
	}
	if !a.ModTime.Equal(b.ModTime) {
		return a.ModTime.After(b.ModTime)
	}
	if a.Size != b.Size {
		return a.Size > b.Size
	}
	return a.IsDefaultProfile && !b.IsDefaultProfile
}

func normalizeBrowserProfiles(candidates []browserCandidate) []domain.BrowserProfile {
	hasNamedProfile := make(map[string]bool)
	cleaned := make([]browserCandidate, 0, len(candidates))
	for _, c := range candidates {
		c.Browser = strings.ToLower(strings.TrimSpace(c.Browser))
		c.Profile = strings.TrimSpace(c.Profile)
		c.FilePath = strings.TrimSpace(c.FilePath)
		if c.FilePath == "" {
			continue
		}
		if c.Profile != "" {
			hasNamedProfile[c.Browser] = true
		}
		cleaned = append(cleaned, c)
	}

	// Pass 1: collapse legacy <Profile>/Cookies and modern <Profile>/Network/Cookies,
	// and drop legacy empty-profile stores when the browser has named profiles.
	byDir := make(map[string]browserCandidate, len(cleaned))
	for _, c := range cleaned {
		base := strings.ToLower(filepath.Base(c.FilePath))
		if hasNamedProfile[c.Browser] && (c.Profile == "" || base == "webcachev01.dat" || base == "cookies4.dat") {
			continue
		}
		dirKey := c.Browser + "|" + strings.ToLower(physicalProfileDir(c.FilePath))
		if cur, exists := byDir[dirKey]; !exists || candidateBeats(c, cur) {
			byDir[dirKey] = c
		}
	}

	// Pass 2: collapse any remaining duplicate entries with the same browser + profile name.
	byName := make(map[string]browserCandidate, len(byDir))
	for _, c := range byDir {
		nameKey := c.Browser + "|" + strings.ToLower(c.Profile)
		if cur, exists := byName[nameKey]; !exists || candidateBeats(c, cur) {
			byName[nameKey] = c
		}
	}

	profiles := make([]domain.BrowserProfile, 0, len(byName))
	for _, c := range byName {
		profiles = append(profiles, domain.BrowserProfile{
			ID:               c.FilePath,
			Browser:          c.Browser,
			Profile:          c.Profile,
			FilePath:         c.FilePath,
			IsDefaultProfile: c.IsDefaultProfile,
			Label:            formatBrowserLabel(c.Browser, c.Profile),
		})
	}

	slices.SortFunc(profiles, func(a, b domain.BrowserProfile) int {
		if a.IsDefaultProfile != b.IsDefaultProfile {
			if a.IsDefaultProfile {
				return -1
			}
			return 1
		}
		ra, oka := browserOrder[a.Browser]
		if !oka {
			ra = 100
		}
		rb, okb := browserOrder[b.Browser]
		if !okb {
			rb = 100
		}
		if ra != rb {
			return ra - rb
		}
		return strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label))
	})

	return profiles
}

// ReadBrowserCookieHeader reads and normalizes YouTube Music cookies from the
// desktop browser cookie store matching profileID.
func ReadBrowserCookieHeader(ctx context.Context, profileID string) (string, string, error) {
	wantPath := filepath.Clean(strings.TrimSpace(profileID))
	stores := kooky.FindAllCookieStores(ctx)
	var target kooky.CookieStore
	for _, store := range stores {
		storePath := filepath.Clean(strings.TrimSpace(store.FilePath()))
		if target == nil && storePath != "." && strings.EqualFold(storePath, wantPath) {
			target = store
			continue
		}
		_ = store.Close()
	}
	if target == nil {
		return "", "", fmt.Errorf("Browser profile is no longer available. Rescan browsers and try again.")
	}
	defer func() { _ = target.Close() }()

	label := formatBrowserLabel(strings.ToLower(strings.TrimSpace(target.Browser())), strings.TrimSpace(target.Profile()))
	rawCookies, readErr := target.TraverseCookies(kooky.Valid, kooky.DomainHasSuffix("youtube.com")).ReadAllCookies(ctx)

	converted := make([]Cookie, 0, len(rawCookies))
	for _, kc := range rawCookies {
		if kc == nil {
			continue
		}
		converted = append(converted, Cookie{
			Name:     kc.Name,
			Value:    kc.Value,
			Domain:   kc.Domain,
			Path:     kc.Path,
			Expires:  kc.Expires,
			Secure:   kc.Secure,
			HTTPOnly: kc.HttpOnly,
		})
	}
	header, ok := BuildYouTubeCookieHeader(converted, time.Now())
	if ok {
		return header, label, nil
	}
	return "", label, ClassifyBrowserCookieError(label, readErr)
}

// ReadBrowserSpotifyCookie reads Spotify cookies (requiring sp_dc) from the
// desktop browser cookie store matching profileID.
func ReadBrowserSpotifyCookie(ctx context.Context, profileID string) (spDc string, cookieHeader string, label string, err error) {
	wantPath := filepath.Clean(strings.TrimSpace(profileID))
	stores := kooky.FindAllCookieStores(ctx)
	var target kooky.CookieStore
	for _, store := range stores {
		storePath := filepath.Clean(strings.TrimSpace(store.FilePath()))
		if target == nil && storePath != "." && strings.EqualFold(storePath, wantPath) {
			target = store
			continue
		}
		_ = store.Close()
	}
	if target == nil {
		return "", "", "", fmt.Errorf("Browser profile is no longer available. Rescan browsers and try again.")
	}
	defer func() { _ = target.Close() }()

	label = formatBrowserLabel(strings.ToLower(strings.TrimSpace(target.Browser())), strings.TrimSpace(target.Profile()))
	rawCookies, readErr := target.TraverseCookies(kooky.Valid, kooky.DomainHasSuffix("spotify.com")).ReadAllCookies(ctx)
	now := time.Now()
	chosen := make(map[string]Cookie)
	for _, kc := range rawCookies {
		if kc == nil {
			continue
		}
		if !kc.Expires.IsZero() && !kc.Expires.After(now) {
			continue
		}
		name := strings.TrimSpace(kc.Name)
		val := strings.TrimSpace(kc.Value)
		if name == "" || val == "" || !isValidCookieToken(name, true) || !isValidCookieToken(val, false) {
			continue
		}
		c := Cookie{
			Name:     name,
			Value:    val,
			Domain:   strings.TrimPrefix(strings.ToLower(strings.TrimSpace(kc.Domain)), "."),
			Path:     kc.Path,
			Expires:  kc.Expires,
			Secure:   kc.Secure,
			HTTPOnly: kc.HttpOnly,
		}
		if cur, ok := chosen[name]; !ok || c.Expires.After(cur.Expires) {
			chosen[name] = c
		}
	}
	if dc, ok := chosen["sp_dc"]; ok && dc.Value != "" {
		names := make([]string, 0, len(chosen))
		for k := range chosen {
			names = append(names, k)
		}
		slices.Sort(names)
		parts := make([]string, len(names))
		for i, k := range names {
			parts[i] = k + "=" + chosen[k].Value
		}
		return dc.Value, strings.Join(parts, "; "), label, nil
	}
	if readErr != nil {
		msg := strings.ToLower(readErr.Error())
		if strings.Contains(msg, "v20") || strings.Contains(msg, "app-bound") {
			return "", "", label, fmt.Errorf("%s uses Chrome App-Bound Encryption (v20), which blocks external cookie reading on Windows. Use Spotify WebView sign-in instead.", label)
		}
		if IsBrowserLockError(readErr) {
			return "", "", label, fmt.Errorf("%s's cookie database is currently locked. Close %s completely and try again, or use Spotify WebView sign-in.", label, label)
		}
	}
	return "", "", label, fmt.Errorf("No signed-in Spotify session was found in %s. Sign into open.spotify.com in that browser or use Spotify WebView sign-in.", label)
}

// IsBrowserLockError reports whether err indicates a browser cookie database is locked by a running process.
func IsBrowserLockError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "locked") ||
		strings.Contains(msg, "being used by another process") ||
		strings.Contains(msg, "sharing violation") ||
		strings.Contains(msg, "busy") ||
		strings.Contains(msg, "close ")
}

// ClassifyBrowserCookieError translates low-level kooky/OS decryption errors into
// clear, actionable messages for the user.
func ClassifyBrowserCookieError(label string, err error) error {
	if label == "" {
		label = "the selected browser"
	}
	msg := ""
	if err != nil {
		msg = strings.ToLower(err.Error())
	}
	switch {
	case strings.Contains(msg, "v20") || strings.Contains(msg, "app-bound"):
		return fmt.Errorf("%s uses Chrome App-Bound Encryption (v20), which blocks external cookie reading on Windows. Use Sign in with WebView or import from Firefox instead.", label)
	case strings.Contains(msg, "being used by another process") ||
		strings.Contains(msg, "sharing violation") ||
		strings.Contains(msg, "database is locked") ||
		strings.Contains(msg, "locked") ||
		strings.Contains(msg, "busy"):
		return fmt.Errorf("%s's cookie database is currently locked. Close %s completely and try again, or use Sign in with WebView.", label, label)
	default:
		return fmt.Errorf("No signed-in YouTube Music session was found in %s. Sign into music.youtube.com in that browser or use Sign in with WebView.", label)
	}
}

// BrowserDisplayName returns the human-readable name for a browser identifier.
func BrowserDisplayName(browser string) string {
	key := strings.ToLower(strings.TrimSpace(browser))
	if name, ok := browserDisplayNames[key]; ok {
		return name
	}
	if key == "" {
		return "Browser"
	}
	return strings.ToUpper(key[:1]) + key[1:]
}

func formatBrowserLabel(browser, profile string) string {
	name := BrowserDisplayName(browser)
	if profile != "" {
		return name + " · " + profile
	}
	return name
}
