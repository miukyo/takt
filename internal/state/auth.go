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

	saved, ok, err := authStore.Load()
	if err != nil {
		if errors.Is(err, auth.ErrCorruptSession) {
			_ = authStore.Clear()
		}
		return
	}
	if !ok {
		return
	}

	if s.YT != nil {
		if err := s.YT.SetAuthSession(saved.CookieHeader, saved.DataSyncID, saved.DelegatedSessionID, saved.AuthUser); err != nil {
			_ = authStore.Clear()
			return
		}
	}

	acct := saved.Account
	if strings.TrimSpace(acct.Name) == "" {
		acct.Name = "YouTube Music Account"
	}
	if strings.TrimSpace(acct.Source) == "" {
		acct.Source = saved.Source
	}
	s.Account.Set(&acct)

	if s.YT == nil {
		return
	}
	s.SyncPlaylists()
	s.SyncFavorites()
	s.SyncLibrary()

	gen := s.authGen.Load()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	go func() {
		defer cancel()
		info, verifyErr := s.YT.FetchAccountInfo(ctx)
		s.Post(func() {
			if gen != s.authGen.Load() {
				return
			}
			if verifyErr != nil {
				if errors.Is(verifyErr, ytmusic.ErrNotAuthenticated) {
					s.YT.ClearAuthSession()
					_ = authStore.Clear()
					s.ResetHistorySync()
					s.ResetPlaylistSync()
					s.ResetFavoritesSync()
					s.ResetLibrarySync()
					s.Account.Set(nil)
					s.ClearHomeCache()
					s.RefreshCurrent()
					s.Toast("YouTube Music session expired. Please sign in again.")
				}
				return
			}
			updated := info.Account
			updated.Source = saved.Source
			if info.DataSyncID != saved.DataSyncID || info.DelegatedSessionID != saved.DelegatedSessionID {
				_ = s.YT.SetAuthSession(saved.CookieHeader, info.DataSyncID, info.DelegatedSessionID, info.AuthUser)
			}
			refreshed := saved
			refreshed.DataSyncID = info.DataSyncID
			refreshed.DelegatedSessionID = info.DelegatedSessionID
			refreshed.AuthUser = info.AuthUser
			refreshed.Account = updated
			_ = authStore.Save(refreshed)
			s.Account.Set(&updated)
			s.SyncHistory()
		})
	}()
}

// OpenAuthDialog opens the Account / Sign-In dialog and triggers an initial browser scan when signed out.
func (s *Store) OpenAuthDialog() {
	s.AuthErr.Set("")
	s.LockedBrowserProfile.Set(nil)
	s.AuthDialog.Set(true)
	if !s.IsSignedInPeek() && !s.BrowserScanned.Peek() && !s.BrowserScanning.Peek() {
		s.ScanBrowsers()
	}
}

// CloseAuthDialog cancels any pending sign-in flow and dismisses the Account dialog.
func (s *Store) CloseAuthDialog() {
	s.CancelPendingAuth()
	s.LockedBrowserProfile.Set(nil)
	s.AuthDialog.Set(false)
}

// CancelPendingAuth aborts any active WebView login window or browser cookie verification.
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
	s.LockedBrowserProfile.Set(nil)
}

// ScanBrowsers discovers local desktop browser cookie stores via kooky on a background goroutine.
func (s *Store) ScanBrowsers() {
	s.authMu.Lock()
	discover := s.browserDiscoverFn
	s.authMu.Unlock()
	if discover == nil || s.BrowserScanning.Peek() {
		return
	}

	s.BrowserScanning.Set(true)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	go func() {
		defer cancel()
		profiles := discover(ctx)
		s.Post(func() {
			s.BrowserProfiles.Set(profiles)
			s.BrowserScanning.Set(false)
			s.BrowserScanned.Set(true)
		})
	}()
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
				s.completeCookieSignIn(gen, res.CookieHeader, "WebView")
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

// ImportBrowserCookies reads YouTube Music cookies from the chosen desktop browser profile via kooky.
// If CloseBrowserOnImport is enabled, it first closes that browser's background processes.
func (s *Store) ImportBrowserCookies(profile domain.BrowserProfile) {
	s.importBrowserCookies(profile, s.CloseBrowserOnImport.Peek())
}

// ImportBrowserCookiesClosingProcess forcefully closes the browser's background processes
// before retrying cookie import for profile.
func (s *Store) ImportBrowserCookiesClosingProcess(profile domain.BrowserProfile) {
	s.importBrowserCookies(profile, true)
}

func (s *Store) importBrowserCookies(profile domain.BrowserProfile, closeFirst bool) {
	s.authMu.Lock()
	readFn := s.browserReadFn
	closeFn := s.closeBrowserFn
	s.authMu.Unlock()
	if readFn == nil {
		s.AuthErr.Set("Browser cookie import is unavailable.")
		return
	}

	label := profile.Label
	if label == "" {
		label = "browser"
	}
	initialStatus := "Reading cookies from " + label + "…"
	shouldClose := closeFirst && closeFn != nil && auth.CanCloseBrowser(profile.Browser)
	if shouldClose {
		initialStatus = "Closing " + auth.BrowserDisplayName(profile.Browser) + " processes…"
	}
	s.LockedBrowserProfile.Set(nil)
	gen := s.beginAuthOperation(initialStatus)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	s.setAuthCancel(gen, cancel)

	profileCopy := profile
	go func() {
		defer cancel()
		if shouldClose {
			if closeErr := closeFn(ctx, profileCopy.Browser, profileCopy.FilePath); closeErr != nil {
				s.Post(func() {
					if gen != s.authGen.Load() {
						return
					}
					s.AuthErr.Set(closeErr.Error())
					s.AuthBusy.Set(false)
					s.AuthStatus.Set("")
				})
				return
			}
			s.Post(func() {
				if gen == s.authGen.Load() {
					s.AuthStatus.Set("Reading cookies from " + label + "…")
				}
			})
		}

		cookieHeader, sourceLabel, err := readFn(ctx, profileCopy.ID)
		s.Post(func() {
			if gen != s.authGen.Load() {
				return
			}
			if err != nil {
				s.AuthErr.Set(err.Error())
				if auth.CanCloseBrowser(profileCopy.Browser) && auth.IsBrowserLockError(err) {
					p := profileCopy
					s.LockedBrowserProfile.Set(&p)
				}
				s.AuthBusy.Set(false)
				s.AuthStatus.Set("")
				return
			}
			if strings.TrimSpace(sourceLabel) == "" {
				sourceLabel = label
			}
			s.completeCookieSignIn(gen, cookieHeader, sourceLabel)
		})
	}()
}

// VerifyCurrentSession refreshes the signed-in account metadata from YouTube Music.
func (s *Store) VerifyCurrentSession() {
	if s.YT == nil || !s.IsSignedInPeek() {
		return
	}
	gen := s.beginAuthOperation("Refreshing account session…")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	s.setAuthCancel(gen, cancel)

	s.authMu.Lock()
	authStore := s.AuthStore
	s.authMu.Unlock()

	go func() {
		defer cancel()
		info, err := s.YT.FetchAccountInfo(ctx)
		s.Post(func() {
			if gen != s.authGen.Load() {
				return
			}
			s.AuthBusy.Set(false)
			s.AuthStatus.Set("")
			if err != nil {
				if errors.Is(err, ytmusic.ErrNotAuthenticated) {
					s.SignOut()
					s.Toast("YouTube Music session expired. Please sign in again.")
					return
				}
				s.AuthErr.Set("Could not refresh session. Check your connection and try again.")
				return
			}
			curAcct := s.Account.Peek()
			source := ""
			if curAcct != nil {
				source = curAcct.Source
			}
			updated := info.Account
			updated.Source = source
			if authStore != nil {
				if saved, ok, loadErr := authStore.Load(); loadErr == nil && ok {
					saved.DataSyncID = info.DataSyncID
					saved.DelegatedSessionID = info.DelegatedSessionID
					saved.AuthUser = info.AuthUser
					saved.Account = updated
					_ = authStore.Save(saved)
					_ = s.YT.SetAuthSession(saved.CookieHeader, info.DataSyncID, info.DelegatedSessionID, info.AuthUser)
				}
			}
			s.Account.Set(&updated)
			s.SyncPlaylists()
			s.SyncFavorites()
			s.SyncLibrary()
			s.Toast("Account refreshed")
		})
	}()
}

// SignOut clears the active YouTube Music session, deletes encrypted cookies, and refreshes Home.
func (s *Store) SignOut() {
	s.CancelPendingAuth()
	s.ResetHistorySync()
	s.ResetPlaylistSync()
	s.ResetFavoritesSync()
	s.ResetLibrarySync()
	if s.YT != nil {
		s.YT.ClearAuthSession()
	}
	s.authMu.Lock()
	authStore := s.AuthStore
	s.authMu.Unlock()
	if authStore != nil {
		_ = authStore.Clear()
	}
	s.Account.Set(nil)
	s.AuthErr.Set("")
	s.AuthStatus.Set("")
	s.LockedBrowserProfile.Set(nil)
	s.ClearHomeCache()
	s.RefreshCurrent()
	s.Toast("Signed out")
}

func (s *Store) completeCookieSignIn(gen uint64, cookieHeader, source string) {
	if gen != s.authGen.Load() {
		return
	}
	s.AuthStatus.Set("Verifying YouTube Music session…")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	s.setAuthCancel(gen, cancel)

	s.authMu.Lock()
	authStore := s.AuthStore
	s.authMu.Unlock()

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
		if authStore != nil {
			saveData := auth.SessionData{
				CookieHeader:       cookieHeader,
				DataSyncID:         info.DataSyncID,
				DelegatedSessionID: info.DelegatedSessionID,
				AuthUser:           info.AuthUser,
				Source:             source,
				Account:            info.Account,
			}
			if err := authStore.Save(saveData); err != nil {
				s.Post(func() {
					if gen != s.authGen.Load() {
						return
					}
					s.AuthErr.Set("Could not save cookies securely: " + err.Error())
					s.AuthBusy.Set(false)
					s.AuthStatus.Set("")
				})
				return
			}
		}
		if s.YT != nil {
			if err := s.YT.SetAuthSession(cookieHeader, info.DataSyncID, info.DelegatedSessionID, info.AuthUser); err != nil {
				s.Post(func() {
					if gen != s.authGen.Load() {
						return
					}
					s.AuthErr.Set("Could not activate session: " + err.Error())
					s.AuthBusy.Set(false)
					s.AuthStatus.Set("")
				})
				return
			}
		}

		acct := info.Account
		s.Post(func() {
			if gen != s.authGen.Load() {
				return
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
