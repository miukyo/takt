package state

import (
	"context"
	"errors"
	"strings"
	"time"

	"takt/internal/auth"
	"takt/internal/domain"
	"takt/internal/ytmusic"
)

// RestoreSavedSession loads encrypted cookies from AuthStore, activates them on YT,
// and refreshes account metadata in the background.
func (s *Store) RestoreSavedSession() {
	s.authMu.Lock()
	authStore := s.AuthStore
	s.authMu.Unlock()
	if authStore == nil {
		return
	}

	fallbackLoad := func() {
		s.runUI(func() {
			route := s.Route.Peek()
			if s.YT == nil {
				s.BrowseLoading.Set(false)
			} else if s.HasCachedRoute(route) {
				s.BrowseLoading.Set(false)
				s.enqueueBrowseRefresh(route)
			} else {
				s.LoadInitial()
			}
		})
	}
	vault, ok, err := authStore.LoadVault()
	if err != nil {
		if errors.Is(err, auth.ErrCorruptSession) {
			_ = authStore.Clear()
		}
		fallbackLoad()
		return
	}
	if !ok {
		fallbackLoad()
		return
	}
	saved, ok := vault.Active()
	if !ok {
		fallbackLoad()
		return
	}

	cleanedCookie := auth.StripAccountsHostCookies(saved.CookieHeader)
	cleanedSync := auth.NormalizeDataSyncID(saved.DataSyncID)
	if cleanedCookie != saved.CookieHeader || cleanedSync != saved.DataSyncID {
		saved.CookieHeader = cleanedCookie
		saved.DataSyncID = cleanedSync
		saved.SavedAt = time.Now().Unix()
		for i := range vault.Accounts {
			if vault.Accounts[i].ID == saved.ID {
				vault.Accounts[i] = saved
				break
			}
		}
		_ = authStore.SaveVault(vault)
	}

	if s.YT != nil {
		if err := s.setYTAuthSession(saved.CookieHeader, saved.DataSyncID, saved.DelegatedSessionID, saved.AuthUser); err != nil {
			_ = authStore.Clear()
			return
		}
	}

	acct := saved.Account
	acct.ID = saved.ID
	if strings.TrimSpace(acct.Name) == "" {
		acct.Name = "YouTube Music Account"
	}
	if strings.TrimSpace(acct.Source) == "" {
		acct.Source = saved.Source
	}
	allAccts := vaultAccountInfos(vault)
	s.runUI(func() {
		s.Accounts.Set(allAccts)
		s.Account.Set(&acct)
		s.hydrateCachedLibrary()
		if s.YT == nil {
			return
		}
		if s.HasCachedRoute(s.Route.Peek()) {
			s.enqueueBrowseRefresh(s.Route.Peek())
		} else {
			s.LoadInitial()
		}
	})

	if s.YT == nil {
		return
	}

	if saved.SavedAt > 0 {
		s.resetAuthVerifyTimestamps(time.Unix(saved.SavedAt, 0))
	} else {
		s.resetAuthVerifyTimestamps(time.Time{})
	}

	gen := s.authGen.Load()
	ctx, cancel := context.WithTimeout(context.Background(), authRecoveryTimeout)
	go func() {
		defer cancel()
		s.authVerifyMu.Lock()
		finalSession, info, verifyErr := s.verifySessionWithRecovery(ctx, gen, false)
		if verifyErr == nil {
			s.markAuthVerified(time.Now())
		}
		s.authVerifyMu.Unlock()
		s.Post(func() {
			if gen != s.authGen.Load() {
				return
			}
			if verifyErr != nil {
				if errors.Is(verifyErr, ytmusic.ErrNotAuthenticated) {
					s.AuthErr.Set("YouTube Music session needs refresh. Open Account to re-verify or sign in again.")
				}
				// Still refresh library/playlists once even if verify had a transient failure.
				s.SyncPlaylists()
				s.SyncFavorites()
				s.SyncLibrary()
				return
			}
			s.AuthErr.Set("")
			s.applyVerifiedAccount(finalSession, info)
			s.SyncPlaylists()
			s.SyncFavorites()
			s.SyncLibrary()
			s.SyncHistory()
		})
	}()
}

// OpenAuthDialog opens the Account / Sign-In dialog.
func (s *Store) OpenAuthDialog() {
	s.AuthErr.Set("")
	s.AuthDialog.Set(true)
}

// CloseAuthDialog cancels any pending sign-in flow and dismisses the Account dialog.
func (s *Store) CloseAuthDialog() {
	s.CancelPendingAuth()
	s.AuthDialog.Set(false)
}

// CancelPendingAuth aborts any active WebView login window or session verification.
func (s *Store) CancelPendingAuth() {
	s.authMu.Lock()
	cancelCtx := s.authCancel
	cancelWV := s.webViewCancel
	s.authCancel = nil
	s.webViewCancel = nil
	s.authGen.Add(1)
	s.authMu.Unlock()

	if cancelCtx != nil {
		cancelCtx()
	}
	if cancelWV != nil {
		cancelWV()
	}
	s.AuthBusy.Set(false)
	s.AuthStatus.Set("")
}

// SignInWithWebView opens a private WebView window to sign into YouTube Music.
func (s *Store) SignInWithWebView() {
	s.authMu.Lock()
	launcher := s.webViewLoginFn
	s.authMu.Unlock()
	if launcher == nil {
		s.AuthErr.Set("WebView sign-in is unavailable.")
		return
	}

	gen := s.beginAuthOperation("Opening Google sign-in window…")
	cancelWV := launcher(
		s.Window(),
		func(status string) {
			s.Post(func() {
				if gen == s.authGen.Load() {
					s.AuthStatus.Set(status)
				}
			})
		},
		func(res auth.WebViewLoginResult, err error) {
			s.Post(func() {
				if gen != s.authGen.Load() {
					return
				}
				s.clearWebViewCancel(gen)
				if err != nil {
					s.AuthErr.Set("WebView sign-in failed: " + err.Error())
					s.AuthBusy.Set(false)
					s.AuthStatus.Set("")
					return
				}
				if res.Canceled {
					s.AuthBusy.Set(false)
					s.AuthStatus.Set("")
					return
				}
				s.completeCookieSignInWithScope(gen, res.CookieHeader, "WebView", scopeHints{
					dataSyncID:         res.DataSyncID,
					delegatedSessionID: res.DelegatedSessionID,
					authUser:           res.AuthUser,
					visitorData:        res.VisitorData,
					clientVersion:      res.ClientVersion,
				})
			})
		},
	)
	s.authMu.Lock()
	if gen == s.authGen.Load() {
		s.webViewCancel = cancelWV
		s.authMu.Unlock()
	} else {
		s.authMu.Unlock()
		if cancelWV != nil {
			cancelWV()
		}
	}
}

// VerifyCurrentSession refreshes the signed-in account metadata from YouTube Music.
func (s *Store) VerifyCurrentSession() {
	if s.YT == nil || !s.IsSignedInPeek() {
		return
	}
	gen := s.beginAuthOperation("Refreshing account session…")
	ctx, cancel := context.WithTimeout(context.Background(), authRecoveryTimeout)
	s.setAuthCancel(gen, cancel)

	go func() {
		defer cancel()
		s.authVerifyMu.Lock()
		s.markAuthWebViewSignedOut(time.Time{})
		finalSession, info, err := s.verifySessionWithRecovery(ctx, gen, true)
		if err == nil {
			s.markAuthVerified(time.Now())
		}
		s.authVerifyMu.Unlock()
		s.Post(func() {
			if gen != s.authGen.Load() {
				return
			}
			s.AuthBusy.Set(false)
			s.AuthStatus.Set("")
			if err != nil {
				if errors.Is(err, ytmusic.ErrNotAuthenticated) {
					s.AuthErr.Set("YouTube Music session expired. Please sign out and sign in again.")
					s.Toast("YouTube Music session expired. Please sign in again.")
					return
				}
				s.AuthErr.Set("Could not refresh session. Check your connection and try again.")
				return
			}
			s.applyVerifiedAccount(finalSession, info)
			s.SyncHistory()
			s.SyncPlaylists()
			s.SyncFavorites()
			s.SyncLibrary()
			s.Toast("Account refreshed")
		})
	}()
}

// SignOut signs out the active YouTube Music account, switching to the next saved
// account if one exists or clearing all auth state if it was the last account.
func (s *Store) SignOut() {
	active := s.Account.Peek()
	authStore := s.authStoreRef()
	if active != nil && strings.TrimSpace(active.ID) != "" && authStore != nil {
		s.RemoveAccount(active.ID)
		return
	}
	s.CancelPendingAuth()
	s.clearAuthState(authStore)
	go auth.ClearYouTubeWebViewCookies()
	s.Toast("Signed out")
}

// SwitchAccount activates another saved account from the encrypted vault.
func (s *Store) SwitchAccount(accountID string) {
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return
	}
	if cur := s.Account.Peek(); cur != nil && cur.ID == accountID {
		s.AuthDialog.Set(false)
		return
	}
	authStore := s.authStoreRef()
	if authStore == nil {
		return
	}
	s.CancelPendingAuth()

	s.authPersistMu.Lock()
	vault, target, found, err := authStore.SetActive(accountID)
	if err != nil || !found {
		s.authPersistMu.Unlock()
		if err != nil {
			s.AuthErr.Set("Could not switch account: " + err.Error())
		}
		return
	}
	if s.YT != nil {
		if err := s.setYTAuthSession(target.CookieHeader, target.DataSyncID, target.DelegatedSessionID, target.AuthUser); err != nil {
			s.authPersistMu.Unlock()
			s.AuthErr.Set("Could not activate account: " + err.Error())
			return
		}
	}
	s.authPersistMu.Unlock()

	s.activateSwitchedAccount(vault, target, "Switched to "+target.Account.Name, true)
}

// RemoveAccount deletes accountID from the encrypted vault. If it was the last
// account, Takt signs out fully; if it was active and others remain, Takt
// switches to the promoted account.
func (s *Store) RemoveAccount(accountID string) {
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return
	}
	s.CancelPendingAuth()
	authStore := s.authStoreRef()
	if authStore == nil {
		s.clearAuthState(nil)
		go auth.ClearYouTubeWebViewCookies()
		s.Toast("Signed out")
		return
	}
	wasActive := false
	if cur := s.Account.Peek(); cur != nil && cur.ID == accountID {
		wasActive = true
	}

	s.authPersistMu.Lock()
	vault, next, removed, err := authStore.Remove(accountID)
	if err != nil {
		s.authPersistMu.Unlock()
		s.AuthErr.Set("Could not remove account: " + err.Error())
		return
	}
	if !removed {
		s.authPersistMu.Unlock()
		return
	}
	if next == nil {
		s.authPersistMu.Unlock()
		s.clearAuthState(authStore)
		go auth.ClearYouTubeWebViewCookies()
		s.Toast("Signed out")
		return
	}
	if !wasActive {
		s.authPersistMu.Unlock()
		s.Accounts.Set(vaultAccountInfos(vault))
		s.Toast("Account removed")
		return
	}
	if s.YT != nil {
		if err := s.setYTAuthSession(next.CookieHeader, next.DataSyncID, next.DelegatedSessionID, next.AuthUser); err != nil {
			s.authPersistMu.Unlock()
			s.AuthErr.Set("Could not activate next account: " + err.Error())
			return
		}
	}
	s.authPersistMu.Unlock()

	s.activateSwitchedAccount(vault, *next, "Switched to "+next.Account.Name, false)
}

func (s *Store) activateSwitchedAccount(vault auth.SessionVault, target auth.SessionData, toastMsg string, closeDialog bool) {
	s.ResetHistorySync()
	s.ResetPlaylistSync()
	s.ResetFavoritesSync()
	s.ResetLibrarySync()

	acct := target.Account
	acct.ID = target.ID
	if strings.TrimSpace(acct.Name) == "" {
		acct.Name = "YouTube Music Account"
	}
	if strings.TrimSpace(acct.Source) == "" {
		acct.Source = target.Source
	}
	s.Accounts.Set(vaultAccountInfos(vault))
	s.Account.Set(&acct)
	s.AuthErr.Set("")
	s.AuthStatus.Set("")
	if closeDialog {
		s.AuthDialog.Set(false)
	}
	s.ClearHomeCache()
	s.RefreshCurrent()
	s.SyncPlaylists()
	s.SyncFavorites()
	s.SyncLibrary()
	s.SyncHistory()
	if toastMsg != "" {
		s.Toast(toastMsg)
	}

	if s.YT == nil {
		return
	}
	if target.SavedAt > 0 {
		s.resetAuthVerifyTimestamps(time.Unix(target.SavedAt, 0))
	} else {
		s.resetAuthVerifyTimestamps(time.Time{})
	}

	gen := s.authGen.Load()
	ctx, cancel := context.WithTimeout(context.Background(), authRecoveryTimeout)
	go func() {
		defer cancel()
		s.authVerifyMu.Lock()
		finalSession, info, verifyErr := s.verifySessionWithRecovery(ctx, gen, false)
		if verifyErr == nil {
			s.markAuthVerified(time.Now())
		}
		s.authVerifyMu.Unlock()
		if verifyErr != nil {
			return
		}
		s.Post(func() {
			if gen != s.authGen.Load() {
				return
			}
			s.applyVerifiedAccount(finalSession, info)
		})
	}()
}

type scopeHints struct {
	dataSyncID         string
	delegatedSessionID string
	authUser           string
	visitorData        string
	clientVersion      string
}

func (s *Store) completeCookieSignInWithScope(gen uint64, cookieHeader, source string, hints scopeHints) {
	if gen != s.authGen.Load() {
		return
	}
	s.AuthStatus.Set("Verifying YouTube Music session…")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	s.setAuthCancel(gen, cancel)

	authStore := s.authStoreRef()
	cookieHeader = auth.StripAccountsHostCookies(cookieHeader)

	go func() {
		defer cancel()
		var info ytmusic.AuthSessionInfo
		if s.YT != nil {
			var err error
			info, err = s.YT.VerifyCookieSession(ctx, cookieHeader)
			if err != nil {
				s.Post(func() {
					if gen != s.authGen.Load() {
						return
					}
					if errors.Is(err, ytmusic.ErrNotAuthenticated) {
						s.AuthErr.Set("Those cookies are not signed into YouTube Music. Please try again.")
					} else if errors.Is(err, ytmusic.ErrMissingAuthCookies) {
						s.AuthErr.Set("Missing required YouTube Music authentication cookies.")
					} else {
						s.AuthErr.Set("Could not verify YouTube Music session: " + err.Error())
					}
					s.AuthBusy.Set(false)
					s.AuthStatus.Set("")
				})
				return
			}
		} else {
			info = ytmusic.AuthSessionInfo{
				Account: domain.AccountInfo{
					Name:   "YouTube Music Account",
					Source: source,
				},
				AuthUser: "0",
			}
		}

		info.Account.Source = source
		saveData, vd, cv := buildSessionFromInfo(auth.SessionData{
			CookieHeader: cookieHeader,
			Source:       source,
		}, cookieHeader, info, hints)
		vault, saved, err := s.commitSession(gen, authStore, saveData, "")
		if err != nil {
			if errors.Is(err, errAuthSuperseded) {
				return
			}
			s.Post(func() {
				if gen != s.authGen.Load() {
					return
				}
				var commitErr *authCommitError
				if errors.As(err, &commitErr) && commitErr.activate {
					s.AuthErr.Set("Could not activate session: " + commitErr.err.Error())
				} else {
					s.AuthErr.Set("Could not save cookies securely: " + err.Error())
				}
				s.AuthBusy.Set(false)
				s.AuthStatus.Set("")
			})
			return
		}
		if s.YT != nil {
			s.YT.AdoptSessionScope(saved.DataSyncID, saved.DelegatedSessionID, saved.AuthUser, vd, cv)
		}
		s.markAuthSignedIn(time.Now(), strings.EqualFold(source, "WebView"))

		acct := saved.Account
		acct.ID = saved.ID
		var allAccts []domain.AccountInfo
		if authStore != nil {
			allAccts = vaultAccountInfos(vault)
		}
		s.Post(func() {
			if gen != s.authGen.Load() {
				return
			}
			s.ResetHistorySync()
			s.ResetPlaylistSync()
			s.ResetFavoritesSync()
			s.ResetLibrarySync()
			if len(allAccts) > 0 {
				s.Accounts.Set(allAccts)
			} else {
				curList := s.Accounts.Peek()
				updatedList := make([]domain.AccountInfo, 0, len(curList)+1)
				replaced := false
				for _, item := range curList {
					if item.ID == acct.ID {
						updatedList = append(updatedList, acct)
						replaced = true
					} else {
						updatedList = append(updatedList, item)
					}
				}
				if !replaced {
					updatedList = append(updatedList, acct)
				}
				s.Accounts.Set(updatedList)
			}
			s.Account.Set(&acct)
			s.AuthBusy.Set(false)
			s.AuthStatus.Set("")
			s.AuthErr.Set("")
			s.AuthDialog.Set(false)
			s.ClearHomeCache()
			s.RefreshCurrent()
			s.SyncHistory()
			s.SyncPlaylists()
			s.SyncFavorites()
			s.SyncLibrary()
			s.Toast("Signed in as " + acct.Name)
		})
	}()
}

func (s *Store) beginAuthOperation(status string) uint64 {
	s.authMu.Lock()
	cancelCtx := s.authCancel
	cancelWV := s.webViewCancel
	s.authCancel = nil
	s.webViewCancel = nil
	gen := s.authGen.Add(1)
	s.authMu.Unlock()

	if cancelCtx != nil {
		cancelCtx()
	}
	if cancelWV != nil {
		cancelWV()
	}
	s.AuthErr.Set("")
	s.AuthStatus.Set(status)
	s.AuthBusy.Set(true)
	return gen
}

func (s *Store) setAuthCancel(gen uint64, cancel context.CancelFunc) {
	s.authMu.Lock()
	if gen == s.authGen.Load() {
		s.authCancel = cancel
		s.authMu.Unlock()
		return
	}
	s.authMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *Store) clearWebViewCancel(gen uint64) {
	s.authMu.Lock()
	if gen == s.authGen.Load() {
		s.webViewCancel = nil
	}
	s.authMu.Unlock()
}
