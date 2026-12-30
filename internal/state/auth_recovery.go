package state

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"takt/internal/auth"
	"takt/internal/domain"
	"takt/internal/ytmusic"
)

const (
	authRecoveryCooldown = 2 * time.Minute
	authRecoveryTimeout  = 45 * time.Second
	authRecentVerifySkip = 10 * time.Second
)

var errAuthSuperseded = errors.New("auth flow superseded")

type authCommitError struct {
	activate bool
	err      error
}

func (e *authCommitError) Error() string { return e.err.Error() }
func (e *authCommitError) Unwrap() error { return e.err }

func (s *Store) authStoreRef() *auth.Store {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	return s.AuthStore
}

func (s *Store) webViewRefresher() func(context.Context, *mygo.Window) (auth.WebViewLoginResult, error) {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	return s.webViewRefreshFn
}

func (s *Store) setYTAuthSession(cookie, dataSyncID, delegatedSessionID, authUser string) error {
	s.ytAuthMu.Lock()
	defer s.ytAuthMu.Unlock()
	if s.YT == nil {
		return nil
	}
	return s.YT.SetAuthSession(cookie, dataSyncID, delegatedSessionID, authUser)
}

func (s *Store) clearYTAuthSession() {
	s.ytAuthMu.Lock()
	defer s.ytAuthMu.Unlock()
	if s.YT != nil {
		s.YT.ClearAuthSession()
	}
}

func vaultAccountInfos(v auth.SessionVault) []domain.AccountInfo {
	if len(v.Accounts) == 0 {
		return nil
	}
	out := make([]domain.AccountInfo, 0, len(v.Accounts))
	for _, entry := range v.Accounts {
		acct := entry.Account
		acct.ID = entry.ID
		if strings.TrimSpace(acct.Name) == "" {
			acct.Name = "YouTube Music Account"
		}
		if strings.TrimSpace(acct.Source) == "" {
			acct.Source = entry.Source
		}
		out = append(out, acct)
	}
	return out
}

func sameAccountIdentity(existing auth.SessionData, fresh ytmusic.AuthSessionInfo) bool {
	exEmail := strings.ToLower(strings.TrimSpace(existing.Account.Email))
	exHandle := strings.ToLower(strings.TrimSpace(existing.Account.ChannelHandle))
	exSync := auth.NormalizeDataSyncID(existing.DataSyncID)
	exDelegated := strings.TrimSpace(existing.DelegatedSessionID)
	if exEmail == "" && exHandle == "" && exSync == "" && exDelegated == "" {
		return true
	}
	if d := strings.TrimSpace(fresh.DelegatedSessionID); d != "" && exDelegated != "" && d == exDelegated {
		return true
	}
	if norm := auth.NormalizeDataSyncID(fresh.DataSyncID); norm != "" && exSync != "" && norm == exSync {
		return true
	}
	if e := strings.ToLower(strings.TrimSpace(fresh.Account.Email)); e != "" && exEmail != "" && e == exEmail {
		return true
	}
	if h := strings.ToLower(strings.TrimSpace(fresh.Account.ChannelHandle)); h != "" && exHandle != "" && h == exHandle {
		return true
	}
	return false
}

func (s *Store) commitSession(gen uint64, store *auth.Store, data auth.SessionData, replaceID string) (auth.SessionVault, auth.SessionData, error) {
	s.authPersistMu.Lock()
	defer s.authPersistMu.Unlock()
	if gen != s.authGen.Load() {
		return auth.SessionVault{}, auth.SessionData{}, errAuthSuperseded
	}
	var vault auth.SessionVault
	saved := data
	if store != nil {
		var err error
		vault, saved, err = store.Upsert(data, replaceID, true)
		if err != nil {
			return auth.SessionVault{}, auth.SessionData{}, &authCommitError{err: err}
		}
	} else {
		id := auth.AccountSessionID(saved)
		saved.ID = id
		saved.Account.ID = id
	}
	if err := s.setYTAuthSession(saved.CookieHeader, saved.DataSyncID, saved.DelegatedSessionID, saved.AuthUser); err != nil {
		return auth.SessionVault{}, auth.SessionData{}, &authCommitError{activate: true, err: err}
	}
	return vault, saved, nil
}

func buildSessionFromInfo(base auth.SessionData, cookieHeader string, info ytmusic.AuthSessionInfo, hints scopeHints) (auth.SessionData, string, string) {
	out := base
	out.CookieHeader = cookieHeader
	if info.CookieHeader != "" {
		out.CookieHeader = auth.StripAccountsHostCookies(info.CookieHeader)
	}
	delegatedID := strings.TrimSpace(info.DelegatedSessionID)
	if delegatedID == "" {
		delegatedID = strings.TrimSpace(hints.delegatedSessionID)
	}
	if delegatedID != "" {
		out.DelegatedSessionID = delegatedID
	}
	syncID := auth.ResolveDataSyncID(delegatedID, info.DataSyncID)
	if syncID == "" {
		syncID = auth.ResolveDataSyncID(delegatedID, hints.dataSyncID)
	}
	if syncID != "" {
		out.DataSyncID = syncID
	}
	if info.AuthUser != "" && info.AuthUser != "0" {
		out.AuthUser = info.AuthUser
	} else if fb := strings.TrimSpace(hints.authUser); fb != "" {
		out.AuthUser = fb
	} else if info.AuthUser != "" && out.AuthUser == "" {
		out.AuthUser = info.AuthUser
	}
	vd := strings.TrimSpace(info.VisitorData)
	if vd == "" {
		vd = strings.TrimSpace(hints.visitorData)
	}
	cv := strings.TrimSpace(info.ClientVersion)
	if cv == "" {
		cv = strings.TrimSpace(hints.clientVersion)
	}
	info.Account.Source = out.Source
	out.Account = info.Account
	out.SavedAt = time.Now().Unix()
	return out, vd, cv
}

func (s *Store) persistRefreshedSession(cookie, dataSyncID, delegatedSessionID, authUser string) {
	store := s.authStoreRef()
	if store == nil {
		return
	}
	gen := s.authGen.Load()
	s.authPersistMu.Lock()
	defer s.authPersistMu.Unlock()
	if gen != s.authGen.Load() || (s.YT != nil && !s.YT.IsAuthenticated()) {
		return
	}
	vault, ok, err := store.LoadVault()
	if err != nil || !ok {
		return
	}
	activeIdx := -1
	for i := range vault.Accounts {
		if vault.Accounts[i].ID == vault.ActiveID {
			activeIdx = i
			break
		}
	}
	if activeIdx < 0 {
		activeIdx = 0
	}
	current := &vault.Accounts[activeIdx]
	changed := false
	if strings.TrimSpace(cookie) != "" && current.CookieHeader != cookie {
		current.CookieHeader = cookie
		changed = true
	}
	if dataSyncID != "" {
		norm := auth.NormalizeDataSyncID(dataSyncID)
		if norm != "" && current.DataSyncID != norm {
			current.DataSyncID = norm
			changed = true
		}
	}
	if delegatedSessionID != "" && current.DelegatedSessionID != delegatedSessionID {
		current.DelegatedSessionID = delegatedSessionID
		changed = true
	}
	if authUser != "" && current.AuthUser != authUser {
		current.AuthUser = authUser
		changed = true
	}
	if !changed {
		return
	}
	current.SavedAt = time.Now().Unix()
	_ = store.SaveVault(vault)
}

// verifySessionWithRecovery refreshes scope from music.youtube.com ytcfg (never
// calling RotateCookies), verifies account metadata, then falls back to a silent
// hidden-WebView refresh when needed.
func (s *Store) verifySessionWithRecovery(ctx context.Context, gen uint64, forceRefresh bool) (auth.SessionData, ytmusic.AuthSessionInfo, error) {
	store := s.authStoreRef()
	if s.YT == nil || store == nil {
		return auth.SessionData{}, ytmusic.AuthSessionInfo{}, ytmusic.ErrNotAuthenticated
	}

	session, ok, err := store.Load()
	if err != nil {
		return auth.SessionData{}, ytmusic.AuthSessionInfo{}, err
	}
	if !ok {
		return auth.SessionData{}, ytmusic.AuthSessionInfo{}, ytmusic.ErrNotAuthenticated
	}

	if forceRefresh {
		_, _ = s.YT.RefreshSessionScope(ctx, true)
	} else {
		_ = s.YT.EnsureSessionScope(ctx)
	}
	if gen != s.authGen.Load() {
		return auth.SessionData{}, ytmusic.AuthSessionInfo{}, errAuthSuperseded
	}
	if reloaded, rOK, rErr := store.Load(); rErr == nil && rOK {
		session = reloaded
	}

	info, fetchErr := s.YT.FetchAccountInfo(ctx)
	if fetchErr == nil {
		if info.CookieHeader != "" {
			session.CookieHeader = info.CookieHeader
		}
		return session, info, nil
	}
	if !errors.Is(fetchErr, ytmusic.ErrNotAuthenticated) {
		return session, info, fetchErr
	}
	if gen != s.authGen.Load() {
		return session, info, errAuthSuperseded
	}

	// Silent hidden-WebView refresh for persistent WebView sessions (Android + Desktop).
	if ctx.Err() == nil {
		if refreshWV := s.webViewRefresher(); refreshWV != nil {
			wvRes, wvErr := refreshWV(ctx, s.Window())
			if gen != s.authGen.Load() {
				return session, info, errAuthSuperseded
			}
			if wvErr == nil && !wvRes.Canceled && strings.TrimSpace(wvRes.CookieHeader) != "" {
				wvCookie := auth.StripAccountsHostCookies(wvRes.CookieHeader)
				freshInfo, verifyErr := s.YT.VerifyCookieSession(ctx, wvCookie)
				if verifyErr == nil {
					base := session
					if strings.TrimSpace(base.Source) == "" {
						base.Source = "WebView"
					}
					fresh, vd, cv := buildSessionFromInfo(base, wvCookie, freshInfo, scopeHints{
						dataSyncID:         wvRes.DataSyncID,
						delegatedSessionID: wvRes.DelegatedSessionID,
						authUser:           wvRes.AuthUser,
						visitorData:        wvRes.VisitorData,
						clientVersion:      wvRes.ClientVersion,
					})
					if vault, vOK, vErr := store.LoadVault(); vErr == nil && vOK && len(vault.Accounts) > 1 && !sameAccountIdentity(session, freshInfo) {
						return session, info, fetchErr
					}
					_, fresh, err := s.commitSession(gen, store, fresh, session.ID)
					if err != nil {
						return session, info, err
					}
					s.YT.AdoptSessionScope(fresh.DataSyncID, fresh.DelegatedSessionID, fresh.AuthUser, vd, cv)
					return fresh, freshInfo, nil
				}
				if ctx.Err() != nil {
					return session, info, ctx.Err()
				}
			}
		}
	}

	return session, info, fetchErr
}

// saveVerifiedAccount updates non-cookie metadata from a verified account while
// preserving the newest cookies and existing routing IDs when new values are empty.
func (s *Store) saveVerifiedAccount(store *auth.Store, data auth.SessionData) (auth.SessionVault, auth.SessionData, error) {
	s.authPersistMu.Lock()
	defer s.authPersistMu.Unlock()
	if store == nil {
		return auth.SessionVault{}, data, nil
	}
	vault, ok, err := store.LoadVault()
	if err != nil {
		return auth.SessionVault{}, data, err
	}
	if !ok {
		return auth.SessionVault{}, data, nil
	}
	activeIdx := -1
	if wantID := strings.TrimSpace(data.ID); wantID != "" {
		for i := range vault.Accounts {
			if vault.Accounts[i].ID == wantID {
				activeIdx = i
				break
			}
		}
		if activeIdx < 0 {
			// Account was removed while verification was in flight; never overwrite another account.
			return vault, auth.SessionData{}, nil
		}
	} else {
		for i := range vault.Accounts {
			if vault.Accounts[i].ID == vault.ActiveID {
				activeIdx = i
				break
			}
		}
		if activeIdx < 0 {
			activeIdx = 0
		}
	}
	current := vault.Accounts[activeIdx]
	oldID := current.ID
	nextSync := current.DataSyncID
	if norm := auth.NormalizeDataSyncID(data.DataSyncID); norm != "" {
		nextSync = norm
	}
	nextDelegated := current.DelegatedSessionID
	if d := strings.TrimSpace(data.DelegatedSessionID); d != "" {
		nextDelegated = d
	}
	nextAuthUser := current.AuthUser
	if au := strings.TrimSpace(data.AuthUser); au != "" {
		nextAuthUser = au
	}
	sessionChanged := current.DataSyncID != nextSync ||
		current.DelegatedSessionID != nextDelegated ||
		current.AuthUser != nextAuthUser
	current.DataSyncID = nextSync
	current.DelegatedSessionID = nextDelegated
	current.AuthUser = nextAuthUser
	current.Account = data.Account
	if strings.TrimSpace(data.Source) != "" {
		current.Source = data.Source
	}
	nextID := auth.AccountSessionID(current)
	current.ID = nextID
	current.Account.ID = nextID
	current.SavedAt = time.Now().Unix()
	vault.Accounts[activeIdx] = current
	if vault.ActiveID == oldID || vault.ActiveID == "" {
		vault.ActiveID = nextID
	}
	if err := store.SaveVault(vault); err != nil {
		return auth.SessionVault{}, current, err
	}
	vault.Normalize()
	if !sessionChanged {
		return vault, current, nil
	}
	return vault, current, s.setYTAuthSession(current.CookieHeader, current.DataSyncID, current.DelegatedSessionID, current.AuthUser)
}

func (s *Store) applyVerifiedAccount(final auth.SessionData, info ytmusic.AuthSessionInfo) {
	source := strings.TrimSpace(final.Source)
	if source == "" {
		if acct := s.Account.Peek(); acct != nil {
			source = acct.Source
		}
	}
	updated := info.Account
	updated.Source = source
	refreshed := final
	if norm := auth.NormalizeDataSyncID(info.DataSyncID); norm != "" {
		refreshed.DataSyncID = norm
	}
	if d := strings.TrimSpace(info.DelegatedSessionID); d != "" {
		refreshed.DelegatedSessionID = d
	}
	if au := strings.TrimSpace(info.AuthUser); au != "" {
		refreshed.AuthUser = au
	}
	refreshed.Source = source
	refreshed.Account = updated
	if store := s.authStoreRef(); store != nil {
		vault, saved, err := s.saveVerifiedAccount(store, refreshed)
		if err != nil {
			return
		}
		if len(vault.Accounts) == 0 {
			return
		}
		if saved.ID == "" {
			// Account was removed while verification was in flight.
			s.Accounts.Set(vaultAccountInfos(vault))
			return
		}
		if vault.ActiveID != "" && vault.ActiveID != saved.ID {
			s.Accounts.Set(vaultAccountInfos(vault))
			return
		}
		updated = saved.Account
		updated.ID = saved.ID
		s.Accounts.Set(vaultAccountInfos(vault))
	}
	if updated.ID == "" {
		updated.ID = final.ID
	}
	s.Account.Set(&updated)
}

// clearAuthState removes the live and persisted session and resets synced views.
func (s *Store) clearAuthState(store *auth.Store) {
	s.ResetHistorySync()
	s.ResetPlaylistSync()
	s.ResetFavoritesSync()
	s.ResetLibrarySync()

	s.authPersistMu.Lock()
	if store != nil {
		_ = store.Clear()
	}
	s.clearYTAuthSession()
	s.authPersistMu.Unlock()

	s.Account.Set(nil)
	s.Accounts.Set(nil)
	s.AuthErr.Set("")
	s.AuthStatus.Set("")
	s.ClearHomeCache()
	s.RefreshCurrent()
}

// maybeRecoverAuth performs a single recovery attempt when a remote call reports
// an expired session, then refreshes synced library views on success.
func (s *Store) maybeRecoverAuth() {
	if s == nil || s.YT == nil || !s.IsSignedInPeek() {
		return
	}
	s.authRecoverMu.Lock()
	if s.authRecoveryInFlight || (!s.lastAuthRecoveryAt.IsZero() && time.Since(s.lastAuthRecoveryAt) < authRecoveryCooldown) {
		s.authRecoverMu.Unlock()
		return
	}
	s.authRecoveryInFlight = true
	s.lastAuthRecoveryAt = time.Now()
	gen := s.authGen.Load()
	s.authRecoverMu.Unlock()

	go func() {
		defer func() {
			s.authRecoverMu.Lock()
			s.authRecoveryInFlight = false
			s.authRecoverMu.Unlock()
		}()
		s.authVerifyMu.Lock()
		if !s.lastVerifiedAt.IsZero() && time.Since(s.lastVerifiedAt) < authRecentVerifySkip {
			s.authVerifyMu.Unlock()
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), authRecoveryTimeout)
		final, info, err := s.verifySessionWithRecovery(ctx, gen, true)
		cancel()
		if err == nil {
			s.lastVerifiedAt = time.Now()
		}
		s.authVerifyMu.Unlock()
		if err != nil {
			return
		}
		s.Post(func() {
			if gen != s.authGen.Load() {
				return
			}
			s.applyVerifiedAccount(final, info)
			s.SyncHistory()
			s.SyncPlaylists()
			s.SyncFavorites()
			s.SyncLibrary()
		})
	}()
}
