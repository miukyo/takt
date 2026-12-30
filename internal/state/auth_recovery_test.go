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

	"github.com/egoist/mygo"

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

func TestVerifySessionWithRecoveryRefreshesViaShellScopeWithoutRotateCookies(t *testing.T) {
	var rotateCalls, scopeCalls, menuCalls atomic.Int32
	hc := &http.Client{Transport: stateRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Host == "accounts.youtube.com":
			rotateCalls.Add(1)
			return fakeJSONResponse(http.StatusUnauthorized, `{}`, nil), nil
		case r.Method == http.MethodGet && r.URL.Host == "music.youtube.com":
			scopeCalls.Add(1)
			headers := http.Header{"Content-Type": {"text/html"}}
			headers.Add("Set-Cookie", "__Secure-1PSIDTS=shell-ts; Domain=.youtube.com; Path=/; Max-Age=600")
			return fakeJSONResponse(http.StatusOK, `<script>ytcfg.set({"LOGGED_IN":true,"DATASYNC_ID":"acct||shell-sync","SESSION_INDEX":"1","INNERTUBE_CLIENT_VERSION":"1.20261203.00.00"});</script>`, headers), nil
		case strings.Contains(r.URL.Path, "account/account_menu"):
			menuCalls.Add(1)
			if strings.Contains(r.Header.Get("Cookie"), "__Secure-1PSIDTS=shell-ts") {
				return fakeJSONResponse(http.StatusOK, accountMenuJSON("Shell Listener", "shell@example.com"), nil), nil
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
	if rotateCalls.Load() != 0 {
		t.Fatalf("RotateCookies must never be called during session refresh, got %d calls", rotateCalls.Load())
	}
	if scopeCalls.Load() != 1 || menuCalls.Load() != 1 {
		t.Fatalf("scopeCalls=%d menuCalls=%d, want 1/1", scopeCalls.Load(), menuCalls.Load())
	}
	if info.Account.Name != "Shell Listener" || info.DataSyncID != "shell-sync" || !strings.Contains(final.CookieHeader, "__Secure-1PSIDTS=shell-ts") {
		t.Fatalf("recovered final=%+v info=%+v", final, info)
	}
	saved, ok, err := authStore.Load()
	if err != nil || !ok {
		t.Fatalf("authStore.Load() ok=%v err=%v", ok, err)
	}
	if !strings.Contains(saved.CookieHeader, "__Secure-1PSIDTS=shell-ts") || saved.DataSyncID != "shell-sync" {
		t.Fatalf("saved refreshed session = %+v", saved)
	}
}

func TestVerifySessionWithRecoveryUsesSilentWebViewFallback(t *testing.T) {
	freshCookie := "SAPISID=sap-wv; SID=sid-wv; __Secure-1PSIDTS=wv-ts"
	var wvCalls atomic.Int32
	hc := &http.Client{Transport: stateRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.Method == http.MethodGet && r.URL.Host == "music.youtube.com":
			return fakeJSONResponse(http.StatusOK, `<script>ytcfg.set({"LOGGED_IN":false});</script>`, http.Header{"Content-Type": {"text/html"}}), nil
		case strings.Contains(r.URL.Path, "account/account_menu"):
			if strings.Contains(r.Header.Get("Cookie"), "__Secure-1PSIDTS=wv-ts") {
				return fakeJSONResponse(http.StatusOK, accountMenuJSON("WebView Refreshed", "wv@example.com"), nil), nil
			}
			return fakeJSONResponse(http.StatusUnauthorized, `{}`, nil), nil
		default:
			return fakeJSONResponse(http.StatusNotFound, `{}`, nil), nil
		}
	})}

	yt := ytmusic.NewClientWithHTTP(hc)
	defer yt.Close()
	authStore := auth.NewStore(filepath.Join(t.TempDir(), "session.enc"), &testSecretBackend{})
	st := NewStore(yt, nil, nil, nil, domain.LibrarySnapshot{})
	st.SetPoster(func(fn func()) { fn() }, nil)
	st.SetAuthStore(authStore)
	st.SetWebViewRefreshFunc(func(context.Context, *mygo.Window) (auth.WebViewLoginResult, error) {
		wvCalls.Add(1)
		return auth.WebViewLoginResult{
			CookieHeader:       freshCookie,
			DataSyncID:         "acct||wv-sync",
			DelegatedSessionID: "wv-page",
			AuthUser:           "0",
			ClientVersion:      "1.20261204.00.00",
		}, nil
	})

	old := auth.SessionData{
		CookieHeader: "SAPISID=sap-old; SID=sid-old; __Secure-1PSIDTS=old-ts",
		Source:       "WebView",
		Account:      domain.AccountInfo{Name: "Old", Source: "WebView"},
	}
	if err := authStore.Save(old); err != nil {
		t.Fatalf("authStore.Save() error: %v", err)
	}
	if err := yt.SetAuthSession(old.CookieHeader, "", "", "0"); err != nil {
		t.Fatalf("SetAuthSession: %v", err)
	}

	final, info, err := st.verifySessionWithRecovery(context.Background(), st.authGen.Load(), false)
	if err != nil {
		t.Fatalf("verifySessionWithRecovery() error: %v", err)
	}
	if wvCalls.Load() != 1 {
		t.Fatalf("expected 1 silent WebView refresh call, got %d", wvCalls.Load())
	}
	if final.CookieHeader != freshCookie || final.DataSyncID != "wv-page" || info.Account.Name != "WebView Refreshed" {
		t.Fatalf("unexpected WebView recovery: final=%+v info=%+v", final, info)
	}
	saved, ok, err := authStore.Load()
	if err != nil || !ok || saved.CookieHeader != freshCookie || saved.DataSyncID != "wv-page" {
		t.Fatalf("saved session = %+v ok=%v err=%v", saved, ok, err)
	}
}

func TestApplyVerifiedAccountPreservesRoutingIDs(t *testing.T) {
	authStore := auth.NewStore(filepath.Join(t.TempDir(), "session.enc"), &testSecretBackend{})
	st := NewStore(nil, nil, nil, nil, domain.LibrarySnapshot{})
	st.SetPoster(func(fn func()) { fn() }, nil)
	st.SetAuthStore(authStore)

	initial := auth.SessionData{
		CookieHeader:       "SAPISID=sap-1; SID=sid-1",
		DataSyncID:         "keep-sync",
		DelegatedSessionID: "keep-page",
		AuthUser:           "1",
		Source:             "WebView",
		Account:            domain.AccountInfo{Name: "Old", Source: "WebView"},
	}
	if err := authStore.Save(initial); err != nil {
		t.Fatalf("authStore.Save() error: %v", err)
	}

	st.applyVerifiedAccount(initial, ytmusic.AuthSessionInfo{
		Account: domain.AccountInfo{Name: "New Name", Email: "new@example.com"},
	})
	saved, ok, err := authStore.Load()
	if err != nil || !ok {
		t.Fatalf("authStore.Load() ok=%v err=%v", ok, err)
	}
	if saved.DataSyncID != "keep-sync" || saved.DelegatedSessionID != "keep-page" || saved.AuthUser != "1" {
		t.Fatalf("applyVerifiedAccount wiped routing IDs: %+v", saved)
	}
	if saved.Account.Name != "New Name" {
		t.Fatalf("expected updated account name, got %+v", saved.Account)
	}
}

func TestPostQueuesUntilSetPoster(t *testing.T) {
	st := NewStore(nil, nil, nil, nil, domain.LibrarySnapshot{})
	var order []int
	st.Post(func() { order = append(order, 1) })
	st.Post(func() { order = append(order, 2) })
	if len(order) != 0 {
		t.Fatalf("callbacks ran before SetPoster: %v", order)
	}
	st.SetPoster(func(fn func()) { fn() }, nil)
	if len(order) != 2 || order[0] != 1 || order[1] != 2 {
		t.Fatalf("queued callbacks not flushed in order: %v", order)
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
		Source:             "WebView",
		Account:            domain.AccountInfo{Name: "Old", Source: "WebView"},
	}
	if err := authStore.Save(session); err != nil {
		t.Fatalf("authStore.Save() error: %v", err)
	}
	if err := yt.SetAuthSession(session.CookieHeader, session.DataSyncID, session.DelegatedSessionID, session.AuthUser); err != nil {
		t.Fatalf("SetAuthSession() error: %v", err)
	}
	initialGeneration := yt.SessionGeneration()

	refreshed := session
	refreshed.Account = domain.AccountInfo{Name: "New", Source: "WebView"}
	refreshed.Source = "WebView"
	if _, _, err := st.saveVerifiedAccount(authStore, refreshed); err != nil {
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
	if _, _, err := st.saveVerifiedAccount(authStore, refreshed); err != nil {
		t.Fatalf("saveVerifiedAccount(changed) error: %v", err)
	}
	if got := yt.SessionGeneration(); got <= initialGeneration {
		t.Fatalf("session generation = %d, want > %d after DataSyncID change", got, initialGeneration)
	}
}

func TestRestoreSavedSessionDoesNotWipeOnAuthError(t *testing.T) {
	var rotateCalls, menuCalls atomic.Int32
	hc := &http.Client{Transport: stateRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Host == "accounts.youtube.com":
			rotateCalls.Add(1)
			return fakeJSONResponse(http.StatusUnauthorized, `{}`, nil), nil
		case strings.Contains(r.URL.Path, "account/account_menu"):
			menuCalls.Add(1)
			return fakeJSONResponse(http.StatusUnauthorized, `{}`, nil), nil
		case r.URL.Host == "music.youtube.com" && (r.URL.Path == "/" || r.URL.Path == ""):
			return fakeJSONResponse(http.StatusOK, `<script>ytcfg.set({"LOGGED_IN":false});</script>`, http.Header{"Content-Type": {"text/html"}}), nil
		default:
			return fakeJSONResponse(http.StatusNotFound, `{}`, nil), nil
		}
	})}

	yt := ytmusic.NewClientWithHTTP(hc)
	defer yt.Close()
	sessionPath := filepath.Join(t.TempDir(), "session.enc")
	authStore := auth.NewStore(sessionPath, &testSecretBackend{})
	savedSession := auth.SessionData{
		CookieHeader: "SAPISID=sap-1; SID=sid-1; __Secure-1PSID=psid-1; __Secure-1PSIDTS=ts-1",
		Source:       "WebView",
		Account:      domain.AccountInfo{Name: "Listener", Email: "listener@example.com", Source: "WebView"},
	}
	if err := authStore.Save(savedSession); err != nil {
		t.Fatalf("authStore.Save() error: %v", err)
	}

	st := NewStore(yt, nil, nil, nil, domain.LibrarySnapshot{})
	st.SetPoster(func(fn func()) { fn() }, nil)
	st.SetAuthStore(authStore)

	st.RestoreSavedSession()

	deadline := time.Now().Add(2 * time.Second)
	for st.AuthErr.Peek() == "" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !st.IsSignedInPeek() {
		t.Fatal("RestoreSavedSession must not sign the user out on startup auth error")
	}
	if st.AuthErr.Peek() == "" {
		t.Fatal("expected non-destructive AuthErr notice after startup auth failure")
	}
	if _, ok, err := authStore.Load(); err != nil || !ok {
		t.Fatalf("expected saved session to remain intact on disk, ok=%v err=%v", ok, err)
	}
	if menuCalls.Load() == 0 {
		t.Fatal("expected AccountMenu verification to run")
	}
}

func TestMultiAccountSwitchRemoveAndRestore(t *testing.T) {
	hc := &http.Client{Transport: stateRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.Method == http.MethodGet && r.URL.Host == "music.youtube.com":
			return fakeJSONResponse(http.StatusOK, `<script>ytcfg.set({"LOGGED_IN":false});</script>`, http.Header{"Content-Type": {"text/html"}}), nil
		case strings.Contains(r.URL.Path, "account/account_menu"):
			ck := r.Header.Get("Cookie")
			if strings.Contains(ck, "sap-a") {
				return fakeJSONResponse(http.StatusOK, accountMenuJSON("Alice", "alice@example.com"), nil), nil
			}
			if strings.Contains(ck, "sap-b") {
				return fakeJSONResponse(http.StatusOK, accountMenuJSON("Bob", "bob@example.com"), nil), nil
			}
			return fakeJSONResponse(http.StatusUnauthorized, `{}`, nil), nil
		default:
			return fakeJSONResponse(http.StatusNotFound, `{}`, nil), nil
		}
	})}

	yt := ytmusic.NewClientWithHTTP(hc)
	defer yt.Close()
	secrets := &testSecretBackend{}
	sessionPath := filepath.Join(t.TempDir(), "session.enc")
	authStore := auth.NewStore(sessionPath, secrets)

	st := NewStore(yt, nil, nil, nil, domain.LibrarySnapshot{})
	st.SetPoster(func(fn func()) { fn() }, nil)
	st.SetAuthStore(authStore)

	// Sign in Account A.
	st.SetWebViewLoginFunc(func(_ *mygo.Window, _ func(string), onDone func(auth.WebViewLoginResult, error)) func() {
		go onDone(auth.WebViewLoginResult{CookieHeader: "SAPISID=sap-a; SID=sid-a", DataSyncID: "sync-a"}, nil)
		return func() {}
	})
	st.SignInWithWebView()
	deadline := time.Now().Add(2 * time.Second)
	for (st.Account.Peek() == nil || st.Account.Peek().Name != "Alice") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	idA := st.Account.Peek().ID
	if idA == "" || len(st.Accounts.Peek()) != 1 {
		t.Fatalf("after Alice login: active=%+v all=%+v", st.Account.Peek(), st.Accounts.Peek())
	}

	// Sign in Account B (Alice must remain in st.Accounts).
	st.SetWebViewLoginFunc(func(_ *mygo.Window, _ func(string), onDone func(auth.WebViewLoginResult, error)) func() {
		go onDone(auth.WebViewLoginResult{CookieHeader: "SAPISID=sap-b; SID=sid-b", DataSyncID: "sync-b"}, nil)
		return func() {}
	})
	st.SignInWithWebView()
	deadline = time.Now().Add(2 * time.Second)
	for (st.Account.Peek() == nil || st.Account.Peek().Name != "Bob") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	idB := st.Account.Peek().ID
	if idB == "" || idB == idA || len(st.Accounts.Peek()) != 2 {
		t.Fatalf("after Bob login: active=%+v all=%+v", st.Account.Peek(), st.Accounts.Peek())
	}

	// Switch back to Alice.
	st.SwitchAccount(idA)
	if got := st.Account.Peek(); got == nil || got.ID != idA || got.Name != "Alice" {
		t.Fatalf("after SwitchAccount(Alice): active=%+v", got)
	}

	// Restore into a fresh Store; both accounts persist and Alice stays active.
	st.CancelPendingAuth()
	restoredYT := ytmusic.NewClientWithHTTP(hc)
	defer restoredYT.Close()
	restored := NewStore(restoredYT, nil, nil, nil, domain.LibrarySnapshot{})
	restored.SetPoster(func(fn func()) { fn() }, nil)
	restored.SetAuthStore(auth.NewStore(sessionPath, secrets))
	restored.RestoreSavedSession()
	if got := restored.Account.Peek(); got == nil || got.ID != idA {
		t.Fatalf("restored active account = %+v, want Alice (%s)", got, idA)
	}
	if len(restored.Accounts.Peek()) != 2 {
		t.Fatalf("restored accounts = %+v, want 2", restored.Accounts.Peek())
	}

	// Hidden WebView refresh returning Bob while Alice is active must NOT overwrite Alice.
	restored.CancelPendingAuth()
	restored.authVerifyMu.Lock()
	var mismatchTried atomic.Bool
	restored.SetWebViewRefreshFunc(func(context.Context, *mygo.Window) (auth.WebViewLoginResult, error) {
		mismatchTried.Store(true)
		return auth.WebViewLoginResult{CookieHeader: "SAPISID=sap-b; SID=sid-b", DataSyncID: "sync-b"}, nil
	})
	if err := restoredYT.SetAuthSession("SAPISID=expired; SID=expired", "sync-a", "", "0"); err != nil {
		restored.authVerifyMu.Unlock()
		t.Fatalf("SetAuthSession(expired): %v", err)
	}
	_, _, verifyErr := restored.verifySessionWithRecovery(context.Background(), restored.authGen.Load(), false)
	restored.authVerifyMu.Unlock()
	if verifyErr == nil || !mismatchTried.Load() {
		t.Fatalf("expected cross-account hidden WebView refresh rejected, tried=%v err=%v", mismatchTried.Load(), verifyErr)
	}
	vault, ok, err := authStore.LoadVault()
	if err != nil || !ok || len(vault.Accounts) != 2 || vault.ActiveID != idA {
		t.Fatalf("vault altered after rejected cross-account refresh: ok=%v err=%v vault=%+v", ok, err, vault)
	}

	// Removing active Alice auto-switches to Bob.
	restored.RemoveAccount(idA)
	if got := restored.Account.Peek(); got == nil || got.ID != idB || got.Name != "Bob" {
		t.Fatalf("after RemoveAccount(Alice): active=%+v, want Bob", got)
	}
	if len(restored.Accounts.Peek()) != 1 {
		t.Fatalf("expected 1 remaining account, got %+v", restored.Accounts.Peek())
	}

	// Removing final account Bob signs out completely.
	restored.RemoveAccount(idB)
	if restored.IsSignedInPeek() || len(restored.Accounts.Peek()) != 0 {
		t.Fatalf("expected signed out after removing last account: acct=%+v all=%+v", restored.Account.Peek(), restored.Accounts.Peek())
	}
}

func TestAutoRefreshIntervalKeepsSessionFreshWithoutRotateCookies(t *testing.T) {
	var rotateCalls, scopeCalls atomic.Int32
	hc := &http.Client{Transport: stateRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Host == "accounts.youtube.com":
			rotateCalls.Add(1)
			return fakeJSONResponse(http.StatusUnauthorized, `{}`, nil), nil
		case r.Method == http.MethodGet && r.URL.Host == "music.youtube.com":
			n := scopeCalls.Add(1)
			headers := http.Header{"Content-Type": {"text/html"}}
			headers.Add("Set-Cookie", fmt.Sprintf("__Secure-1PSIDTS=auto-ts-%d; Domain=.youtube.com; Path=/; Max-Age=600", n))
			return fakeJSONResponse(http.StatusOK, `<script>ytcfg.set({"LOGGED_IN":true,"DATASYNC_ID":"acct||auto-sync","SESSION_INDEX":"0","INNERTUBE_CLIENT_VERSION":"1.20261230.00.00"});</script>`, headers), nil
		case strings.Contains(r.URL.Path, "account/account_menu"):
			return fakeJSONResponse(http.StatusOK, accountMenuJSON("Auto Listener", "auto@example.com"), nil), nil
		default:
			return fakeJSONResponse(http.StatusNotFound, `{}`, nil), nil
		}
	})}

	yt := ytmusic.NewClientWithHTTP(hc)
	defer yt.Close()
	authStore := auth.NewStore(filepath.Join(t.TempDir(), "session.enc"), &testSecretBackend{})
	st := NewStore(yt, nil, nil, nil, domain.LibrarySnapshot{})
	st.SetPoster(func(fn func()) { fn() }, nil)
	st.SetAuthStore(authStore)
	st.SetAuthRefreshIntervals(40*time.Millisecond, 0)

	initial := auth.SessionData{
		CookieHeader: "SAPISID=sap-1; SID=sid-1; __Secure-1PSID=psid-1; __Secure-1PSIDTS=old-ts",
		Source:       "WebView",
		Account:      domain.AccountInfo{Name: "Auto Listener", Email: "auto@example.com", Source: "WebView"},
		SavedAt:      time.Now().Unix(),
	}
	if err := authStore.Save(initial); err != nil {
		t.Fatalf("authStore.Save() error: %v", err)
	}
	if err := yt.SetAuthSession(initial.CookieHeader, "", "", "0"); err != nil {
		t.Fatalf("SetAuthSession() error: %v", err)
	}
	st.Account.Set(&initial.Account)

	st.StartAuthAutoRefresh()
	deadline := time.Now().Add(2 * time.Second)
	for scopeCalls.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	st.StopAuthAutoRefresh()

	if scopeCalls.Load() < 2 {
		t.Fatalf("expected >=2 periodic scope refreshes, got %d", scopeCalls.Load())
	}
	if rotateCalls.Load() != 0 {
		t.Fatalf("RotateCookies must never be called, got %d", rotateCalls.Load())
	}
	saved, ok, err := authStore.Load()
	if err != nil || !ok || !strings.Contains(saved.CookieHeader, "__Secure-1PSIDTS=auto-ts-") {
		t.Fatalf("expected persisted rotated cookie, ok=%v err=%v saved=%+v", ok, err, saved)
	}

	// Verify loop stops cleanly after StopAuthAutoRefresh().
	time.Sleep(30 * time.Millisecond) // allow any in-flight tick to finish
	stoppedCount := scopeCalls.Load()
	time.Sleep(120 * time.Millisecond)
	if got := scopeCalls.Load(); got != stoppedCount {
		t.Fatalf("auto-refresh continued after StopAuthAutoRefresh: before=%d after=%d", stoppedCount, got)
	}
}

func TestAutoRefreshProactiveWebViewKeepAliveAndFallback(t *testing.T) {
	var wvCalls, scopeCalls atomic.Int32
	var wvSignedOut atomic.Bool
	hc := &http.Client{Transport: stateRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.Method == http.MethodGet && r.URL.Host == "music.youtube.com":
			scopeCalls.Add(1)
			headers := http.Header{"Content-Type": {"text/html"}}
			headers.Add("Set-Cookie", "__Secure-1PSIDTS=http-ts; Domain=.youtube.com; Path=/; Max-Age=600")
			return fakeJSONResponse(http.StatusOK, `<script>ytcfg.set({"LOGGED_IN":true,"DATASYNC_ID":"acct||sync-1","SESSION_INDEX":"0"});</script>`, headers), nil
		case strings.Contains(r.URL.Path, "account/account_menu"):
			return fakeJSONResponse(http.StatusOK, accountMenuJSON("Listener", "listener@example.com"), nil), nil
		default:
			return fakeJSONResponse(http.StatusNotFound, `{}`, nil), nil
		}
	})}

	yt := ytmusic.NewClientWithHTTP(hc)
	defer yt.Close()
	authStore := auth.NewStore(filepath.Join(t.TempDir(), "session.enc"), &testSecretBackend{})
	st := NewStore(yt, nil, nil, nil, domain.LibrarySnapshot{})
	st.SetPoster(func(fn func()) { fn() }, nil)
	st.SetAuthStore(authStore)
	st.SetAuthRefreshIntervals(25*time.Millisecond, 120*time.Millisecond)
	st.SetWebViewRefreshFunc(func(context.Context, *mygo.Window) (auth.WebViewLoginResult, error) {
		n := wvCalls.Add(1)
		if wvSignedOut.Load() {
			return auth.WebViewLoginResult{}, auth.ErrWebViewSignedOut
		}
		return auth.WebViewLoginResult{
			CookieHeader: fmt.Sprintf("SAPISID=sap-1; SID=sid-1; __Secure-1PSIDTS=wv-ts-%d", n),
			DataSyncID:   "sync-1",
			AuthUser:     "0",
		}, nil
	})

	old := auth.SessionData{
		CookieHeader: "SAPISID=sap-1; SID=sid-1; __Secure-1PSIDTS=initial-ts",
		DataSyncID:   "sync-1",
		Source:       "WebView",
		Account:      domain.AccountInfo{Name: "Listener", Email: "listener@example.com", Source: "WebView"},
		SavedAt:      time.Now().Add(-5 * time.Hour).Unix(),
	}
	if err := authStore.Save(old); err != nil {
		t.Fatalf("authStore.Save() error: %v", err)
	}
	if err := yt.SetAuthSession(old.CookieHeader, "sync-1", "", "0"); err != nil {
		t.Fatalf("SetAuthSession() error: %v", err)
	}
	st.Account.Set(&old.Account)
	st.AuthErr.Set("previous transient error")

	// First stale refresh runs proactive WebView and clears AuthErr.
	st.RefreshAuthSessionIfStale()
	deadline := time.Now().Add(2 * time.Second)
	for wvCalls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	deadline = time.Now().Add(2 * time.Second)
	for st.AuthErr.Peek() != "" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if wvCalls.Load() != 1 || st.AuthErr.Peek() != "" {
		t.Fatalf("expected 1 proactive WebView refresh clearing AuthErr, wv=%d err=%q", wvCalls.Load(), st.AuthErr.Peek())
	}
	saved, ok, err := authStore.Load()
	if err != nil || !ok || !strings.Contains(saved.CookieHeader, "__Secure-1PSIDTS=wv-ts-1") {
		t.Fatalf("expected WebView cookie saved, ok=%v err=%v saved=%+v", ok, err, saved)
	}

	// Next tick after scopeInterval (but before webViewInterval) uses HTTP scope only.
	time.Sleep(40 * time.Millisecond)
	st.RefreshAuthSessionIfStale()
	deadline = time.Now().Add(2 * time.Second)
	for scopeCalls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if wvCalls.Load() != 1 || scopeCalls.Load() < 1 {
		t.Fatalf("expected HTTP scope refresh without proactive WebView, wv=%d scope=%d", wvCalls.Load(), scopeCalls.Load())
	}

	// ErrWebViewSignedOut backs off proactive WebView and falls back to HTTP scope without signing out.
	wvSignedOut.Store(true)
	st.authVerifyTimestampsMu.Lock()
	st.lastVerifiedAt = time.Now().Add(-time.Hour)
	st.lastWebViewRefreshAt = time.Now().Add(-time.Hour)
	st.authVerifyTimestampsMu.Unlock()
	prevScope := scopeCalls.Load()
	st.RefreshAuthSessionIfStale()
	deadline = time.Now().Add(2 * time.Second)
	for (wvCalls.Load() < 2 || scopeCalls.Load() <= prevScope) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !st.IsSignedInPeek() || wvCalls.Load() != 2 || scopeCalls.Load() <= prevScope {
		t.Fatalf("expected fallback to HTTP scope keeping session signed in, signedIn=%v wv=%d scope=%d", st.IsSignedInPeek(), wvCalls.Load(), scopeCalls.Load())
	}
	st.authVerifyTimestampsMu.Lock()
	backedOff := !st.lastWebViewSignedOutAt.IsZero()
	st.authVerifyTimestampsMu.Unlock()
	if !backedOff {
		t.Fatal("expected lastWebViewSignedOutAt backoff recorded after ErrWebViewSignedOut")
	}

	// Backoff skips proactive WebView on subsequent stale refresh.
	st.authVerifyTimestampsMu.Lock()
	st.lastVerifiedAt = time.Now().Add(-time.Hour)
	st.lastWebViewRefreshAt = time.Now().Add(-time.Hour)
	st.authVerifyTimestampsMu.Unlock()
	prevScope = scopeCalls.Load()
	st.RefreshAuthSessionIfStale()
	deadline = time.Now().Add(2 * time.Second)
	for scopeCalls.Load() <= prevScope && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if wvCalls.Load() != 2 {
		t.Fatalf("expected proactive WebView skipped during signed-out backoff, got wv=%d", wvCalls.Load())
	}
}

func TestAutoRefreshSkipsWhenSignedOutOrAuthBusyAndProtectsMultiAccount(t *testing.T) {
	var scopeCalls, wvCalls atomic.Int32
	hc := &http.Client{Transport: stateRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.Method == http.MethodGet && r.URL.Host == "music.youtube.com":
			scopeCalls.Add(1)
			return fakeJSONResponse(http.StatusOK, `<script>ytcfg.set({"LOGGED_IN":true,"DATASYNC_ID":"acct||sync-a","SESSION_INDEX":"0"});</script>`, http.Header{"Content-Type": {"text/html"}}), nil
		case strings.Contains(r.URL.Path, "account/account_menu"):
			ck := r.Header.Get("Cookie")
			if strings.Contains(ck, "sap-b") {
				return fakeJSONResponse(http.StatusOK, accountMenuJSON("Bob", "bob@example.com"), nil), nil
			}
			return fakeJSONResponse(http.StatusOK, accountMenuJSON("Alice", "alice@example.com"), nil), nil
		default:
			return fakeJSONResponse(http.StatusNotFound, `{}`, nil), nil
		}
	})}

	yt := ytmusic.NewClientWithHTTP(hc)
	defer yt.Close()
	authStore := auth.NewStore(filepath.Join(t.TempDir(), "session.enc"), &testSecretBackend{})
	st := NewStore(yt, nil, nil, nil, domain.LibrarySnapshot{})
	st.SetPoster(func(fn func()) { fn() }, nil)
	st.SetAuthStore(authStore)
	st.SetAuthRefreshIntervals(30*time.Millisecond, 30*time.Millisecond)
	st.SetWebViewRefreshFunc(func(context.Context, *mygo.Window) (auth.WebViewLoginResult, error) {
		wvCalls.Add(1)
		return auth.WebViewLoginResult{CookieHeader: "SAPISID=sap-b; SID=sid-b", DataSyncID: "sync-b"}, nil
	})

	// Signed out: no-op.
	st.RefreshAuthSessionIfStale()
	time.Sleep(40 * time.Millisecond)
	if scopeCalls.Load() != 0 || wvCalls.Load() != 0 {
		t.Fatalf("expected no refresh while signed out, scope=%d wv=%d", scopeCalls.Load(), wvCalls.Load())
	}

	// Save two accounts with Alice active.
	_, alice, err := authStore.Upsert(auth.SessionData{
		CookieHeader: "SAPISID=sap-a; SID=sid-a",
		DataSyncID:   "sync-a",
		Source:       "WebView",
		Account:      domain.AccountInfo{Name: "Alice", Email: "alice@example.com", Source: "WebView"},
	}, "", true)
	if err != nil {
		t.Fatalf("upsert Alice: %v", err)
	}
	if _, _, err := authStore.Upsert(auth.SessionData{
		CookieHeader: "SAPISID=sap-b; SID=sid-b",
		DataSyncID:   "sync-b",
		Source:       "WebView",
		Account:      domain.AccountInfo{Name: "Bob", Email: "bob@example.com", Source: "WebView"},
	}, "", false); err != nil {
		t.Fatalf("upsert Bob: %v", err)
	}
	if err := yt.SetAuthSession(alice.CookieHeader, "sync-a", "", "0"); err != nil {
		t.Fatalf("SetAuthSession: %v", err)
	}
	st.Account.Set(&alice.Account)

	// AuthBusy / AuthDialog: no-op.
	st.AuthBusy.Set(true)
	st.RefreshAuthSessionIfStale()
	time.Sleep(40 * time.Millisecond)
	if scopeCalls.Load() != 0 || wvCalls.Load() != 0 {
		t.Fatalf("expected no refresh while AuthBusy, scope=%d wv=%d", scopeCalls.Load(), wvCalls.Load())
	}
	st.AuthBusy.Set(false)
	st.AuthDialog.Set(true)
	st.RefreshAuthSessionIfStale()
	time.Sleep(40 * time.Millisecond)
	if scopeCalls.Load() != 0 || wvCalls.Load() != 0 {
		t.Fatalf("expected no refresh while AuthDialog open, scope=%d wv=%d", scopeCalls.Load(), wvCalls.Load())
	}
	st.AuthDialog.Set(false)

	// Recent verification skips refresh.
	st.authVerifyTimestampsMu.Lock()
	st.lastVerifiedAt = time.Now()
	st.authVerifyTimestampsMu.Unlock()
	st.RefreshAuthSessionIfStale()
	time.Sleep(40 * time.Millisecond)
	if scopeCalls.Load() != 0 || wvCalls.Load() != 0 {
		t.Fatalf("expected fresh session skipped, scope=%d wv=%d", scopeCalls.Load(), wvCalls.Load())
	}

	// Stale session triggers proactive WebView (mismatch rejected) and falls back to HTTP scope without overwriting Alice.
	st.authVerifyTimestampsMu.Lock()
	st.lastVerifiedAt = time.Now().Add(-time.Hour)
	st.lastWebViewRefreshAt = time.Now().Add(-time.Hour)
	st.authVerifyTimestampsMu.Unlock()
	st.RefreshAuthSessionIfStale()
	deadline := time.Now().Add(2 * time.Second)
	for (wvCalls.Load() == 0 || scopeCalls.Load() == 0) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if wvCalls.Load() != 1 || scopeCalls.Load() < 1 {
		t.Fatalf("expected mismatch WebView + HTTP scope fallback, wv=%d scope=%d", wvCalls.Load(), scopeCalls.Load())
	}
	vault, ok, err := authStore.LoadVault()
	if err != nil || !ok || len(vault.Accounts) != 2 || vault.ActiveID != alice.ID {
		t.Fatalf("vault corrupted after mismatched proactive WebView: ok=%v err=%v vault=%+v", ok, err, vault)
	}
	if active, _ := vault.Active(); active.Account.Name != "Alice" || !strings.Contains(active.CookieHeader, "sap-a") {
		t.Fatalf("Alice overwritten by Bob: active=%+v", active)
	}
}

func TestRefreshAuthSessionIfStaleAndClearAuthDoNotBlockOnUIThread(t *testing.T) {
	hc := &http.Client{Transport: stateRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		return fakeJSONResponse(http.StatusNotFound, `{}`, nil), nil
	})}
	yt := ytmusic.NewClientWithHTTP(hc)
	defer yt.Close()

	st := NewStore(yt, nil, nil, nil, domain.LibrarySnapshot{})
	st.SetPoster(func(fn func()) { fn() }, nil)
	st.SetAuthRefreshIntervals(30*time.Millisecond, 30*time.Millisecond)
	st.Account.Set(&domain.AccountInfo{ID: "a1", Name: "Alice", Source: "WebView"})

	// Simulate a long-running background verification/WebView call holding authVerifyMu.
	st.authVerifyMu.Lock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		st.RefreshAuthSessionIfStale()
		st.clearAuthState(nil)
	}()

	select {
	case <-done:
	case <-time.After(100 * time.Millisecond):
		st.authVerifyMu.Unlock()
		t.Fatal("RefreshAuthSessionIfStale or clearAuthState blocked on authVerifyMu")
	}
	st.authVerifyMu.Unlock()
	if st.IsSignedInPeek() {
		t.Fatal("expected signed out after clearAuthState")
	}
}
