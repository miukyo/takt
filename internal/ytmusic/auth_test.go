package ytmusic

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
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
	if info.DelegatedSessionID != "111222333" || info.DataSyncID != "sync999" {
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
