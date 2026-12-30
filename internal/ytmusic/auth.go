package ytmusic

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/miukyo/innertubex"
	"github.com/miukyo/innertubex/cipher"
	"github.com/miukyo/innertubex/extraction"
	"github.com/miukyo/innertubex/models"

	"takt/internal/domain"
)

const (
	maxAuthResponseBytes  = 1024 * 1024
	maxScopeResponseBytes = 2 * 1024 * 1024
	musicOrigin           = "https://music.youtube.com"
	musicHomeURL          = musicOrigin + "/"
	scopeRefreshCooldown  = 15 * time.Second
	maxScopeRedirects     = 5
)

var (
	ytcfgLoggedInRe          = regexp.MustCompile(`"LOGGED_IN"\s*:\s*(true|false)`)
	ytcfgDataSyncIDRe        = regexp.MustCompile(`"DATASYNC_ID"\s*:\s*"([^"]+)"`)
	ytcfgDelegatedSessionRe  = regexp.MustCompile(`"DELEGATED_SESSION_ID"\s*:\s*"([^"]+)"`)
	ytcfgSessionIndexStrRe   = regexp.MustCompile(`"SESSION_INDEX"\s*:\s*"(\d+)"`)
	ytcfgSessionIndexNumRe   = regexp.MustCompile(`"SESSION_INDEX"\s*:\s*(\d+)`)
	ytcfgVisitorDataRe       = regexp.MustCompile(`"VISITOR_DATA"\s*:\s*"([^"]+)"`)
	ytcfgClientVersionRe     = regexp.MustCompile(`"INNERTUBE_CLIENT_VERSION"\s*:\s*"([^"]+)"`)
	ytcfgSTSRe               = regexp.MustCompile(`"(?:STS|signatureTimestamp)"\s*:\s*(\d{4,6})`)
	scopeRotatingCookieNames = map[string]struct{}{
		"__Secure-1PSIDTS":   {},
		"__Secure-3PSIDTS":   {},
		"SIDCC":              {},
		"__Secure-1PSIDCC":   {},
		"__Secure-3PSIDCC":   {},
		"SAPISID":            {},
		"__Secure-1PAPISID":  {},
		"__Secure-3PAPISID":  {},
		"SID":                {},
		"__Secure-1PSID":     {},
		"__Secure-3PSID":     {},
		"LOGIN_INFO":         {},
		"HSID":               {},
		"SSID":               {},
		"APISID":             {},
		"SOCS":               {},
		"YSC":                {},
		"VISITOR_INFO1_LIVE": {},
		"__Secure-YEC":       {},
	}
)

var (
	// ErrNotAuthenticated indicates YouTube Music did not return a signed-in account.
	ErrNotAuthenticated = errors.New("not signed in to YouTube Music")
	// ErrMissingAuthCookies indicates supplied cookies lack SAPISID-family signing tokens.
	ErrMissingAuthCookies = errors.New("cookies do not contain required YouTube Music authentication tokens")
)

// AuthSessionInfo summarizes the verified signed-in YouTube Music account and routing IDs.
type AuthSessionInfo struct {
	Account            domain.AccountInfo
	DataSyncID         string
	DelegatedSessionID string
	AuthUser           string
	CookieHeader       string
	VisitorData        string
	ClientVersion      string
}

// SessionScope holds auth and routing metadata parsed from https://music.youtube.com/ ytcfg.
type SessionScope struct {
	LoggedInKnown      bool
	LoggedIn           bool
	DataSyncID         string
	DelegatedSessionID string
	AuthUser           string
	VisitorData        string
	ClientVersion      string
	SignatureTimestamp int
	UpdatedCookies     map[string]string
}

// NormalizeDataSyncID returns the active identity half of YouTube's DATASYNC_ID
// ("account||delegated"), matching BitChord's DataSyncId.kt.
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

func resolveDataSyncID(pageID, rawDataSyncID string) string {
	if p := strings.TrimSpace(pageID); p != "" {
		return p
	}
	return NormalizeDataSyncID(rawDataSyncID)
}

func stripAccountsHostCookies(cookieHeader string) string {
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

func newClientWithHTTP(hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{}
	}
	it := innertubex.New(hc)
	store := cipher.NewRemotePlayerConfigStore(hc, nil)
	cipherSvc := cipher.NewService(hc, store)
	cfgParser := extraction.NewYtConfigParser(hc, it, store, cipherSvc, nil)
	ext := extraction.NewInnerTubeExtractor(
		cfgParser,
		cipherSvc,
		it,
	)
	return &Client{
		apiHC:          hc,
		streamHC:       hc,
		it:             it,
		playerCfgStore: store,
		cipherSvc:      cipherSvc,
		ytCfgParser:    cfgParser,
		extractor:      ext,
		hedgeDelay:     defaultHedgeDelay,
	}
}

func (c *Client) resetScopeAndHealth() {
	c.scopeMu.Lock()
	c.scopeSyncedCookie = ""
	c.scopeAttemptedCookie = ""
	c.lastScopeRefreshAt = time.Time{}
	c.lastScopeOK = false
	c.scopeMu.Unlock()

	c.streamMu.Lock()
	c.signedInFailures = 0
	c.signedInPausedUntil = time.Time{}
	c.resolvedCache = nil
	c.refusedProfiles = nil
	c.streamMu.Unlock()
	c.trackMetaMu.Lock()
	c.atrByCPN = nil
	c.usedCPNs = nil
	c.trackMetaMu.Unlock()
	c.resetExtractor()
}

// SetAuthSession activates YouTube Music cookie authentication on the underlying InnerTube client.
func (c *Client) SetAuthSession(cookie, dataSyncID, delegatedSessionID, authUser string) error {
	if c == nil || c.it == nil {
		return nil
	}
	cookie = stripAccountsHostCookies(cookie)
	if strings.TrimSpace(cookie) == "" {
		c.ClearAuthSession()
		return nil
	}
	newSap := innertubex.ResolveSapisidValue(cookie)
	if newSap == "" {
		return ErrMissingAuthCookies
	}
	dataSyncID = NormalizeDataSyncID(dataSyncID)
	delegatedSessionID = strings.TrimSpace(delegatedSessionID)
	if strings.TrimSpace(authUser) == "" {
		authUser = "0"
	}
	cur := c.it.SessionSnapshot()
	sameAccount := cur.UseLoginForBrowse && cur.Sapisid != "" && cur.Sapisid == newSap
	if sameAccount && cur.DataSyncID == dataSyncID && cur.DelegatedSessionID == delegatedSessionID && cur.AuthUser == authUser {
		return c.it.RefreshCookies(cookie)
	}
	visitorData := ""
	if sameAccount {
		visitorData = cur.VisitorData
	}
	err := c.it.ReplaceSession(cookie, visitorData, dataSyncID, authUser, true, delegatedSessionID)
	if err == nil {
		if !sameAccount {
			c.lastAuthChangedAtMs.Store(time.Now().UnixMilli())
			c.resetScopeAndHealth()
		} else {
			c.clearStreamCaches()
		}
	}
	return err
}

// AdoptSessionScope records scope metadata captured from a live signed-in WebView
// page so subsequent requests use its clientVersion and visitorData without
// immediately re-fetching music.youtube.com.
func (c *Client) AdoptSessionScope(dataSyncID, delegatedSessionID, authUser, visitorData, clientVersion string) {
	if c == nil || c.it == nil {
		return
	}
	if cv := strings.TrimSpace(clientVersion); cv != "" {
		c.it.SetWebRemixClientVersion(cv)
	}
	if vd := strings.TrimSpace(visitorData); vd != "" {
		c.it.SetVisitorData(vd)
	}
	snap := c.it.SessionSnapshot()
	if strings.TrimSpace(snap.Cookie) != "" {
		nextSync := snap.DataSyncID
		if s := resolveDataSyncID(delegatedSessionID, dataSyncID); s != "" {
			nextSync = s
		}
		nextDelegated := snap.DelegatedSessionID
		if d := strings.TrimSpace(delegatedSessionID); d != "" {
			nextDelegated = d
		}
		nextAU := snap.AuthUser
		if a := strings.TrimSpace(authUser); a != "" {
			nextAU = a
		}
		if nextAU == "" {
			nextAU = "0"
		}
		if nextSync != snap.DataSyncID || nextDelegated != snap.DelegatedSessionID || nextAU != snap.AuthUser {
			_ = c.it.ReplaceSession(snap.Cookie, snap.VisitorData, nextSync, nextAU, true, nextDelegated)
			snap = c.it.SessionSnapshot()
		}
		c.scopeMu.Lock()
		c.scopeSyncedCookie = snap.Cookie
		c.scopeAttemptedCookie = snap.Cookie
		c.lastScopeOK = true
		c.scopeMu.Unlock()
	}
}

// ClearAuthSession removes active cookies and account identifiers from the InnerTube client.
func (c *Client) ClearAuthSession() {
	if c == nil || c.it == nil {
		return
	}
	_ = c.it.ReplaceSession("", "", "", "0", false, "")
	c.lastAuthChangedAtMs.Store(time.Now().UnixMilli())
	c.resetScopeAndHealth()
}

// IsAuthenticated reports whether the InnerTube client currently has cookie + SAPISID auth.
func (c *Client) IsAuthenticated() bool {
	return c != nil && c.it != nil && c.it.HasSapCookieAuth()
}

// SessionGeneration reports the monotonic revision of the active InnerTube session.
func (c *Client) SessionGeneration() int64 {
	if c == nil || c.it == nil {
		return 0
	}
	return c.it.SessionSnapshot().Generation
}

// FetchAccountInfo loads profile metadata and active channel IDs for the current session.
func (c *Client) FetchAccountInfo(ctx context.Context) (AuthSessionInfo, error) {
	if c == nil || c.it == nil {
		return AuthSessionInfo{}, ErrNotAuthenticated
	}
	if !c.it.HasSapCookieAuth() {
		return AuthSessionInfo{}, ErrNotAuthenticated
	}
	info, err := fetchAccountInfoFromIT(ctx, c.it, c.apiHC)
	if err == nil && (info.CookieHeader != "" || info.DataSyncID != "" || info.DelegatedSessionID != "") {
		c.notifySessionRefreshed(info.CookieHeader, info.DataSyncID, info.DelegatedSessionID, info.AuthUser)
	}
	return info, err
}

// VerifyCookieSession validates cookie against YouTube Music without mutating the live client session.
func (c *Client) VerifyCookieSession(ctx context.Context, cookie string) (AuthSessionInfo, error) {
	if c == nil || c.it == nil {
		return AuthSessionInfo{}, ErrNotAuthenticated
	}
	cookie = stripAccountsHostCookies(cookie)
	if strings.TrimSpace(cookie) == "" || innertubex.ResolveSapisidValue(cookie) == "" {
		return AuthSessionInfo{}, ErrMissingAuthCookies
	}
	iso := c.it.CreateIsolatedSession(false)
	defer iso.Close()
	if err := iso.ReplaceSession(cookie, "", "", "0", true, ""); err != nil {
		return AuthSessionInfo{}, err
	}
	if !iso.HasSapCookieAuth() {
		return AuthSessionInfo{}, ErrMissingAuthCookies
	}
	return fetchAccountInfoFromIT(ctx, iso, c.apiHC)
}

func (c *Client) notifySessionRefreshed(cookie, dataSyncID, delegatedSessionID, authUser string) {
	c.scopeMu.Lock()
	cb := c.onSessionRefreshed
	c.scopeMu.Unlock()
	if cb != nil {
		cb(cookie, dataSyncID, delegatedSessionID, authUser)
	}
}

// EnsureSessionScope fetches https://music.youtube.com/ ytcfg once per active cookie
// to adopt the live WEB_REMIX clientVersion, session-bound visitorData, and routing IDs.
func (c *Client) EnsureSessionScope(ctx context.Context) bool {
	if c == nil || c.it == nil || !c.it.HasSapCookieAuth() {
		return false
	}
	snap := c.it.SessionSnapshot()
	c.scopeMu.Lock()
	if !c.scopeInFlight && c.scopeAttemptedCookie == snap.Cookie {
		synced := c.scopeSyncedCookie == snap.Cookie
		c.scopeMu.Unlock()
		return synced
	}
	c.scopeMu.Unlock()
	_, ok, _ := c.syncSessionScope(ctx, false)
	return ok
}

// RefreshSessionScope re-fetches https://music.youtube.com/ ytcfg to refresh rotating
// cookies, clientVersion, and routing IDs. When force is false, calls within
// scopeRefreshCooldown are skipped.
func (c *Client) RefreshSessionScope(ctx context.Context, force bool) (SessionScope, error) {
	scope, _, err := c.syncSessionScope(ctx, force)
	return scope, err
}

func (c *Client) refreshSessionScope(ctx context.Context) bool {
	_, ok, _ := c.syncSessionScope(ctx, false)
	return ok
}

func (c *Client) syncSessionScope(ctx context.Context, force bool) (SessionScope, bool, error) {
	if c == nil || c.it == nil || !c.it.HasSapCookieAuth() {
		return SessionScope{}, false, ErrNotAuthenticated
	}
	c.scopeMu.Lock()
	if c.scopeInFlight {
		wait := c.scopeWait
		c.scopeMu.Unlock()
		select {
		case <-wait:
			c.scopeMu.Lock()
			ok := c.lastScopeOK
			c.scopeMu.Unlock()
			return SessionScope{}, ok, nil
		case <-ctx.Done():
			return SessionScope{}, false, ctx.Err()
		}
	}
	if !force && !c.lastScopeRefreshAt.IsZero() && time.Since(c.lastScopeRefreshAt) < scopeRefreshCooldown {
		c.scopeMu.Unlock()
		return SessionScope{}, false, nil
	}
	wait := make(chan struct{})
	c.scopeInFlight = true
	c.scopeWait = wait
	c.lastScopeOK = false
	c.lastScopeRefreshAt = time.Now()
	c.scopeMu.Unlock()

	var (
		scope SessionScope
		ok    bool
		err   error
	)
	defer func() {
		c.scopeMu.Lock()
		c.lastScopeOK = ok
		c.scopeInFlight = false
		close(wait)
		c.scopeWait = nil
		c.scopeMu.Unlock()
	}()

	snap := c.it.SessionSnapshot()
	scope, err = fetchSessionScope(ctx, c.apiHC, snap)
	if err != nil {
		return scope, false, err
	}
	// Discard results if the active account changed while fetching.
	cur := c.it.SessionSnapshot()
	if cur.Cookie != snap.Cookie && cur.Sapisid != snap.Sapisid {
		return SessionScope{}, false, innertubex.ErrSessionChanged
	}
	c.scopeMu.Lock()
	c.scopeAttemptedCookie = snap.Cookie
	c.scopeMu.Unlock()

	if scope.ClientVersion != "" {
		c.it.SetWebRemixClientVersion(scope.ClientVersion)
	}
	if scope.SignatureTimestamp > 0 {
		c.setCachedSTS(scope.SignatureTimestamp)
	}
	if !scope.LoggedInKnown || !scope.LoggedIn {
		return scope, false, nil
	}
	mergedCookie, cookieChanged := applySessionScope(c.it, cur, scope)
	after := c.it.SessionSnapshot()
	c.scopeMu.Lock()
	c.scopeAttemptedCookie = after.Cookie
	c.scopeSyncedCookie = after.Cookie
	c.scopeMu.Unlock()
	if cookieChanged ||
		(scope.DataSyncID != "" && scope.DataSyncID != cur.DataSyncID) ||
		(scope.DelegatedSessionID != "" && scope.DelegatedSessionID != cur.DelegatedSessionID) ||
		(scope.AuthUser != "" && scope.AuthUser != cur.AuthUser) {
		c.notifySessionRefreshed(mergedCookie, after.DataSyncID, after.DelegatedSessionID, after.AuthUser)
	}
	ok = true
	return scope, true, nil
}

func applySessionScope(it *innertubex.InnerTube, snap innertubex.SessionSnapshot, scope SessionScope) (string, bool) {
	if scope.ClientVersion != "" {
		it.SetWebRemixClientVersion(scope.ClientVersion)
	}
	if !scope.LoggedIn {
		return snap.Cookie, false
	}
	cookie := snap.Cookie
	cookieChanged := false
	if len(scope.UpdatedCookies) > 0 {
		merged := mergeCookieHeaderValues(snap.Cookie, scope.UpdatedCookies)
		if merged != snap.Cookie {
			cookie = merged
			cookieChanged = true
		}
	}
	dataSyncID := snap.DataSyncID
	if scope.DataSyncID != "" {
		dataSyncID = scope.DataSyncID
	}
	delegatedID := snap.DelegatedSessionID
	if scope.DelegatedSessionID != "" {
		delegatedID = scope.DelegatedSessionID
	}
	authUser := snap.AuthUser
	if scope.AuthUser != "" {
		authUser = scope.AuthUser
	}
	if authUser == "" {
		authUser = "0"
	}
	visitorData := snap.VisitorData
	if scope.VisitorData != "" {
		visitorData = scope.VisitorData
	}

	routingChanged := dataSyncID != snap.DataSyncID || delegatedID != snap.DelegatedSessionID || authUser != snap.AuthUser
	switch {
	case routingChanged:
		_ = it.ReplaceSession(cookie, visitorData, dataSyncID, authUser, true, delegatedID)
	case cookieChanged && visitorData != snap.VisitorData:
		_ = it.RefreshCookies(cookie)
		it.SetVisitorData(visitorData)
	case cookieChanged:
		_ = it.RefreshCookies(cookie)
	case visitorData != snap.VisitorData:
		it.SetVisitorData(visitorData)
	}
	return cookie, cookieChanged
}

func sapisidAuthHeader(origin, sapisid string, now time.Time) string {
	sapisid = strings.TrimSpace(sapisid)
	if sapisid == "" {
		return ""
	}
	ts := now.Unix()
	sum := sha1.Sum([]byte(fmt.Sprintf("%d %s %s", ts, sapisid, origin)))
	return fmt.Sprintf("SAPISIDHASH %d_%s", ts, hex.EncodeToString(sum[:]))
}

func isYouTubeShellHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "music.youtube.com" || h == "www.youtube.com" || h == "youtube.com"
}

func isGoogleAccountsHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return h == "accounts.google.com" || h == "accounts.youtube.com"
}

func scopeHTTPClient(base *http.Client) *http.Client {
	cp := &http.Client{Timeout: 15 * time.Second}
	if base != nil {
		cp.Transport = base.Transport
		if base.Timeout > 0 && base.Timeout < cp.Timeout {
			cp.Timeout = base.Timeout
		}
	}
	cp.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return cp
}

func fetchSessionScope(ctx context.Context, baseHC *http.Client, snap innertubex.SessionSnapshot) (SessionScope, error) {
	cleanCookie := stripAccountsHostCookies(snap.Cookie)
	if strings.TrimSpace(cleanCookie) == "" {
		return SessionScope{}, ErrNotAuthenticated
	}
	hc := scopeHTTPClient(baseHC)
	curURL := musicHomeURL
	accumulated := make(map[string]string)
	now := time.Now()
	sapisid := snap.Sapisid
	if sapisid == "" {
		sapisid = innertubex.ResolveSapisidValue(cleanCookie)
	}

	var (
		resp *http.Response
		err  error
	)
	for range maxScopeRedirects + 1 {
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, curURL, nil)
		if reqErr != nil {
			return SessionScope{}, reqErr
		}
		req.Header.Set("User-Agent", models.ClientWebRemix.UserAgent)
		req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
		req.Header.Set("Accept-Language", snap.Locale.AcceptLanguageHeader())
		reqCookie := cleanCookie
		if len(accumulated) > 0 {
			reqCookie = mergeCookieHeaderValues(reqCookie, accumulated)
		}
		req.Header.Set("Cookie", innertubex.InjectPrefCookie(reqCookie, snap.Locale.HL, snap.Locale.GL))
		if auth := sapisidAuthHeader(musicOrigin, sapisid, now); auth != "" {
			req.Header.Set("Authorization", auth)
		}

		resp, err = hc.Do(req)
		if err != nil {
			return SessionScope{}, err
		}
		for k, v := range collectRotatingSetCookies(resp.Header.Values("Set-Cookie"), now) {
			accumulated[k] = v
		}
		if resp.StatusCode < 300 || resp.StatusCode >= 400 {
			break
		}
		loc := resp.Header.Get("Location")
		_ = resp.Body.Close()
		resp = nil
		if loc == "" {
			return SessionScope{}, &innertubex.HTTPStatusError{Operation: "fetchSessionScope", StatusCode: http.StatusFound}
		}
		base, pErr := url.Parse(curURL)
		if pErr != nil {
			return SessionScope{}, pErr
		}
		rel, pErr := url.Parse(loc)
		if pErr != nil {
			return SessionScope{}, pErr
		}
		next := base.ResolveReference(rel)
		if !strings.EqualFold(next.Scheme, "https") {
			return SessionScope{}, &innertubex.HTTPStatusError{Operation: "fetchSessionScope", StatusCode: http.StatusFound}
		}
		if isGoogleAccountsHost(next.Hostname()) {
			return SessionScope{LoggedInKnown: true, LoggedIn: false}, nil
		}
		if !isYouTubeShellHost(next.Hostname()) {
			return SessionScope{}, &innertubex.HTTPStatusError{Operation: "fetchSessionScope", StatusCode: http.StatusFound}
		}
		curURL = next.String()
	}
	if resp == nil {
		return SessionScope{}, &innertubex.HTTPStatusError{Operation: "fetchSessionScope", StatusCode: http.StatusFound}
	}
	body, err := innertubex.ReadTextLimited(resp, maxScopeResponseBytes)
	if err != nil {
		return SessionScope{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return SessionScope{}, &innertubex.HTTPStatusError{Operation: "fetchSessionScope", StatusCode: resp.StatusCode}
	}
	scope := parseSessionScopeHTML(body)
	if len(accumulated) > 0 {
		scope.UpdatedCookies = accumulated
	}
	return scope, nil
}

func parseSessionScopeHTML(html string) SessionScope {
	var scope SessionScope
	if m := ytcfgLoggedInRe.FindStringSubmatch(html); len(m) == 2 {
		scope.LoggedInKnown = true
		scope.LoggedIn = m[1] == "true"
	}
	if m := ytcfgDelegatedSessionRe.FindStringSubmatch(html); len(m) == 2 {
		scope.DelegatedSessionID = strings.TrimSpace(unescapeJSONString(m[1]))
	}
	rawDataSyncID := ""
	if m := ytcfgDataSyncIDRe.FindStringSubmatch(html); len(m) == 2 {
		rawDataSyncID = unescapeJSONString(m[1])
	}
	scope.DataSyncID = resolveDataSyncID(scope.DelegatedSessionID, rawDataSyncID)
	if m := ytcfgSessionIndexStrRe.FindStringSubmatch(html); len(m) == 2 {
		scope.AuthUser = m[1]
	} else if m := ytcfgSessionIndexNumRe.FindStringSubmatch(html); len(m) == 2 {
		scope.AuthUser = m[1]
	}
	if m := ytcfgVisitorDataRe.FindStringSubmatch(html); len(m) == 2 {
		scope.VisitorData = strings.TrimSpace(unescapeJSONString(m[1]))
	}
	if m := ytcfgClientVersionRe.FindStringSubmatch(html); len(m) == 2 {
		scope.ClientVersion = strings.TrimSpace(unescapeJSONString(m[1]))
	}
	if m := ytcfgSTSRe.FindStringSubmatch(html); len(m) == 2 {
		if v, err := strconv.Atoi(m[1]); err == nil && v > 0 {
			scope.SignatureTimestamp = v
		}
	}
	return scope
}

func unescapeJSONString(raw string) string {
	var out string
	if json.Unmarshal([]byte(`"`+raw+`"`), &out) == nil {
		return out
	}
	return raw
}

func collectRotatingSetCookies(headers []string, now time.Time) map[string]string {
	var out map[string]string
	for _, raw := range headers {
		parts := strings.Split(raw, ";")
		if len(parts) == 0 {
			continue
		}
		eq := strings.IndexByte(parts[0], '=')
		if eq <= 0 {
			continue
		}
		name := strings.TrimSpace(parts[0][:eq])
		if _, ok := scopeRotatingCookieNames[name]; !ok {
			continue
		}
		val := strings.Trim(strings.TrimSpace(parts[0][eq+1:]), `"`)
		if val == "" || strings.EqualFold(val, "EXPIRED") || strings.EqualFold(val, "deleted") {
			continue
		}
		expired := false
		for _, attr := range parts[1:] {
			a := strings.TrimSpace(attr)
			if len(a) >= 8 && strings.EqualFold(a[:8], "max-age=") {
				if sec, err := strconv.Atoi(strings.TrimSpace(a[8:])); err == nil && sec <= 0 {
					expired = true
					break
				}
			} else if len(a) >= 8 && strings.EqualFold(a[:8], "expires=") {
				if exp, err := http.ParseTime(strings.TrimSpace(a[8:])); err == nil && !exp.After(now) {
					expired = true
					break
				}
			}
		}
		if expired {
			continue
		}
		if out == nil {
			out = make(map[string]string, 2)
		}
		out[name] = val
	}
	return out
}

func mergeCookieHeaderValues(header string, updates map[string]string) string {
	if len(updates) == 0 {
		return header
	}
	var parts []string
	seen := make(map[string]struct{}, len(updates))
	for _, raw := range strings.Split(header, ";") {
		part := strings.TrimSpace(raw)
		if part == "" {
			continue
		}
		eq := strings.IndexByte(part, '=')
		if eq <= 0 {
			parts = append(parts, part)
			continue
		}
		name := strings.TrimSpace(part[:eq])
		if newVal, ok := updates[name]; ok {
			parts = append(parts, name+"="+newVal)
			seen[name] = struct{}{}
		} else {
			parts = append(parts, part)
		}
	}
	var extra []string
	for name := range updates {
		if _, ok := seen[name]; !ok {
			extra = append(extra, name)
		}
	}
	slices.Sort(extra)
	for _, name := range extra {
		parts = append(parts, name+"="+updates[name])
	}
	return strings.Join(parts, "; ")
}

func isDefinitiveScopeStatus(status int) bool {
	return status == http.StatusNotFound || status == http.StatusUnauthorized || status == http.StatusForbidden
}

func collectObjectsByKey(root any, targetKey string, out *[]map[string]any) {
	switch node := root.(type) {
	case map[string]any:
		if v, ok := node[targetKey]; ok {
			if m, ok := v.(map[string]any); ok {
				*out = append(*out, m)
			}
		}
		for _, v := range node {
			collectObjectsByKey(v, targetKey, out)
		}
	case []any:
		for _, v := range node {
			collectObjectsByKey(v, targetKey, out)
		}
	}
}

func findStringByKey(root any, targetKey string) string {
	switch node := root.(type) {
	case map[string]any:
		if v, ok := node[targetKey]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
		for _, v := range node {
			if s := findStringByKey(v, targetKey); s != "" {
				return s
			}
		}
	case []any:
		for _, v := range node {
			if s := findStringByKey(v, targetKey); s != "" {
				return s
			}
		}
	}
	return ""
}

func extractRunsOrSimpleText(v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	if runs, ok := m["runs"].([]any); ok && len(runs) > 0 {
		var b strings.Builder
		for _, r := range runs {
			if rm, ok := r.(map[string]any); ok {
				if txt, ok := rm["text"].(string); ok {
					b.WriteString(txt)
				}
			}
		}
		if s := strings.TrimSpace(b.String()); s != "" {
			return s
		}
	}
	if st, ok := m["simpleText"].(string); ok {
		return strings.TrimSpace(st)
	}
	return ""
}

func extractBestThumbURL(v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	thumbs, ok := m["thumbnails"].([]any)
	if !ok || len(thumbs) == 0 {
		return ""
	}
	bestURL := ""
	bestWidth := -1
	for _, t := range thumbs {
		tm, ok := t.(map[string]any)
		if !ok {
			continue
		}
		u, _ := tm["url"].(string)
		u = strings.TrimSpace(u)
		if u == "" {
			continue
		}
		w := 0
		if wf, ok := tm["width"].(float64); ok {
			w = int(wf)
		}
		if bestURL == "" || w >= bestWidth {
			bestURL = u
			bestWidth = w
		}
	}
	return bestURL
}

func parseAccountMenuHeaderJSON(body string) (domain.AccountInfo, bool) {
	var root any
	if err := json.Unmarshal([]byte(body), &root); err != nil {
		return domain.AccountInfo{}, false
	}
	var headers []map[string]any
	collectObjectsByKey(root, "activeAccountHeaderRenderer", &headers)
	if len(headers) == 0 {
		return domain.AccountInfo{}, false
	}
	h := headers[0]
	name := extractRunsOrSimpleText(h["accountName"])
	email := extractRunsOrSimpleText(h["email"])
	handle := extractRunsOrSimpleText(h["channelHandle"])
	if name == "" && email == "" {
		return domain.AccountInfo{}, false
	}
	if name == "" || name == "Unknown" {
		name = email
	}
	return domain.AccountInfo{
		Name:          name,
		Email:         email,
		ChannelHandle: handle,
		AvatarURL:     domain.HighResThumb(extractBestThumbURL(h["accountPhoto"]), 160),
	}, true
}

func parseSelectedAccountTokens(body string) (pageID, dataSyncID string, found bool) {
	var root any
	if err := json.Unmarshal([]byte(body), &root); err != nil {
		return "", "", false
	}
	var items []map[string]any
	collectObjectsByKey(root, "accountItem", &items)
	for _, item := range items {
		selected, _ := item["isSelected"].(bool)
		if !selected {
			continue
		}
		p := findStringByKey(item, "pageId")
		d := NormalizeDataSyncID(findStringByKey(item, "datasyncIdToken"))
		if p != "" || d != "" {
			return p, d, true
		}
	}
	return "", "", false
}

func fetchAccountMenuHeader(ctx context.Context, it *innertubex.InnerTube) (domain.AccountInfo, int, error) {
	resp, err := it.AccountMenu(ctx, models.ClientWebRemix)
	if errors.Is(err, innertubex.ErrSessionChanged) && ctx.Err() == nil {
		resp, err = it.AccountMenu(ctx, models.ClientWebRemix)
	}
	if err != nil {
		return domain.AccountInfo{}, 0, err
	}
	body, err := innertubex.ReadTextLimited(resp, maxAuthResponseBytes)
	if err != nil {
		return domain.AccountInfo{}, resp.StatusCode, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return domain.AccountInfo{}, resp.StatusCode, ErrNotAuthenticated
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return domain.AccountInfo{}, resp.StatusCode, fmt.Errorf("account check failed with HTTP %d", resp.StatusCode)
	}
	acct, ok := parseAccountMenuHeaderJSON(body)
	if !ok {
		return domain.AccountInfo{}, resp.StatusCode, ErrNotAuthenticated
	}
	return acct, resp.StatusCode, nil
}

func fetchAccountInfoFromIT(ctx context.Context, it *innertubex.InnerTube, hc *http.Client) (AuthSessionInfo, error) {
	acct, statusCode, err := fetchAccountMenuHeader(ctx, it)
	var scope SessionScope
	var refreshedCookie string

	if errors.Is(err, ErrNotAuthenticated) && ctx.Err() == nil {
		origSnap := it.SessionSnapshot()
		var scopeErr error
		scope, scopeErr = fetchSessionScope(ctx, hc, origSnap)
		if scopeErr == nil && scope.ClientVersion != "" {
			it.SetWebRemixClientVersion(scope.ClientVersion)
		}
		if scopeErr == nil && scope.LoggedInKnown && scope.LoggedIn {
			mergedCookie, cookieChanged := applySessionScope(it, origSnap, scope)
			if cookieChanged {
				refreshedCookie = mergedCookie
			}
			acct, statusCode, err = fetchAccountMenuHeader(ctx, it)
			if errors.Is(err, ErrNotAuthenticated) && (origSnap.DataSyncID != "" || origSnap.DelegatedSessionID != "" || scope.DataSyncID != "" || scope.DelegatedSessionID != "") {
				cur := it.SessionSnapshot()
				_ = it.ReplaceSession(cur.Cookie, cur.VisitorData, "", "0", true, "")
				acct, statusCode, err = fetchAccountMenuHeader(ctx, it)
			}
			if errors.Is(err, ErrNotAuthenticated) && (statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden) {
				return AuthSessionInfo{}, fmt.Errorf("account menu unavailable while signed in (HTTP %d)", statusCode)
			}
		} else if scopeErr != nil && (statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden) {
			var httpErr *innertubex.HTTPStatusError
			if !errors.As(scopeErr, &httpErr) || !isDefinitiveScopeStatus(httpErr.StatusCode) {
				return AuthSessionInfo{}, scopeErr
			}
		}
	}
	if err != nil {
		return AuthSessionInfo{}, err
	}

	snap := it.SessionSnapshot()
	authUser := snap.AuthUser
	if strings.TrimSpace(authUser) == "" {
		authUser = "0"
	}
	// Preserve existing routing IDs unless the shell or accounts list provides newer values.
	dataSyncID := snap.DataSyncID
	if scope.DataSyncID != "" {
		dataSyncID = scope.DataSyncID
	}
	delegatedID := snap.DelegatedSessionID
	if scope.DelegatedSessionID != "" {
		delegatedID = scope.DelegatedSessionID
	}
	visitorData := snap.VisitorData
	if scope.VisitorData != "" {
		visitorData = scope.VisitorData
	}
	clientVersion := it.WebRemixClientVersion()
	if scope.ClientVersion != "" {
		clientVersion = scope.ClientVersion
	}

	info := AuthSessionInfo{
		Account:            acct,
		DataSyncID:         NormalizeDataSyncID(dataSyncID),
		DelegatedSessionID: strings.TrimSpace(delegatedID),
		AuthUser:           authUser,
		CookieHeader:       refreshedCookie,
		VisitorData:        visitorData,
		ClientVersion:      clientVersion,
	}

	// Best-effort lookup for selected personal or brand channel routing IDs.
	if listResp, listErr := it.AccountsList(ctx, models.ClientWebRemix); listErr == nil {
		if listBody, readErr := innertubex.ReadTextLimited(listResp, maxAuthResponseBytes); readErr == nil && listResp.StatusCode >= 200 && listResp.StatusCode < 300 {
			if pageID, syncID, ok := parseSelectedAccountTokens(listBody); ok {
				if pageID != "" {
					info.DelegatedSessionID = pageID
				}
				if syncID != "" {
					info.DataSyncID = syncID
				}
			}
		}
	}

	return info, nil
}
