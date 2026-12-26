package ytmusic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/miukyo/innertubex"
	"github.com/miukyo/innertubex/cipher"
	"github.com/miukyo/innertubex/extraction"
	"github.com/miukyo/innertubex/models"
	"github.com/miukyo/innertubex/models/response"

	"takt/internal/domain"
)

const maxAuthResponseBytes = 1024 * 1024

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
}

func newClientWithHTTP(hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{}
	}
	it := innertubex.New(hc)
	store := cipher.NewRemotePlayerConfigStore(hc, nil)
	cipherSvc := cipher.NewService(hc, store)
	ext := extraction.NewInnerTubeExtractor(
		extraction.NewYtConfigParser(hc, it, store, cipherSvc, nil),
		cipherSvc,
		it,
	)
	return &Client{
		apiHC:          hc,
		streamHC:       hc,
		it:             it,
		playerCfgStore: store,
		cipherSvc:      cipherSvc,
		extractor:      ext,
	}
}

// SetAuthSession activates YouTube Music cookie authentication on the underlying InnerTube client.
func (c *Client) SetAuthSession(cookie, dataSyncID, delegatedSessionID, authUser string) error {
	if c == nil || c.it == nil {
		return nil
	}
	if strings.TrimSpace(cookie) == "" {
		c.ClearAuthSession()
		return nil
	}
	if innertubex.ResolveSapisidValue(cookie) == "" {
		return ErrMissingAuthCookies
	}
	if strings.TrimSpace(authUser) == "" {
		authUser = "0"
	}
	return c.it.ReplaceSession(cookie, "", dataSyncID, authUser, true, delegatedSessionID)
}

// ClearAuthSession removes active cookies and account identifiers from the InnerTube client.
func (c *Client) ClearAuthSession() {
	if c == nil || c.it == nil {
		return
	}
	_ = c.it.ReplaceSession("", "", "", "0", false, "")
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
	return fetchAccountInfoFromIT(ctx, c.it)
}

// VerifyCookieSession validates cookie against YouTube Music without mutating the live client session.
func (c *Client) VerifyCookieSession(ctx context.Context, cookie string) (AuthSessionInfo, error) {
	if c == nil || c.it == nil {
		return AuthSessionInfo{}, ErrNotAuthenticated
	}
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
	return fetchAccountInfoFromIT(ctx, iso)
}

func fetchAccountInfoFromIT(ctx context.Context, it *innertubex.InnerTube) (AuthSessionInfo, error) {
	resp, err := it.AccountMenu(ctx, models.ClientWebRemix)
	if err != nil {
		return AuthSessionInfo{}, err
	}
	body, err := innertubex.ReadTextLimited(resp, maxAuthResponseBytes)
	if err != nil {
		return AuthSessionInfo{}, err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return AuthSessionInfo{}, ErrNotAuthenticated
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return AuthSessionInfo{}, fmt.Errorf("account check failed with HTTP %d", resp.StatusCode)
	}

	var menu response.AccountMenuResponse
	if err := json.Unmarshal([]byte(body), &menu); err != nil {
		return AuthSessionInfo{}, err
	}

	var header *response.ActiveAccountHeaderRenderer
	for _, action := range menu.Actions {
		if action.OpenPopupAction != nil &&
			action.OpenPopupAction.Popup != nil &&
			action.OpenPopupAction.Popup.MultiPageMenuRenderer != nil &&
			action.OpenPopupAction.Popup.MultiPageMenuRenderer.Header != nil &&
			action.OpenPopupAction.Popup.MultiPageMenuRenderer.Header.ActiveAccountHeaderRenderer != nil {
			header = action.OpenPopupAction.Popup.MultiPageMenuRenderer.Header.ActiveAccountHeaderRenderer
			break
		}
	}
	if header == nil {
		return AuthSessionInfo{}, ErrNotAuthenticated
	}

	rawInfo := header.ToAccountInfo()
	name := strings.TrimSpace(rawInfo.Name)
	email := strings.TrimSpace(rawInfo.Email)
	if (name == "" || name == "Unknown") && email == "" {
		return AuthSessionInfo{}, ErrNotAuthenticated
	}
	if name == "" || name == "Unknown" {
		name = email
	}

	info := AuthSessionInfo{
		Account: domain.AccountInfo{
			Name:          name,
			Email:         email,
			ChannelHandle: strings.TrimSpace(rawInfo.ChannelHandle),
			AvatarURL:     domain.HighResThumb(rawInfo.ThumbnailURL, 160),
		},
		AuthUser: "0",
	}

	// Best-effort lookup for delegated/brand channel IDs.
	if listResp, listErr := it.AccountsList(ctx, models.ClientWebRemix); listErr == nil {
		if listBody, readErr := innertubex.ReadTextLimited(listResp, maxAuthResponseBytes); readErr == nil && listResp.StatusCode >= 200 && listResp.StatusCode < 300 {
			var parsed response.AccountsListResponse
			if json.Unmarshal([]byte(listBody), &parsed) == nil {
				for _, acct := range parsed.ExtractAccounts() {
					if acct.IsSelected && acct.PageID != "" {
						info.DelegatedSessionID = acct.PageID
						if acct.DataSyncID != "" {
							info.DataSyncID = strings.Split(acct.DataSyncID, "||")[0]
						}
						break
					}
				}
			}
		}
	}

	return info, nil
}
