package ytmusic

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/miukyo/innertubex"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestClientSetAndClearAuthSession(t *testing.T) {
	c := newClientWithHTTP(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return nil, errors.New("unexpected network call")
	})})
	defer c.Close()

	if c.IsAuthenticated() {
		t.Fatal("expected new client to be signed out")
	}
	if err := c.SetAuthSession("SID=only-sid", "", "", "0"); !errors.Is(err, ErrMissingAuthCookies) {
		t.Fatalf("SetAuthSession without SAPISID = %v, want ErrMissingAuthCookies", err)
	}
	if err := c.SetAuthSession("SAPISID=abc123; SID=xyz789", "sync-1", "page-1", "0"); err != nil {
		t.Fatalf("SetAuthSession valid error: %v", err)
	}
	if !c.IsAuthenticated() {
		t.Fatal("expected client to be authenticated after SetAuthSession")
	}
	c.ClearAuthSession()
	if c.IsAuthenticated() {
		t.Fatal("expected client to be signed out after ClearAuthSession")
	}
}

func TestVerifyCookieSessionAndAccountMenu(t *testing.T) {
	var seenAuth, seenCookie string
	signedIn := true

	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		seenAuth = r.Header.Get("Authorization")
		seenCookie = r.Header.Get("Cookie")
		switch {
		case strings.Contains(r.URL.Path, "account/account_menu"):
			if !signedIn {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"actions":[]}`)),
				}, nil
			}
			body := `{
				"actions": [{
					"openPopupAction": {
						"popup": {
							"multiPageMenuRenderer": {
								"header": {
									"activeAccountHeaderRenderer": {
										"accountName": {"runs": [{"text": "Alex Rivera"}]},
										"email": {"runs": [{"text": "alex@example.com"}]},
										"channelHandle": {"runs": [{"text": "@alexr"}]},
										"accountPhoto": {"thumbnails": [{"url": "https://lh3.googleusercontent.com/pic=s88"}]}
									}
								}
							}
						}
					}
				}]
			}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		case strings.Contains(r.URL.Path, "account/accounts_list"):
			body := `{
				"actions": [{
					"getMultiPageMenuAction": {
						"menu": {
							"multiPageMenuRenderer": {
								"sections": [{
									"accountSectionListRenderer": {
										"contents": [{
											"accountItemSectionRenderer": {
												"contents": [{
													"accountItem": {
														"accountName": {"runs": [{"text": "Alex Rivera"}]},
														"isSelected": true,
														"serviceEndpoint": {
															"selectActiveIdentityEndpoint": {
																"supportedTokens": [
																	{"pageIdToken": {"pageId": "111222333"}},
																	{"datasyncIdToken": {"datasyncIdToken": "sync999||extra"}}
																]
															}
														}
													}
												}]
											}
										}]
									}
								}]
							}
						}
					}
				}]
			}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		default:
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Body:       io.NopCloser(strings.NewReader(`{}`)),
			}, nil
		}
	})}

	c := newClientWithHTTP(hc)
	defer c.Close()

	info, err := c.VerifyCookieSession(context.Background(), "SAPISID=sap123; SID=sid456")
	if err != nil {
		t.Fatalf("VerifyCookieSession error: %v", err)
	}
	if !strings.HasPrefix(seenAuth, "SAPISIDHASH ") {
		t.Fatalf("expected Authorization SAPISIDHASH header, got %q", seenAuth)
	}
	if !strings.Contains(seenCookie, "SAPISID=sap123") || !strings.Contains(seenCookie, "SID=sid456") {
		t.Fatalf("expected Cookie header to include auth cookies, got %q", seenCookie)
	}
	if info.Account.Name != "Alex Rivera" || info.Account.Email != "alex@example.com" || info.Account.ChannelHandle != "@alexr" {
		t.Fatalf("unexpected account info: %+v", info.Account)
	}
	if info.DelegatedSessionID != "111222333" || info.DataSyncID != "extra" {
		t.Fatalf("unexpected routing IDs: page=%q sync=%q", info.DelegatedSessionID, info.DataSyncID)
	}
	if c.IsAuthenticated() {
		t.Fatal("VerifyCookieSession must not mutate live client session")
	}

	signedIn = false
	if _, err := c.VerifyCookieSession(context.Background(), "SAPISID=sap123; SID=sid456"); !errors.Is(err, ErrNotAuthenticated) {
		t.Fatalf("signed-out VerifyCookieSession = %v, want ErrNotAuthenticated", err)
	}
}

func TestFetchAccountInfoRecoversViaShellScope(t *testing.T) {
	var menuCalls, scopeCalls atomic.Int32
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.Method == http.MethodGet && r.URL.Host == "music.youtube.com" && (r.URL.Path == "/" || r.URL.Path == ""):
			scopeCalls.Add(1)
			html := `<script>ytcfg.set({"LOGGED_IN":true,"DATASYNC_ID":"sync-shell||extra","DELEGATED_SESSION_ID":"page-shell","SESSION_INDEX":"1","VISITOR_DATA":"vd-shell"});</script>`
			hdr := http.Header{"Content-Type": {"text/html"}}
			hdr.Add("Set-Cookie", "__Secure-1PSIDTS=shell-ts; Domain=.youtube.com; Path=/; Max-Age=600")
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     hdr,
				Body:       io.NopCloser(strings.NewReader(html)),
			}, nil
		case strings.Contains(r.URL.Path, "account/account_menu"):
			call := menuCalls.Add(1)
			if call == 1 {
				return &http.Response{
					StatusCode: http.StatusUnauthorized,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{}`)),
				}, nil
			}
			if got := r.Header.Get("X-Goog-PageId"); got != "page-shell" {
				t.Errorf("retry X-Goog-PageId = %q, want page-shell", got)
			}
			if got := r.Header.Get("X-Goog-AuthUser"); got != "1" {
				t.Errorf("retry X-Goog-AuthUser = %q, want 1", got)
			}
			if !strings.Contains(r.Header.Get("Cookie"), "__Secure-1PSIDTS=shell-ts") {
				t.Errorf("retry Cookie missing refreshed 1PSIDTS: %q", r.Header.Get("Cookie"))
			}
			body := `{"actions":[{"openPopupAction":{"popup":{"multiPageMenuRenderer":{"header":{"activeAccountHeaderRenderer":{"accountName":{"runs":[{"text":"Shell Recovered"}]},"email":{"runs":[{"text":"shell@example.com"}]}}}}}}}]}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		default:
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Body:       io.NopCloser(strings.NewReader(`{}`)),
			}, nil
		}
	})}

	c := newClientWithHTTP(hc)
	defer c.Close()
	if err := c.SetAuthSession("SAPISID=sap1; SID=sid1", "stale-sync", "stale-page", "0"); err != nil {
		t.Fatal(err)
	}
	info, err := c.FetchAccountInfo(context.Background())
	if err != nil {
		t.Fatalf("FetchAccountInfo() error: %v", err)
	}
	if scopeCalls.Load() != 1 || menuCalls.Load() != 2 {
		t.Fatalf("scopeCalls=%d menuCalls=%d, want 1/2", scopeCalls.Load(), menuCalls.Load())
	}
	if info.Account.Name != "Shell Recovered" || info.DataSyncID != "page-shell" || info.DelegatedSessionID != "page-shell" || info.AuthUser != "1" {
		t.Fatalf("unexpected recovered info: %+v", info)
	}
	if !strings.Contains(info.CookieHeader, "__Secure-1PSIDTS=shell-ts") {
		t.Fatalf("expected refreshed cookie header, got %q", info.CookieHeader)
	}
}

func TestHomeRetriesOnSessionChanged(t *testing.T) {
	var hits atomic.Int32
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Path, "youtubei/v1/browse") {
			n := hits.Add(1)
			if n == 1 {
				return nil, innertubex.ErrSessionChanged
			}
			body := `{"contents":{"singleColumnBrowseResultsRenderer":{"tabs":[{"tabRenderer":{"selected":true,"content":{"sectionListRenderer":{"contents":[]}}}}]}}}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		}
		return &http.Response{
			StatusCode: http.StatusNotFound,
			Body:       io.NopCloser(strings.NewReader(`{}`)),
		}, nil
	})}

	c := newClientWithHTTP(hc)
	defer c.Close()
	c.it.SetVisitorData("vd-1")

	if _, _, err := c.Home(context.Background(), ""); err != nil {
		t.Fatalf("Home() failed after ErrSessionChanged retry: %v", err)
	}
	if hits.Load() < 2 {
		t.Fatalf("expected retry on ErrSessionChanged, got %d browse calls", hits.Load())
	}
}

func TestFetchSessionScopeSAPISIDHashChromeUAAndAccountsRedirect(t *testing.T) {
	var sawAuth, sawUA, leakedToAccounts atomic.Bool
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Host == "music.youtube.com" && (r.URL.Path == "/" || r.URL.Path == ""):
			if strings.HasPrefix(r.Header.Get("Authorization"), "SAPISIDHASH ") {
				sawAuth.Store(true)
			}
			if strings.Contains(r.Header.Get("User-Agent"), "Chrome/141.0.0.0") {
				sawUA.Store(true)
			}
			html := `<script>ytcfg.set({"LOGGED_IN":true,"DATASYNC_ID":"acct||delegated-id","SESSION_INDEX":2,"VISITOR_DATA":"vd-live","INNERTUBE_CLIENT_VERSION":"1.20261201.02.00"});</script>`
			hdr := http.Header{"Content-Type": {"text/html"}}
			hdr.Add("Set-Cookie", "__Secure-1PSIDTS=new-ts; Domain=.youtube.com; Path=/; Max-Age=600")
			return &http.Response{StatusCode: http.StatusOK, Header: hdr, Body: io.NopCloser(strings.NewReader(html))}, nil
		case r.URL.Host == "www.youtube.com":
			return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {"https://accounts.google.com/ServiceLogin"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
		case r.URL.Host == "accounts.google.com":
			if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
				leakedToAccounts.Store(true)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("login"))}, nil
		default:
			return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
	})}

	c := newClientWithHTTP(hc)
	defer c.Close()
	c.setAutoScope(true)
	if err := c.SetAuthSession("SAPISID=sap1; SID=sid1; LSID=should-strip", "", "", "0"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(c.it.Cookie(), "LSID") {
		t.Fatalf("expected LSID stripped in SetAuthSession, got %q", c.it.Cookie())
	}
	if !c.EnsureSessionScope(context.Background()) {
		t.Fatal("expected EnsureSessionScope to succeed")
	}
	if !sawAuth.Load() || !sawUA.Load() {
		t.Fatalf("expected SAPISIDHASH and Chrome UA on shell fetch (auth=%v ua=%v)", sawAuth.Load(), sawUA.Load())
	}
	snap := c.it.SessionSnapshot()
	if snap.DataSyncID != "delegated-id" || snap.AuthUser != "2" || snap.VisitorData != "vd-live" {
		t.Fatalf("unexpected scope snapshot: sync=%q authUser=%q vd=%q", snap.DataSyncID, snap.AuthUser, snap.VisitorData)
	}
	if got := c.it.WebRemixClientVersion(); got != "1.20261201.02.00" {
		t.Fatalf("WebRemixClientVersion = %q, want 1.20261201.02.00", got)
	}
	// Second call for the same cookie should be a no-op (cached).
	if !c.EnsureSessionScope(context.Background()) {
		t.Fatal("expected cached EnsureSessionScope to report synced")
	}

	// Redirect to accounts.google.com must return LoggedIn:false without leaking credentials.
	redirHC := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "music.youtube.com" {
			return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {"https://accounts.google.com/ServiceLogin"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			leakedToAccounts.Store(true)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("login"))}, nil
	})}
	scope, err := fetchSessionScope(context.Background(), redirHC, snap)
	if err != nil {
		t.Fatalf("accounts redirect returned err=%v, want LoggedIn=false", err)
	}
	if !scope.LoggedInKnown || scope.LoggedIn {
		t.Fatalf("expected LoggedInKnown=true LoggedIn=false, got %+v", scope)
	}
	if leakedToAccounts.Load() {
		t.Fatal("Cookie/Authorization leaked to accounts.google.com")
	}
}

func TestFetchAccountInfoPreservesRoutingIDsAndParsesSimpleText(t *testing.T) {
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case strings.Contains(r.URL.Path, "account/account_menu"):
			body := `{"nested":{"activeAccountHeaderRenderer":{"accountName":{"simpleText":"Simple Listener"},"email":{"simpleText":"simple@example.com"},"channelHandle":{"simpleText":"@simple"}}}}`
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
		case strings.Contains(r.URL.Path, "account/accounts_list"):
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		default:
			return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		}
	})}
	c := newClientWithHTTP(hc)
	defer c.Close()
	if err := c.SetAuthSession("SAPISID=sap1; SID=sid1", "acct||keep-sync", "keep-page", "1"); err != nil {
		t.Fatal(err)
	}
	info, err := c.FetchAccountInfo(context.Background())
	if err != nil {
		t.Fatalf("FetchAccountInfo() error: %v", err)
	}
	if info.Account.Name != "Simple Listener" || info.Account.Email != "simple@example.com" || info.Account.ChannelHandle != "@simple" {
		t.Fatalf("unexpected account info: %+v", info.Account)
	}
	if info.DataSyncID != "keep-sync" || info.DelegatedSessionID != "keep-page" || info.AuthUser != "1" {
		t.Fatalf("routing IDs wiped: %+v", info)
	}
}

func TestLikeVideoRetriesOnceOn401AfterScopeRefresh(t *testing.T) {
	var likeCalls, scopeCalls atomic.Int32
	hc := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.Method == http.MethodGet && r.URL.Host == "music.youtube.com":
			scopeCalls.Add(1)
			html := `<script>ytcfg.set({"LOGGED_IN":true,"DATASYNC_ID":"acct||new-sync","INNERTUBE_CLIENT_VERSION":"1.20261202.00.00"});</script>`
			hdr := http.Header{"Content-Type": {"text/html"}}
			hdr.Add("Set-Cookie", "__Secure-1PSIDTS=fresh-ts; Domain=.youtube.com; Path=/; Max-Age=600")
			return &http.Response{StatusCode: http.StatusOK, Header: hdr, Body: io.NopCloser(strings.NewReader(html))}, nil
		case strings.Contains(r.URL.Path, "like/like"):
			n := likeCalls.Add(1)
			if n == 1 {
				return &http.Response{StatusCode: http.StatusUnauthorized, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
			}
			if !strings.Contains(r.Header.Get("Cookie"), "__Secure-1PSIDTS=fresh-ts") {
				t.Errorf("retry missing refreshed cookie: %q", r.Header.Get("Cookie"))
			}
			if got := r.Header.Get("X-YouTube-Client-Version"); got != "1.20261202.00.00" {
				t.Errorf("retry client version = %q, want 1.20261202.00.00", got)
			}
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		default:
			return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		}
	})}
	c := newClientWithHTTP(hc)
	defer c.Close()
	if err := c.SetAuthSession("SAPISID=sap1; SID=sid1", "", "", "0"); err != nil {
		t.Fatal(err)
	}
	if err := c.LikeVideo(context.Background(), "vid12345678"); err != nil {
		t.Fatalf("LikeVideo() error: %v", err)
	}
	if likeCalls.Load() != 2 || scopeCalls.Load() != 1 {
		t.Fatalf("likeCalls=%d scopeCalls=%d, want 2/1", likeCalls.Load(), scopeCalls.Load())
	}
}
