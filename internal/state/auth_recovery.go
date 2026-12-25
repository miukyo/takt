package state

import (
	"context"
	"errors"
	"strings"
	"time"

	"takt/internal/auth"
	"takt/internal/ytmusic"
)

const (
	cookieRotationPollInterval = 30 * time.Second
	authRecoveryCooldown       = 2 * time.Minute
	authRecoveryTimeout        = 45 * time.Second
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

func (s *Store) browserReader() func(context.Context, string) (string, string, error) {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	return s.browserReadFn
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

func (s *Store) commitSession(gen uint64, store *auth.Store, data auth.SessionData) error {
	s.authPersistMu.Lock()
	defer s.authPersistMu.Unlock()
	if gen != s.authGen.Load() {
		return errAuthSuperseded
	}
	if store != nil {
		if err := store.Save(data); err != nil {
			return &authCommitError{err: err}
		}
	}
	if err := s.setYTAuthSession(data.CookieHeader, data.DataSyncID, data.DelegatedSessionID, data.AuthUser); err != nil {
		return &authCommitError{activate: true, err: err}
	}
	return nil
}

// rotateStoredCookie renews the stored rotating cookies and updates both the
// encrypted session and the live InnerTube session when values changed.
func (s *Store) rotateStoredCookie(ctx context.Context, gen uint64, force bool) (auth.CookieRotationResult, error) {
	if s.YT == nil || s.cookieRotator == nil {
		return auth.CookieRotationResult{}, nil
	}
	store := s.authStoreRef()
	if store == nil {
		return auth.CookieRotationResult{}, nil
	}

	s.rotationOpMu.Lock()
	defer s.rotationOpMu.Unlock()

	if gen != s.authGen.Load() {
		return auth.CookieRotationResult{}, errAuthSuperseded
	}
	saved, ok, err := store.Load()
	if err != nil || !ok {
		return auth.CookieRotationResult{}, err
	}

	result, err := s.cookieRotator.Rotate(ctx, saved.CookieHeader, force)
	if err != nil {
		return result, err
	}
	if len(result.Changed) == 0 || result.CookieHeader == "" {
		return result, nil
	}

	s.authPersistMu.Lock()
	defer s.authPersistMu.Unlock()
	if gen != s.authGen.Load() {
		return auth.CookieRotationResult{}, errAuthSuperseded
	}
	current, ok, err := store.Load()
	if err != nil || !ok {
		return auth.CookieRotationResult{}, err
	}
	if current.CookieHeader != saved.CookieHeader {
		result.Changed = nil
		result.CookieHeader = current.CookieHeader
		return result, nil
	}
	current.CookieHeader = result.CookieHeader
	current.SavedAt = time.Now().Unix()
	if err := store.Save(current); err != nil {
		return result, err
	}
	if err := s.setYTAuthSession(current.CookieHeader, current.DataSyncID, current.DelegatedSessionID, current.AuthUser); err != nil {
		return result, err
	}
	return result, nil
}

// verifySessionWithRecovery tries an in-place cookie rotation, then verifies the
// account, and finally re-extracts fresh cookies from the original browser
// profile if the stored session is no longer accepted.
func (s *Store) verifySessionWithRecovery(ctx context.Context, gen uint64, forceRotate bool) (auth.SessionData, ytmusic.AuthSessionInfo, error) {
	store := s.authStoreRef()
	if s.YT == nil || store == nil {
		return auth.SessionData{}, ytmusic.AuthSessionInfo{}, ytmusic.ErrNotAuthenticated
	}

	if _, err := s.rotateStoredCookie(ctx, gen, forceRotate); err != nil {
		if errors.Is(err, errAuthSuperseded) {
			return auth.SessionData{}, ytmusic.AuthSessionInfo{}, err
		}
		if ctx.Err() != nil {
			return auth.SessionData{}, ytmusic.AuthSessionInfo{}, ctx.Err()
		}
	}
	if gen != s.authGen.Load() {
		return auth.SessionData{}, ytmusic.AuthSessionInfo{}, errAuthSuperseded
	}

	session, ok, err := store.Load()
	if err != nil {
		return auth.SessionData{}, ytmusic.AuthSessionInfo{}, err
	}
	if !ok {
		return auth.SessionData{}, ytmusic.AuthSessionInfo{}, ytmusic.ErrNotAuthenticated
	}

	info, fetchErr := s.YT.FetchAccountInfo(ctx)
	if fetchErr == nil {
		return session, info, nil
	}
	if !errors.Is(fetchErr, ytmusic.ErrNotAuthenticated) {
		return session, info, fetchErr
	}
	if gen != s.authGen.Load() {
		return session, info, errAuthSuperseded
	}

	readFn := s.browserReader()
	if readFn == nil || strings.TrimSpace(session.SourceProfileID) == "" {
		return session, info, fetchErr
	}
	freshHeader, label, readErr := readFn(ctx, session.SourceProfileID)
	if readErr != nil || strings.TrimSpace(freshHeader) == "" {
		return session, info, fetchErr
	}
	freshInfo, verifyErr := s.YT.VerifyCookieSession(ctx, freshHeader)
	if verifyErr != nil {
		if ctx.Err() != nil {
			return session, info, ctx.Err()
		}
		return session, info, fetchErr
	}

	fresh := session
	fresh.CookieHeader = freshHeader
	fresh.DataSyncID = freshInfo.DataSyncID
	fresh.DelegatedSessionID = freshInfo.DelegatedSessionID
	fresh.AuthUser = freshInfo.AuthUser
	if strings.TrimSpace(label) != "" {
		fresh.Source = label
	}
	if strings.TrimSpace(fresh.Source) == "" {
		fresh.Source = "browser"
	}
	freshInfo.Account.Source = fresh.Source
	fresh.Account = freshInfo.Account
	fresh.SavedAt = time.Now().Unix()
	if err := s.commitSession(gen, store, fresh); err != nil {
		return session, info, err
	}
	return fresh, freshInfo, nil
}

// saveVerifiedAccount updates non-cookie metadata from a verified account while
// preserving the newest rotated cookie header.
func (s *Store) saveVerifiedAccount(store *auth.Store, data auth.SessionData) error {
	s.authPersistMu.Lock()
	defer s.authPersistMu.Unlock()
	if store == nil {
		return nil
	}
	current, ok, err := store.Load()
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	sessionChanged := current.DataSyncID != data.DataSyncID ||
		current.DelegatedSessionID != data.DelegatedSessionID ||
		current.AuthUser != data.AuthUser
	current.DataSyncID = data.DataSyncID
	current.DelegatedSessionID = data.DelegatedSessionID
	current.AuthUser = data.AuthUser
	current.Account = data.Account
	if strings.TrimSpace(data.Source) != "" {
		current.Source = data.Source
	}
	current.SavedAt = time.Now().Unix()
	if err := store.Save(current); err != nil {
		return err
	}
	if !sessionChanged {
		return nil
	}
	return s.setYTAuthSession(current.CookieHeader, current.DataSyncID, current.DelegatedSessionID, current.AuthUser)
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
	refreshed.DataSyncID = info.DataSyncID
	refreshed.DelegatedSessionID = info.DelegatedSessionID
	refreshed.AuthUser = info.AuthUser
	refreshed.Source = source
	refreshed.Account = updated
	if store := s.authStoreRef(); store != nil {
		_ = s.saveVerifiedAccount(store, refreshed)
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
	s.AuthErr.Set("")
	s.AuthStatus.Set("")
	s.LockedBrowserProfile.Set(nil)
	s.ClearHomeCache()
	s.RefreshCurrent()
}

func (s *Store) expireSession(store *auth.Store) {
	s.CancelPendingAuth()
	s.clearAuthState(store)
	s.Toast("YouTube Music session expired. Please sign in again.")
}

// maybeRecoverAuth performs a single recovery attempt when a remote call reports
// an expired session, then refreshes synced library views on success.
func (s *Store) maybeRecoverAuth() {
	if s == nil || s.YT == nil || s.cookieRotator == nil || !s.IsSignedInPeek() {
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
		ctx, cancel := context.WithTimeout(context.Background(), authRecoveryTimeout)
		final, info, err := s.verifySessionWithRecovery(ctx, gen, true)
		cancel()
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

// StartCookieRotation runs periodic keep-alive cookie rotation until the returned
// stop function is called.
func (s *Store) StartCookieRotation() func() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.runCookieRotation(ctx)
	}()
	return func() {
		cancel()
		<-done
	}
}

func (s *Store) runCookieRotation(ctx context.Context) {
	ticker := time.NewTicker(cookieRotationPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if s.YT == nil || s.cookieRotator == nil || !s.IsSignedInPeek() {
			continue
		}
		gen := s.authGen.Load()
		rctx, cancel := context.WithTimeout(ctx, authRecoveryTimeout)
		result, err := s.rotateStoredCookie(rctx, gen, false)
		cancel()
		if err != nil {
			continue
		}
		if result.Rejected && ctx.Err() == nil {
			s.maybeRecoverAuth()
		}
	}
}
