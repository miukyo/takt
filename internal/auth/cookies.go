package auth

import (
	"slices"
	"strings"
	"time"

	"github.com/miukyo/innertubex"
	"github.com/miukyo/innertubex/utils"

	"takt/internal/domain"
)

// Cookie is a browser or WebView cookie candidate for YouTube Music authentication.
type Cookie struct {
	Name     string
	Value    string
	Domain   string
	Path     string
	Expires  time.Time
	Secure   bool
	HTTPOnly bool
}

// SessionData is the encrypted session payload persisted on disk via Store.
type SessionData struct {
	Version            int                `json:"version"`
	CookieHeader       string             `json:"cookieHeader"`
	DataSyncID         string             `json:"dataSyncID,omitempty"`
	DelegatedSessionID string             `json:"delegatedSessionID,omitempty"`
	AuthUser           string             `json:"authUser,omitempty"`
	Source             string             `json:"source,omitempty"`
	SourceProfileID    string             `json:"sourceProfileID,omitempty"`
	SourceBrowser      string             `json:"sourceBrowser,omitempty"`
	Account            domain.AccountInfo `json:"account"`
	SavedAt            int64              `json:"savedAt"`
}

var sessionCookieNames = []string{
	"SID",
	"__Secure-1PSID",
	"__Secure-3PSID",
	"LOGIN_INFO",
}

// BuildYouTubeCookieHeader filters, deduplicates, sorts, and formats cookies valid
// for YouTube Music. It returns the normalized Cookie header and whether it contains
// the required YouTube Music authentication cookies.
func BuildYouTubeCookieHeader(cookies []Cookie, now time.Time) (string, bool) {
	chosen := make(map[string]Cookie)
	for _, c := range cookies {
		host := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(c.Domain)), ".")
		if host != "youtube.com" && host != "music.youtube.com" {
			continue
		}
		if !c.Expires.IsZero() && !c.Expires.After(now) {
			continue
		}
		name := strings.TrimSpace(c.Name)
		val := strings.TrimSpace(c.Value)
		if name == "" || val == "" {
			continue
		}
		if !isValidCookieToken(name, true) || !isValidCookieToken(val, false) {
			continue
		}
		c.Name = name
		c.Value = val
		c.Domain = host

		if cur, exists := chosen[name]; !exists || cookieBeats(c, cur) {
			chosen[name] = c
		}
	}
	if len(chosen) == 0 {
		return "", false
	}

	names := make([]string, 0, len(chosen))
	for name := range chosen {
		names = append(names, name)
	}
	slices.Sort(names)

	parts := make([]string, len(names))
	for i, name := range names {
		parts[i] = name + "=" + chosen[name].Value
	}
	header := strings.Join(parts, "; ")
	return header, HasRequiredAuthCookies(header)
}

// HasRequiredAuthCookies reports whether cookieHeader includes both a SAPISID-family
// token (for SAPISIDHASH signing) and at least one primary YouTube session cookie.
func HasRequiredAuthCookies(cookieHeader string) bool {
	if strings.TrimSpace(cookieHeader) == "" {
		return false
	}
	if innertubex.ResolveSapisidValue(cookieHeader) == "" {
		return false
	}
	parsed, err := utils.ParseCookieString(cookieHeader)
	if err != nil {
		return false
	}
	for _, name := range sessionCookieNames {
		if strings.TrimSpace(parsed[name]) != "" {
			return true
		}
	}
	return false
}

func cookieBeats(cand, cur Cookie) bool {
	candMusic := cand.Domain == "music.youtube.com"
	curMusic := cur.Domain == "music.youtube.com"
	if candMusic != curMusic {
		return candMusic
	}
	if cand.Expires.IsZero() != cur.Expires.IsZero() {
		return cand.Expires.After(cur.Expires)
	}
	return cand.Expires.After(cur.Expires)
}

func isValidCookieToken(s string, isName bool) bool {
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b < 0x20 || b == 0x7f || b == ';' {
			return false
		}
		if isName && b == '=' {
			return false
		}
	}
	return true
}
