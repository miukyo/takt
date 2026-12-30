package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"time"

	"github.com/miukyo/innertubex"
	"github.com/miukyo/innertubex/utils"

	"takt/internal/domain"
)

// Cookie is a WebView cookie candidate for YouTube Music authentication.
type Cookie struct {
	Name     string
	Value    string
	Domain   string
	Path     string
	Expires  time.Time
	Secure   bool
	HTTPOnly bool
}

// SessionData is the encrypted session payload for a single YouTube Music account.
type SessionData struct {
	ID                 string             `json:"id,omitempty"`
	Version            int                `json:"version"`
	CookieHeader       string             `json:"cookieHeader"`
	DataSyncID         string             `json:"dataSyncID,omitempty"`
	DelegatedSessionID string             `json:"delegatedSessionID,omitempty"`
	AuthUser           string             `json:"authUser,omitempty"`
	Source             string             `json:"source,omitempty"`
	Account            domain.AccountInfo `json:"account"`
	SavedAt            int64              `json:"savedAt"`
}

// SessionVault stores one or more encrypted YouTube Music account sessions and
// decodes legacy v1 single-session payloads seamlessly.
type SessionVault struct {
	Version  int           `json:"version"`
	ActiveID string        `json:"activeId,omitempty"`
	Accounts []SessionData `json:"accounts,omitempty"`

	// Legacy v1 single-session fields read during transparent migration.
	CookieHeader       string             `json:"cookieHeader,omitempty"`
	DataSyncID         string             `json:"dataSyncID,omitempty"`
	DelegatedSessionID string             `json:"delegatedSessionID,omitempty"`
	AuthUser           string             `json:"authUser,omitempty"`
	Source             string             `json:"source,omitempty"`
	Account            domain.AccountInfo `json:"account,omitempty"`
	SavedAt            int64              `json:"savedAt,omitempty"`
}

// AccountSessionID derives a deterministic identifier for a YouTube Music session.
func AccountSessionID(data SessionData) string {
	if syncID := ResolveDataSyncID(data.DelegatedSessionID, data.DataSyncID); syncID != "" {
		return "sync:" + syncID
	}
	if email := strings.ToLower(strings.TrimSpace(data.Account.Email)); email != "" {
		return "email:" + email
	}
	if handle := strings.ToLower(strings.TrimSpace(data.Account.ChannelHandle)); handle != "" {
		return "handle:" + handle
	}
	if sap := innertubex.ResolveSapisidValue(data.CookieHeader); sap != "" {
		sum := sha256.Sum256([]byte(sap))
		return "sap:" + hex.EncodeToString(sum[:8])
	}
	if name := strings.ToLower(strings.TrimSpace(data.Account.Name)); name != "" {
		return "name:" + name
	}
	return "default"
}

// Normalize migrates legacy v1 fields, ensures every entry has a valid ID,
// deduplicates entries by ID, validates ActiveID, and clears legacy fields.
func (v *SessionVault) Normalize() {
	if len(v.Accounts) == 0 && strings.TrimSpace(v.CookieHeader) != "" {
		v.Accounts = []SessionData{{
			Version:            v.Version,
			CookieHeader:       v.CookieHeader,
			DataSyncID:         v.DataSyncID,
			DelegatedSessionID: v.DelegatedSessionID,
			AuthUser:           v.AuthUser,
			Source:             v.Source,
			Account:            v.Account,
			SavedAt:            v.SavedAt,
		}}
	}
	v.CookieHeader = ""
	v.DataSyncID = ""
	v.DelegatedSessionID = ""
	v.AuthUser = ""
	v.Source = ""
	v.Account = domain.AccountInfo{}
	v.SavedAt = 0

	if len(v.Accounts) == 0 {
		v.ActiveID = ""
		return
	}

	deduped := make([]SessionData, 0, len(v.Accounts))
	indexByID := make(map[string]int, len(v.Accounts))
	for _, entry := range v.Accounts {
		if strings.TrimSpace(entry.CookieHeader) == "" {
			continue
		}
		id := strings.TrimSpace(entry.ID)
		if id == "" {
			id = AccountSessionID(entry)
		}
		entry.ID = id
		entry.Account.ID = id
		if idx, exists := indexByID[id]; exists {
			deduped[idx] = entry
		} else {
			indexByID[id] = len(deduped)
			deduped = append(deduped, entry)
		}
	}
	v.Accounts = deduped
	if len(v.Accounts) == 0 {
		v.ActiveID = ""
		return
	}
	if _, ok := indexByID[v.ActiveID]; !ok {
		v.ActiveID = v.Accounts[0].ID
	}
}

// Active returns the currently active account session from the vault.
func (v SessionVault) Active() (SessionData, bool) {
	if len(v.Accounts) == 0 {
		return SessionData{}, false
	}
	for _, entry := range v.Accounts {
		if entry.ID == v.ActiveID {
			return entry, true
		}
	}
	return v.Accounts[0], true
}

var sessionCookieNames = []string{
	"SID",
	"__Secure-1PSID",
	"__Secure-3PSID",
	"LOGIN_INFO",
}

// NormalizeDataSyncID returns the active identity half of YouTube's DATASYNC_ID
// ("account||delegated"). The delegated half after "||" is used when non-empty;
// otherwise the account half before "||" is returned (matching BitChord).
func NormalizeDataSyncID(raw string) string {
	val := strings.TrimSpace(raw)
	if val == "" {
		return ""
	}
	before, after, hasSep := strings.Cut(val, "||")
	if !hasSep {
		return val
	}
	if after = strings.TrimSpace(after); after != "" {
		return after
	}
	return strings.TrimSpace(before)
}

// ResolveDataSyncID prefers an explicit delegated page ID over DATASYNC_ID when
// populating context.user.onBehalfOfUser (matching BitChord).
func ResolveDataSyncID(pageID, rawDataSyncID string) string {
	if p := strings.TrimSpace(pageID); p != "" {
		return p
	}
	return NormalizeDataSyncID(rawDataSyncID)
}

// StripAccountsHostCookies removes accounts.youtube.com host-only cookies
// (LSID, OSID) from a music.youtube.com Cookie header while preserving order.
func StripAccountsHostCookies(cookieHeader string) string {
	if strings.TrimSpace(cookieHeader) == "" {
		return ""
	}
	parts := strings.Split(cookieHeader, ";")
	kept := make([]string, 0, len(parts))
	for _, raw := range parts {
		part := strings.TrimSpace(raw)
		if part == "" {
			continue
		}
		name, _, hasEq := strings.Cut(part, "=")
		if hasEq {
			n := strings.TrimSpace(name)
			if strings.EqualFold(n, "LSID") || strings.EqualFold(n, "OSID") {
				continue
			}
		}
		kept = append(kept, part)
	}
	return strings.Join(kept, "; ")
}

// BuildYouTubeCookieHeader filters, deduplicates, sorts, and formats cookies valid
// for YouTube Music. It returns the normalized Cookie header and whether it contains
// the required YouTube Music authentication cookies.
func BuildYouTubeCookieHeader(cookies []Cookie, now time.Time) (string, bool) {
	chosen := make(map[string]Cookie)
	for _, c := range cookies {
		host := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(c.Domain)), ".")
		name := strings.TrimSpace(c.Name)
		val := strings.TrimSpace(c.Value)
		if host != "youtube.com" && host != "music.youtube.com" {
			continue
		}
		if !c.Expires.IsZero() && !c.Expires.After(now) {
			continue
		}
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
