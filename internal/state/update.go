package state

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"takt/internal/domain"
	"takt/internal/updater"
)

const androidUpdateCheckTimeout = 20 * time.Second

// InitAndroidUpdater attaches svc (or constructs the native Android updater service when svc is nil on Android).
func (s *Store) InitAndroidUpdater(svc *updater.Service) {
	if svc == nil && runtime.GOOS == "android" {
		svc = updater.NewAndroidService(updater.Config{
			Repo:           updater.DefaultGitHubRepo,
			CurrentVersion: mygo.App.Version(),
		}, func(next domain.UpdateState) {
			s.Post(func() {
				s.AppUpdate.Set(next)
			})
		})
	}
	if svc == nil {
		return
	}
	s.updaterMu.Lock()
	old := s.androidUpdater
	s.androidUpdater = svc
	s.updaterMu.Unlock()
	if old != nil && old != svc {
		old.Close()
	}
	initState := svc.State()
	s.Post(func() {
		s.AppUpdate.Set(initState)
	})
}

// CloseAndroidUpdater shuts down the active Android updater service.
func (s *Store) CloseAndroidUpdater() {
	s.updaterMu.Lock()
	svc := s.androidUpdater
	s.androidUpdater = nil
	s.updaterMu.Unlock()
	if svc != nil {
		svc.Close()
	}
}

func (s *Store) getAndroidUpdater() *updater.Service {
	s.updaterMu.Lock()
	defer s.updaterMu.Unlock()
	return s.androidUpdater
}

// StartAndroidUpdateCheck removes stale cached APKs (keeping .part files) and runs a quiet launch check.
func (s *Store) StartAndroidUpdateCheck() {
	svc := s.getAndroidUpdater()
	if svc == nil {
		return
	}
	go func() {
		svc.CleanCache()
		s.CheckForAndroidUpdate(false)
	}()
}

// CheckForAndroidUpdate checks GitHub Releases for a newer Android build.
func (s *Store) CheckForAndroidUpdate(manual bool) {
	svc := s.getAndroidUpdater()
	if svc == nil {
		if manual {
			s.Toast("In-app updates are only available on Android.")
		}
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), androidUpdateCheckTimeout)
		defer cancel()
		st, err := svc.Check(ctx, manual)
		if errors.Is(err, context.Canceled) {
			return
		}
		s.Post(func() {
			s.AppUpdate.Set(st)
			if err != nil {
				if manual {
					s.Toast("Update check failed: " + err.Error())
				}
				return
			}
			if st.Release != nil && st.HasActionableUpdate() {
				s.updaterMu.Lock()
				shouldAutoOpen := !s.updateDialogAutoShown
				if !manual && shouldAutoOpen {
					s.updateDialogAutoShown = true
				}
				s.updaterMu.Unlock()
				if manual || shouldAutoOpen {
					s.UpdateDialogOpen.Set(true)
				}
				return
			}
			if manual {
				ver := st.CurrentVersion
				if ver == "" {
					ver = mygo.App.Version()
				}
				if ver != "" {
					s.Toast(fmt.Sprintf("Takt %s is up to date", ver))
				} else {
					s.Toast("Takt is up to date")
				}
			}
		})
	}()
}

// HasAndroidUpdateAvailable reports reactively whether an Android update is available or active.
func (s *Store) HasAndroidUpdateAvailable() bool {
	return s.AppUpdate.Get().HasActionableUpdate()
}

// OpenUpdateDialog opens the in-app update dialog.
func (s *Store) OpenUpdateDialog() {
	s.UpdateDialogOpen.Set(true)
}

// CloseUpdateDialog closes the in-app update dialog without cancelling an active download.
func (s *Store) CloseUpdateDialog() {
	s.UpdateDialogOpen.Set(false)
}

// StartAndroidUpdateDownload begins downloading and verifying the offered Android APK.
func (s *Store) StartAndroidUpdateDownload() {
	svc := s.getAndroidUpdater()
	if svc == nil {
		return
	}
	svc.StartDownload()
}

// CancelAndroidUpdateDownload pauses/cancels the active APK download while preserving .part for resume.
func (s *Store) CancelAndroidUpdateDownload() {
	svc := s.getAndroidUpdater()
	if svc == nil {
		return
	}
	go svc.CancelDownload()
}

// RequestAndroidInstallPermission opens Android's "Install unknown apps" permission screen.
func (s *Store) RequestAndroidInstallPermission() {
	svc := s.getAndroidUpdater()
	if svc == nil {
		return
	}
	go func() {
		if err := svc.RequestInstallPermission(); err != nil {
			s.Post(func() {
				s.Toast("Couldn't open install settings: " + err.Error())
			})
		}
	}()
}

// InstallAndroidUpdate hands the verified APK to the Android system installer.
func (s *Store) InstallAndroidUpdate() {
	svc := s.getAndroidUpdater()
	if svc == nil {
		return
	}
	go func() {
		if err := svc.Install(); err != nil {
			s.Post(func() {
				s.Toast("Couldn't start installer: " + err.Error())
			})
		}
	}()
}

// OpenAndroidUpdateReleasePage resets a failed download state, opens the GitHub release page, and closes the dialog.
func (s *Store) OpenAndroidUpdateReleasePage() {
	releaseURL := ""
	if rel := s.AppUpdate.Peek().Release; rel != nil {
		releaseURL = strings.TrimSpace(rel.ReleaseURL)
	}
	if svc := s.getAndroidUpdater(); svc != nil {
		svc.ResetDownload()
	}
	if releaseURL != "" {
		s.OpenExternalURL(releaseURL)
	}
	s.UpdateDialogOpen.Set(false)
}

// OpenExternalURL opens u in the system browser using the configured external launcher.
func (s *Store) OpenExternalURL(u string) {
	u = strings.TrimSpace(u)
	if u == "" {
		return
	}
	openFn := s.openExternalFn
	if openFn == nil {
		openFn = mygo.Shell.OpenExternal
	}
	if err := openFn(u); err != nil {
		s.Toast("Couldn't open link: " + err.Error())
	}
}
