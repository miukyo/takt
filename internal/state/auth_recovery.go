package state

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"takt/internal/auth"
	"takt/internal/domain"
	"takt/internal/ytmusic"
)

const (
	authRecoveryCooldown                = 2 * time.Minute
	authRecoveryTimeout                 = 45 * time.Second
	authRecentVerifySkip                = 10 * time.Second
	defaultAuthRefreshInterval          = 20 * time.Minute
	defaultAuthWebViewKeepAliveInterval = 3 * time.Hour
	authWebViewSignedOutBackoff         = 2 * time.Hour
)

var (
	errAuthSuperseded         = errors.New("auth flow superseded")
	errWebViewAccountMismatch = errors.New("webview session belongs to a different account")
)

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

func (s *Store) getAuthVerifyTimestamps() (verified, wvRefreshed, wvSignedOut time.Time) {
	s.authVerifyTimestampsMu.Lock()
	verified = s.lastVerifiedAt
	wvRefreshed = s.lastWebViewRefreshAt
	wvSignedOut = s.lastWebViewSignedOutAt
	s.authVerifyTimestampsMu.Unlock()
	return verified, wvRefreshed, wvSignedOut
}

func (s *Store) resetAuthVerifyTimestamps(wvRefreshed time.Time) {
	s.authVerifyTimestampsMu.Lock()
	s.lastVerifiedAt = time.Time{}
	s.lastWebViewRefreshAt = wvRefreshed
	s.lastWebViewSignedOutAt = time.Time{}
	s.authVerifyTimestampsMu.Unlock()
}

func (s *Store) markAuthVerified(now time.Time) {
	s.authVerifyTimestampsMu.Lock()
	s.lastVerifiedAt = now
	s.authVerifyTimestampsMu.Unlock()
}

func (s *Store) markAuthWebViewRefreshed(now time.Time) {
	s.authVerifyTimestampsMu.Lock()
	s.lastWebViewRefreshAt = now
	s.authVerifyTimestampsMu.Unlock()
}

func (s *Store) markAuthWebViewSignedOut(now time.Time) {
	s.authVerifyTimestampsMu.Lock()
	s.lastWebViewSignedOutAt = now
	s.authVerifyTimestampsMu.Unlock()
}

func (s *Store) markAuthSignedIn(now time.Time, fromWebView bool) {
	s.authVerifyTimestampsMu.Lock()
	s.lastVerifiedAt = now
	s.lastWebViewSignedOutAt = time.Time{}
	if fromWebView {
		s.lastWebViewRefreshAt = now
	}
	s.authVerifyTimestampsMu.Unlock()
}

// trySilentWebViewRefresh runs the persistent hidden WebView refresher and commits
// rotated cookies when they match the active account. Caller must hold s.authVerifyMu.
func (s *Store) trySilentWebViewRefresh(ctx context.Context, gen uint64, store *auth.Store, session auth.SessionData) (auth.SessionData, ytmusic.AuthSessionInfo, bool, error) {
	if ctx.Err() != nil {
		return session, ytmusic.AuthSessionInfo{}, false, ctx.Err()
	}
	refreshWV := s.webViewRefresher()
	if refreshWV == nil {
		return session, ytmusic.AuthSessionInfo{}, false, nil
	}
	wvRes, wvErr := refreshWV(ctx, s.Window())
	if gen != s.authGen.Load() {
		return session, ytmusic.AuthSessionInfo{}, true, errAuthSuperseded
	}
	if wvErr != nil {
		if errors.Is(wvErr, auth.ErrWebViewSignedOut) {
			s.markAuthWebViewSignedOut(time.Now())
		}
		return session, ytmusic.AuthSessionInfo{}, true, wvErr
	}
	if wvRes.Canceled || strings.TrimSpace(wvRes.CookieHeader) == "" {
		return session, ytmusic.AuthSessionInfo{}, true, nil
	}
	wvCookie := auth.StripAccountsHostCookies(wvRes.CookieHeader)
	freshInfo, verifyErr := s.YT.VerifyCookieSession(ctx, wvCookie)
	if verifyErr != nil {
		if ctx.Err() != nil {
			return session, ytmusic.AuthSessionInfo{}, true, ctx.Err()
		}
		return session, ytmusic.AuthSessionInfo{}, true, verifyErr
	}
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
		s.markAuthWebViewRefreshed(time.Now())
		return session, ytmusic.AuthSessionInfo{}, true, errWebViewAccountMismatch
	}
	_, fresh, err := s.commitSession(gen, store, fresh, session.ID)
	if err != nil {
		return session, ytmusic.AuthSessionInfo{}, true, err
	}
	s.YT.AdoptSessionScope(fresh.DataSyncID, fresh.DelegatedSessionID, fresh.AuthUser, vd, cv)
	s.authVerifyTimestampsMu.Lock()
	s.lastWebViewSignedOutAt = time.Time{}
	s.lastWebViewRefreshAt = time.Now()
	s.authVerifyTimestampsMu.Unlock()
	return fresh, freshInfo, true, nil
}

// verifySessionWithRecovery refreshes scope from music.youtube.com ytcfg (never
// calling RotateCookies), verifies account metadata, then falls back to a silent
// hidden-WebView refresh when needed.
func (s *Store) verifySessionWithRecovery(ctx context.Context, gen uint64, forceRefresh bool) (auth.SessionData, ytmusic.AuthSessionInfo, error) {
	return s.verifySessionWithRecoveryMode(ctx, gen, forceRefresh, false)
}

// verifySessionWithRecoveryMode optionally runs a proactive hidden-WebView refresh
// before HTTP scope verification (caller must hold s.authVerifyMu).
func (s *Store) verifySessionWithRecoveryMode(ctx context.Context, gen uint64, forceRefresh, proactiveWebView bool) (auth.SessionData, ytmusic.AuthSessionInfo, error) {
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

	wvAttempted := false
	_, _, lastWVSignedOut := s.getAuthVerifyTimestamps()
	if proactiveWebView &&
		(session.Source == "" || strings.EqualFold(session.Source, "WebView")) &&
		(lastWVSignedOut.IsZero() || time.Since(lastWVSignedOut) >= authWebViewSignedOutBackoff) {
		fresh, freshInfo, attempted, wvErr := s.trySilentWebViewRefresh(ctx, gen, store, session)
		wvAttempted = attempted
		if attempted && wvErr == nil && freshInfo.Account.Name != "" {
			return fresh, freshInfo, nil
		}
		if errors.Is(wvErr, errAuthSuperseded) || ctx.Err() != nil {
			if wvErr != nil {
				return session, ytmusic.AuthSessionInfo{}, wvErr
			}
			return session, ytmusic.AuthSessionInfo{}, ctx.Err()
		}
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
	if !wvAttempted && ctx.Err() == nil {
		fresh, freshInfo, attempted, wvErr := s.trySilentWebViewRefresh(ctx, gen, store, session)
		if attempted && wvErr == nil && freshInfo.Account.Name != "" {
			return fresh, freshInfo, nil
		}
		if errors.Is(wvErr, errAuthSuperseded) {
			return session, info, errAuthSuperseded
		}
		if errors.Is(wvErr, context.Canceled) || errors.Is(wvErr, context.DeadlineExceeded) {
			return session, info, wvErr
		}
		if attempted && wvErr != nil && !errors.Is(wvErr, auth.ErrWebViewSignedOut) && !errors.Is(wvErr, auth.ErrWebViewUnavailable) && !errors.Is(wvErr, errWebViewAccountMismatch) {
			if _, ok := wvErr.(*authCommitError); ok {
				return session, info, wvErr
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

	s.resetAuthVerifyTimestamps(time.Time{})

	s.Account.Set(nil)
	s.Accounts.Set(nil)
	s.AuthErr.Set("")
	s.AuthStatus.Set("")
	s.ClearHomeCache()
	s.RefreshCurrent()
}

// StartAuthAutoRefresh begins periodic silent YouTube Music session refreshes on
// a background ticker so cookies and scope stay fresh without manual intervention.
func (s *Store) StartAuthAutoRefresh() {
	if s == nil {
		return
	}
	s.authMu.Lock()
	if s.authAutoRefreshRunning {
		s.authMu.Unlock()
		return
	}
	interval := s.authRefreshInterval
	if interval <= 0 {
		interval = defaultAuthRefreshInterval
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.authAutoRefreshCancel = cancel
	s.authAutoRefreshRunning = true
	s.authMu.Unlock()

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.RefreshAuthSessionIfStale()
			}
		}
	}()
}

// StopAuthAutoRefresh stops the periodic session refresh loop and detaches window focus hooks.
func (s *Store) StopAuthAutoRefresh() {
	if s == nil {
		return
	}
	s.authMu.Lock()
	cancel := s.authAutoRefreshCancel
	s.authAutoRefreshCancel = nil
	s.authAutoRefreshRunning = false
	resumeTimer := s.authResumeTimer
	s.authResumeTimer = nil
	s.authMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if resumeTimer != nil {
		resumeTimer.Stop()
	}
	s.detachWindowFocus()
}

// RefreshAuthSessionOnResume triggers a stale auth refresh when the app/window
// returns to the foreground. On Android it defers briefly so surface recreation
// and resume frame draws complete before hidden WebView or network work begins.
func (s *Store) RefreshAuthSessionOnResume() {
	if s == nil {
		return
	}
	if runtime.GOOS != "android" {
		s.RefreshAuthSessionIfStale()
		return
	}
	s.authMu.Lock()
	if s.authResumeTimer != nil {
		s.authResumeTimer.Stop()
	}
	s.authResumeTimer = time.AfterFunc(1500*time.Millisecond, func() {
		s.authMu.Lock()
		s.authResumeTimer = nil
		s.authMu.Unlock()
		s.RefreshAuthSessionIfStale()
	})
	s.authMu.Unlock()
}

// RefreshAuthSessionIfStale silently refreshes YouTube Music session scope and cookies
// (with proactive hidden-WebView rotation when stale) if at least authRefreshInterval
// has elapsed since the last successful verification.
func (s *Store) RefreshAuthSessionIfStale() {
	if s == nil || s.YT == nil || !s.IsSignedInPeek() || s.AuthBusy.Peek() || s.AuthDialog.Peek() {
		return
	}
	s.authMu.Lock()
	scopeInterval := s.authRefreshInterval
	wvInterval := s.authWebViewKeepAliveInterval
	s.authMu.Unlock()
	if scopeInterval <= 0 {
		scopeInterval = defaultAuthRefreshInterval
	}

	lastVerified, _, _ := s.getAuthVerifyTimestamps()
	if !lastVerified.IsZero() && time.Since(lastVerified) < scopeInterval {
		return
	}

	s.authRecoverMu.Lock()
	if s.authRecoveryInFlight {
		s.authRecoverMu.Unlock()
		return
	}
	s.authRecoveryInFlight = true
	gen := s.authGen.Load()
	s.authRecoverMu.Unlock()

	go func() {
		defer func() {
			s.authRecoverMu.Lock()
			s.authRecoveryInFlight = false
			s.authRecoverMu.Unlock()
		}()
		s.authVerifyMu.Lock()
		if gen != s.authGen.Load() || !s.IsSignedInPeek() || s.AuthBusy.Peek() || s.AuthDialog.Peek() {
			s.authVerifyMu.Unlock()
			return
		}
		lastVerified, lastWV, _ := s.getAuthVerifyTimestamps()
		if !lastVerified.IsZero() && time.Since(lastVerified) < scopeInterval {
			s.authVerifyMu.Unlock()
			return
		}
		wantProactiveWV := wvInterval > 0 && (lastWV.IsZero() || time.Since(lastWV) >= wvInterval)
		ctx, cancel := context.WithTimeout(context.Background(), authRecoveryTimeout)
		final, info, err := s.verifySessionWithRecoveryMode(ctx, gen, true, wantProactiveWV)
		cancel()
		if err == nil {
			s.markAuthVerified(time.Now())
		}
		s.authVerifyMu.Unlock()

		s.Post(func() {
			if gen != s.authGen.Load() || !s.IsSignedInPeek() {
				return
			}
			if err != nil {
				if errors.Is(err, ytmusic.ErrNotAuthenticated) {
					s.AuthErr.Set("YouTube Music session needs refresh. Open Account to re-verify or sign in again.")
				}
				return
			}
			hadAuthErr := s.AuthErr.Peek() != ""
			s.AuthErr.Set("")
			s.applyVerifiedAccount(final, info)
			if hadAuthErr {
				s.SyncHistory()
				s.SyncPlaylists()
				s.SyncFavorites()
				s.SyncLibrary()
			}
		})
	}()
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
		lastVerified, _, _ := s.getAuthVerifyTimestamps()
		if !lastVerified.IsZero() && time.Since(lastVerified) < authRecentVerifySkip {
			s.authVerifyMu.Unlock()
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), authRecoveryTimeout)
		final, info, err := s.verifySessionWithRecovery(ctx, gen, true)
		cancel()
		if err == nil {
			s.markAuthVerified(time.Now())
		}
		s.authVerifyMu.Unlock()
		if err != nil {
			return
		}
		s.Post(func() {
			if gen != s.authGen.Load() {
				return
			}
			s.AuthErr.Set("")
			s.applyVerifiedAccount(final, info)
			s.SyncHistory()
			s.SyncPlaylists()
			s.SyncFavorites()
			s.SyncLibrary()
		})
	}()
}
