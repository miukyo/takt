package state

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"takt/internal/auth"
	"takt/internal/domain"
	"takt/internal/ytmusic"
)

type stateRoundTripFunc func(*http.Request) (*http.Response, error)

func (f stateRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func fakeJSONResponse(status int, body string, headers http.Header) *http.Response {
	if headers == nil {
		headers = make(http.Header)
	}
	if headers.Get("Content-Type") == "" {
		headers.Set("Content-Type", "application/json")
	}
	return &http.Response{
		StatusCode: status,
		Header:     headers,
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func accountMenuJSON(name, email string) string {
	return fmt.Sprintf(`{
		"actions": [{
			"openPopupAction": {
				"popup": {
					"multiPageMenuRenderer": {
						"header": {
							"activeAccountHeaderRenderer": {
								"accountName": {"runs": [{"text": %q}]},
								"email": {"runs": [{"text": %q}]}
							}
						}
					}
				}
			}
		}]
	}`, name, email)
}

func TestImportBrowserCookiesStoresSourceProfile(t *testing.T) {
	sessionPath := filepath.Join(t.TempDir(), "session.enc")
	authStore := auth.NewStore(sessionPath, &testSecretBackend{})
	st := NewStore(nil, nil, nil, nil, domain.LibrarySnapshot{})
	st.SetPoster(func(fn func()) { fn() }, nil)
	st.SetAuthStore(authStore)

	profile := domain.BrowserProfile{
		ID:      `C:\Users\me\AppData\Roaming\Mozilla\Firefox\Profiles\default\cookies.sqlite`,
		Browser: "firefox",
		Profile: "default",
		Label:   "Firefox · default",
	}
	st.SetBrowserReaders(
		func(context.Context) []domain.BrowserProfile { return []domain.BrowserProfile{profile} },
		func(context.Context, string) (string, string, error) {
			return "SAPISID=test-sap; SID=test-sid", profile.Label, nil
		},
	)

	st.ImportBrowserCookies(profile)
	deadline := time.Now().Add(2 * time.Second)
	for !st.IsSignedInPeek() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !st.IsSignedInPeek() {
		t.Fatalf("expected signed-in state, err=%q", st.AuthErr.Peek())
	}

	saved, ok, err := authStore.Load()
	if err != nil || !ok {
		t.Fatalf("authStore.Load() ok=%v err=%v", ok, err)
	}
	if saved.SourceProfileID != profile.ID || saved.SourceBrowser != "firefox" || saved.Source != profile.Label {
		t.Fatalf("saved source = profileID:%q browser:%q label:%q", saved.SourceProfileID, saved.SourceBrowser, saved.Source)
	}
}

func TestRotateStoredCookieUpdatesPersistedSession(t *testing.T) {
	var rotateCalls atomic.Int32
	hc := &http.Client{Transport: stateRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "accounts.youtube.com" || r.URL.Path != "/RotateCookies" {
			t.Errorf("unexpected rotation URL %s", r.URL.String())
		}
		if r.Method != http.MethodPost {
			t.Errorf("rotation method = %s, want POST", r.Method)
		}
		if r.Header.Get("Origin") != auth.RotationOrigin || r.Header.Get("Referer") != auth.RotationOrigin {
			t.Errorf("rotation origin/referer = %q/%q", r.Header.Get("Origin"), r.Header.Get("Referer"))
		}
		rotateCalls.Add(1)
		headers := make(http.Header)
		headers.Add("Set-Cookie", "__Secure-1PSIDTS=new-1; Domain=.youtube.com; Path=/; Max-Age=600")
		headers.Add("Set-Cookie", "__Secure-3PSIDTS=new-3; Domain=.youtube.com; Path=/; Max-Age=600")
		return fakeJSONResponse(http.StatusOK, `)]}'[["identity.hfcr",600],["di",9]]`, headers), nil
	})}

	yt := ytmusic.NewClientWithHTTP(hc)
	defer yt.Close()
	sessionPath := filepath.Join(t.TempDir(), "session.enc")
	authStore := auth.NewStore(sessionPath, &testSecretBackend{})
	st := NewStore(yt, nil, nil, nil, domain.LibrarySnapshot{})
	st.SetPoster(func(fn func()) { fn() }, nil)
	st.SetAuthStore(authStore)
	fixedNow := time.Date(2026, 7, 27, 12, 0, 0, 0, time.UTC)
	st.cookieRotator = auth.NewCookieRotator(auth.CookieRotatorOptions{
		HTTPClient: hc,
		Now:        func() time.Time { return fixedNow },
	})

	old := auth.SessionData{
		CookieHeader:       "PREF=tz=UTC; SAPISID=sap-1; SID=sid-1; __Secure-1PSID=psid-1; __Secure-1PSIDTS=old-1; __Secure-3PSIDTS=old-3",
		DataSyncID:         "sync-1",
		DelegatedSessionID: "page-1",
		AuthUser:           "0",
		Source:             "Firefox · default",
		SourceProfileID:    "profile-1",
		SourceBrowser:      "firefox",
		Account:            domain.AccountInfo{Name: "Alex", Email: "alex@example.com", Source: "Firefox · default"},
	}
	if err := authStore.Save(old); err != nil {
		t.Fatalf("save initial session: %v", err)
	}

	result, err := st.rotateStoredCookie(context.Background(), st.authGen.Load(), false)
	if err != nil {
		t.Fatalf("rotateStoredCookie() error: %v", err)
	}
	if rotateCalls.Load() != 1 || len(result.Changed) != 2 {
		t.Fatalf("rotation calls=%d changed=%v", rotateCalls.Load(), result.Changed)
	}
	saved, ok, err := authStore.Load()
	if err != nil || !ok {
		t.Fatalf("authStore.Load() ok=%v err=%v", ok, err)
	}
	wantHeader := "PREF=tz=UTC; SAPISID=sap-1; SID=sid-1; __Secure-1PSID=psid-1; __Secure-1PSIDTS=new-1; __Secure-3PSIDTS=new-3"
	if saved.CookieHeader != wantHeader {
		t.Fatalf("saved cookie header = %q, want %q", saved.CookieHeader, wantHeader)
	}
	if saved.DataSyncID != old.DataSyncID || saved.DelegatedSessionID != old.DelegatedSessionID || saved.AuthUser != old.AuthUser {
		t.Fatalf("routing IDs changed: %+v", saved)
	}
	if saved.SourceProfileID != old.SourceProfileID || saved.SourceBrowser != old.SourceBrowser || saved.Source != old.Source {
		t.Fatalf("source metadata changed: %+v", saved)
	}
	if !yt.IsAuthenticated() {
		t.Fatal("expected live client session to be activated after rotation")
	}

	second, err := st.rotateStoredCookie(context.Background(), st.authGen.Load(), false)
	if err != nil {
		t.Fatalf("second rotateStoredCookie() error: %v", err)
	}
	if !second.Throttled || rotateCalls.Load() != 1 {
		t.Fatalf("second rotation = %+v calls=%d, want throttled", second, rotateCalls.Load())
	}
}

func TestVerifySessionWithRecoveryRotatesBeforeVerifying(t *testing.T) {
	var rotateCalls, menuCalls atomic.Int32
	hc := &http.Client{Transport: stateRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Host == "accounts.youtube.com":
			rotateCalls.Add(1)
			headers := make(http.Header)
			headers.Add("Set-Cookie", "__Secure-1PSIDTS=rotated-ts; Domain=.youtube.com; Path=/; Max-Age=600")
			return fakeJSONResponse(http.StatusOK, `)]}'[["identity.hfcr",600]]`, headers), nil
		case strings.Contains(r.URL.Path, "account/account_menu"):
			menuCalls.Add(1)
			if strings.Contains(r.Header.Get("Cookie"), "__Secure-1PSIDTS=rotated-ts") {
				return fakeJSONResponse(http.StatusOK, accountMenuJSON("Rotated Listener", "rotated@example.com"), nil), nil
			}
			return fakeJSONResponse(http.StatusUnauthorized, `{}`, nil), nil
		default:
			return fakeJSONResponse(http.StatusNotFound, `{}`, nil), nil
		}
	})}

	yt := ytmusic.NewClientWithHTTP(hc)
	defer yt.Close()
	sessionPath := filepath.Join(t.TempDir(), "session.enc")
	authStore := auth.NewStore(sessionPath, &testSecretBackend{})
	st := NewStore(yt, nil, nil, nil, domain.LibrarySnapshot{})
	st.SetPoster(func(fn func()) { fn() }, nil)
	st.SetAuthStore(authStore)
	st.cookieRotator = auth.NewCookieRotator(auth.CookieRotatorOptions{
		HTTPClient: hc,
		Now:        func() time.Time { return time.Date(2026, 7, 27, 12, 0, 0, 0, time.UTC) },
	})

	old := auth.SessionData{
		CookieHeader: "SAPISID=sap-1; SID=sid-1; __Secure-1PSID=psid-1; __Secure-1PSIDTS=stale-ts",
		Source:       "WebView",
		Account:      domain.AccountInfo{Name: "Old", Source: "WebView"},
	}
	if err := authStore.Save(old); err != nil {
		t.Fatalf("save initial session: %v", err)
	}
	if err := yt.SetAuthSession(old.CookieHeader, "", "", "0"); err != nil {
		t.Fatalf("SetAuthSession: %v", err)
	}

	final, info, err := st.verifySessionWithRecovery(context.Background(), st.authGen.Load(), true)
	if err != nil {
		t.Fatalf("verifySessionWithRecovery() error: %v", err)
	}
	if rotateCalls.Load() != 1 || menuCalls.Load() != 1 {
		t.Fatalf("rotateCalls=%d menuCalls=%d, want 1/1", rotateCalls.Load(), menuCalls.Load())
	}
	if info.Account.Name != "Rotated Listener" || !strings.Contains(final.CookieHeader, "__Secure-1PSIDTS=rotated-ts") {
		t.Fatalf("recovered final=%+v info=%+v", final, info)
	}
	saved, ok, err := authStore.Load()
	if err != nil || !ok {
		t.Fatalf("authStore.Load() ok=%v err=%v", ok, err)
	}
	if !strings.Contains(saved.CookieHeader, "__Secure-1PSIDTS=rotated-ts") {
		t.Fatalf("saved rotated cookie header = %q", saved.CookieHeader)
	}
}

func TestSaveVerifiedAccountOnlyReactivatesChangedSession(t *testing.T) {
	hc := &http.Client{Transport: stateRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("unexpected HTTP request to %s", r.URL)
		return nil, nil
	})}
	yt := ytmusic.NewClientWithHTTP(hc)
	defer yt.Close()
	authStore := auth.NewStore(filepath.Join(t.TempDir(), "session.enc"), &testSecretBackend{})
	st := NewStore(yt, nil, nil, nil, domain.LibrarySnapshot{})
	st.SetPoster(func(fn func()) { fn() }, nil)
	st.SetAuthStore(authStore)

	session := auth.SessionData{
		CookieHeader:       "SAPISID=sap-1; SID=sid-1; __Secure-3PSID=psid-1; __Secure-3PAPISID=papisid-1",
		DataSyncID:         "sync-1",
		DelegatedSessionID: "page-1",
		AuthUser:           "0",
		Source:             "Brave · Personal",
		Account:            domain.AccountInfo{Name: "Old", Source: "Brave · Personal"},
	}
	if err := authStore.Save(session); err != nil {
		t.Fatalf("authStore.Save() error: %v", err)
	}
	if err := yt.SetAuthSession(session.CookieHeader, session.DataSyncID, session.DelegatedSessionID, session.AuthUser); err != nil {
		t.Fatalf("SetAuthSession() error: %v", err)
	}
	initialGeneration := yt.SessionGeneration()

	refreshed := session
	refreshed.Account = domain.AccountInfo{Name: "New", Source: "Brave · Personal"}
	refreshed.Source = "Brave · Personal"
	if err := st.saveVerifiedAccount(authStore, refreshed); err != nil {
		t.Fatalf("saveVerifiedAccount() error: %v", err)
	}
	if got := yt.SessionGeneration(); got != initialGeneration {
		t.Fatalf("session generation changed from %d to %d for metadata-only update", initialGeneration, got)
	}
	saved, ok, err := authStore.Load()
	if err != nil || !ok {
		t.Fatalf("authStore.Load() ok=%v err=%v", ok, err)
	}
	if saved.Account.Name != "New" || saved.AuthUser != "0" || saved.DataSyncID != "sync-1" {
		t.Fatalf("saved session = %+v", saved)
	}

	refreshed.DataSyncID = "sync-2"
	if err := st.saveVerifiedAccount(authStore, refreshed); err != nil {
		t.Fatalf("saveVerifiedAccount(changed) error: %v", err)
	}
	if got := yt.SessionGeneration(); got <= initialGeneration {
		t.Fatalf("session generation = %d, want > %d after DataSyncID change", got, initialGeneration)
	}
}

func TestVerifySessionWithRecoveryReextractsBrowserCookies(t *testing.T) {
	const browserID = `C:\Users\me\AppData\Local\Google\Chrome\User Data\Default\Network\Cookies`
	freshHeader := "SAPISID=sap-fresh; SID=sid-fresh; __Secure-1PSID=psid-fresh; __Secure-1PSIDTS=fresh-ts"
	oldHeader := "SAPISID=sap-old; SID=sid-old; __Secure-1PSID=psid-old; __Secure-1PSIDTS=old-ts"

	var rotateCalls, menuCalls, freshMenuCalls, browserReads atomic.Int32
	hc := &http.Client{Transport: stateRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Host == "accounts.youtube.com":
			rotateCalls.Add(1)
			return fakeJSONResponse(http.StatusUnauthorized, `{}`, nil), nil
		case strings.Contains(r.URL.Path, "account/account_menu"):
			menuCalls.Add(1)
			cookie := r.Header.Get("Cookie")
			if strings.Contains(cookie, "SAPISID=sap-fresh") && strings.Contains(cookie, "SID=sid-fresh") {
				freshMenuCalls.Add(1)
				return fakeJSONResponse(http.StatusOK, accountMenuJSON("Fresh Listener", "fresh@example.com"), nil), nil
			}
			return fakeJSONResponse(http.StatusUnauthorized, `{}`, nil), nil
		default:
			return fakeJSONResponse(http.StatusNotFound, `{}`, nil), nil
		}
	})}

	yt := ytmusic.NewClientWithHTTP(hc)
	defer yt.Close()
	sessionPath := filepath.Join(t.TempDir(), "session.enc")
	authStore := auth.NewStore(sessionPath, &testSecretBackend{})
	st := NewStore(yt, nil, nil, nil, domain.LibrarySnapshot{})
	st.SetPoster(func(fn func()) { fn() }, nil)
	st.SetAuthStore(authStore)
	st.cookieRotator = auth.NewCookieRotator(auth.CookieRotatorOptions{
		HTTPClient: hc,
		Now:        func() time.Time { return time.Date(2026, 7, 27, 12, 0, 0, 0, time.UTC) },
	})
	st.SetBrowserReaders(nil, func(_ context.Context, profileID string) (string, string, error) {
		browserReads.Add(1)
		if profileID != browserID {
			return "", "", fmt.Errorf("unexpected profileID %q", profileID)
		}
		return freshHeader, "Google Chrome · Default", nil
	})

	old := auth.SessionData{
		CookieHeader:    oldHeader,
		DataSyncID:      "old-sync",
		Source:          "Google Chrome · Default",
		SourceProfileID: browserID,
		SourceBrowser:   "chrome",
		Account:         domain.AccountInfo{Name: "Old Listener", Email: "old@example.com", Source: "Google Chrome · Default"},
	}
	if err := authStore.Save(old); err != nil {
		t.Fatalf("save initial session: %v", err)
	}
	if err := yt.SetAuthSession(oldHeader, old.DataSyncID, "", "0"); err != nil {
		t.Fatalf("SetAuthSession: %v", err)
	}

	final, info, err := st.verifySessionWithRecovery(context.Background(), st.authGen.Load(), true)
	if err != nil {
		t.Fatalf("verifySessionWithRecovery() error: %v", err)
	}
	if browserReads.Load() != 1 || rotateCalls.Load() != 1 || freshMenuCalls.Load() == 0 {
		t.Fatalf("browserReads=%d rotateCalls=%d freshMenuCalls=%d", browserReads.Load(), rotateCalls.Load(), freshMenuCalls.Load())
	}
	if menuCalls.Load() < 2 {
		t.Fatalf("menuCalls=%d, want failed old check plus fresh checks", menuCalls.Load())
	}
	if final.CookieHeader != freshHeader || final.Source != "Google Chrome · Default" || final.SourceProfileID != browserID {
		t.Fatalf("final session = %+v", final)
	}
	if info.Account.Name != "Fresh Listener" || info.Account.Email != "fresh@example.com" {
		t.Fatalf("info = %+v", info)
	}

	saved, ok, err := authStore.Load()
	if err != nil || !ok {
		t.Fatalf("authStore.Load() ok=%v err=%v", ok, err)
	}
	if saved.CookieHeader != freshHeader || saved.Account.Name != "Fresh Listener" {
		t.Fatalf("saved session = %+v", saved)
	}
	if saved.SourceProfileID != browserID || saved.SourceBrowser != "chrome" {
		t.Fatalf("source profile metadata lost: %+v", saved)
	}
	if !yt.IsAuthenticated() {
		t.Fatal("expected live client session to be activated with fresh cookies")
	}
	live, err := yt.FetchAccountInfo(context.Background())
	if err != nil {
		t.Fatalf("live FetchAccountInfo after recovery: %v", err)
	}
	if live.Account.Name != "Fresh Listener" {
		t.Fatalf("live account = %+v, want Fresh Listener", live.Account)
	}
}
