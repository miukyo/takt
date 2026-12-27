package updater

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"takt/internal/domain"
	"takt/modules/androidupdater"
)

// Service coordinates GitHub release checks, resumable SHA-256-verified APK downloads,
// the Android "Install unknown apps" permission flow, and system installer handoff.
type Service struct {
	inst     PlatformInstaller
	cfg      Config
	abis     []string
	cacheDir string
	onChange func(domain.UpdateState)

	mu             sync.Mutex
	state          domain.UpdateState
	resumeSub      io.Closer
	checkCancel    context.CancelFunc
	downloadCancel context.CancelFunc
	downloadDone   chan struct{}
	closed         bool
}

// NewAndroidService constructs a Service backed by the native Kotlin androidupdater module.
// On non-Android platforms (or if the module is unavailable), it returns nil.
func NewAndroidService(cfg Config, onChange func(domain.UpdateState)) *Service {
	inst, err := androidupdater.NewInstaller()
	if err != nil || inst == nil {
		return nil
	}
	return NewService(inst, cfg, onChange)
}

// NewService constructs a Service backed by inst.
func NewService(inst PlatformInstaller, cfg Config, onChange func(domain.UpdateState)) *Service {
	if inst == nil {
		return nil
	}
	cfg.normalize()
	info := inst.DeviceInfo()
	currentVersion := strings.TrimSpace(cfg.CurrentVersion)
	if currentVersion == "" {
		currentVersion = strings.TrimSpace(info.VersionName)
	}
	cacheDir := strings.TrimSpace(cfg.CacheDir)
	if cacheDir == "" {
		cacheDir = strings.TrimSpace(info.CacheDir)
	}
	s := &Service{
		inst:     inst,
		cfg:      cfg,
		abis:     append([]string(nil), info.SupportedABIs...),
		cacheDir: cacheDir,
		onChange: onChange,
		state: domain.UpdateState{
			Supported:          true,
			Phase:              domain.UpdateIdle,
			CurrentVersion:     currentVersion,
			CanInstallPackages: inst.CanRequestPackageInstalls(),
		},
	}
	s.resumeSub = inst.WatchAppResume(s.handleAppResume)
	return s
}

// State returns a snapshot clone of the current update state.
func (s *Service) State() domain.UpdateState {
	if s == nil {
		return domain.UpdateState{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.Clone()
}

// Close cancels active checks/downloads and unsubscribes from activity resume events.
func (s *Service) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	checkCancel := s.checkCancel
	downloadCancel := s.downloadCancel
	sub := s.resumeSub
	s.checkCancel = nil
	s.downloadCancel = nil
	s.resumeSub = nil
	s.mu.Unlock()

	if checkCancel != nil {
		checkCancel()
	}
	if downloadCancel != nil {
		downloadCancel()
	}
	if sub != nil {
		_ = sub.Close()
	}
}

// CleanCache clears leftover APK files while keeping resumable .part downloads.
// It is a no-op while a download is active or a verified APK awaits installation.
func (s *Service) CleanCache() {
	if s == nil || s.cacheDir == "" {
		return
	}
	s.mu.Lock()
	activeOrReady := s.downloadDone != nil ||
		s.state.Phase == domain.UpdateDownloading ||
		s.state.Phase == domain.UpdateVerifying ||
		s.state.Phase == domain.UpdateReady ||
		s.state.Phase == domain.UpdatePermissionRequired ||
		s.state.Phase == domain.UpdateInstalling
	s.mu.Unlock()
	if activeOrReady {
		return
	}
	CleanCache(s.cacheDir)
}

func (s *Service) userAgent() string {
	ver := s.state.CurrentVersion
	if ver == "" {
		ver = "dev"
	}
	return "Takt/" + ver + " (Android)"
}

func (s *Service) emit(next domain.UpdateState) {
	if s.onChange != nil {
		s.onChange(next)
	}
}

func (s *Service) updateState(fn func(*domain.UpdateState)) domain.UpdateState {
	s.mu.Lock()
	fn(&s.state)
	snap := s.state.Clone()
	s.mu.Unlock()
	s.emit(snap)
	return snap
}

// Check queries GitHub Releases for a newer version than CurrentVersion.
// When manual is false, errors leave the state at UpdateIdle so offline launches stay quiet.
func (s *Service) Check(ctx context.Context, manual bool) (domain.UpdateState, error) {
	if s == nil {
		return domain.UpdateState{}, errors.New("android updater is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	canInstall := s.inst.CanRequestPackageInstalls()

	s.mu.Lock()
	if s.closed {
		snap := s.state.Clone()
		s.mu.Unlock()
		return snap, context.Canceled
	}
	if s.checkCancel != nil {
		s.checkCancel()
	}
	checkCtx, cancel := context.WithCancel(ctx)
	s.checkCancel = cancel
	ua := s.userAgent()
	curVer := s.state.CurrentVersion
	busyDownloading := s.downloadDone != nil
	if !busyDownloading {
		s.state.Phase = domain.UpdateChecking
		s.state.ManualCheck = manual
		s.state.Error = ""
		s.state.CanInstallPackages = canInstall
	}
	checkingSnap := s.state.Clone()
	s.mu.Unlock()
	if !busyDownloading {
		s.emit(checkingSnap)
	}

	defer func() {
		cancel()
		s.mu.Lock()
		if s.checkCancel != nil && checkCtx.Err() != nil {
			s.checkCancel = nil
		}
		s.mu.Unlock()
	}()

	rel, err := FetchLatestRelease(checkCtx, s.cfg.HTTPClient, s.cfg.APIBaseURL, s.cfg.Repo, ua)
	if checkCtx.Err() != nil {
		return s.State(), checkCtx.Err()
	}
	if err != nil {
		snap := s.updateState(func(st *domain.UpdateState) {
			st.ManualCheck = manual
			st.CanInstallPackages = s.inst.CanRequestPackageInstalls()
			if s.downloadDone != nil {
				return
			}
			if errors.Is(err, ErrNoRelease) && !manual {
				st.Phase = domain.UpdateIdle
				st.Error = ""
				return
			}
			if manual {
				st.Phase = domain.UpdateFailed
				st.Error = err.Error()
			} else {
				st.Phase = domain.UpdateIdle
				st.Error = ""
			}
		})
		return snap, err
	}

	version := strings.TrimPrefix(strings.TrimSpace(rel.TagName), s.cfg.TagPrefix)
	if !IsNewerVersion(version, curVer) {
		now := time.Now().Unix()
		snap := s.updateState(func(st *domain.UpdateState) {
			st.ManualCheck = manual
			st.LastCheckedAt = now
			st.CanInstallPackages = s.inst.CanRequestPackageInstalls()
			if s.downloadDone != nil {
				return
			}
			st.Phase = domain.UpdateUpToDate
			st.Release = nil
			st.DownloadedBytes = 0
			st.TotalBytes = 0
			st.Progress = 0
			st.VerifiedSHA256 = ""
			st.LocalAPKPath = ""
			st.PermissionDeniedHint = false
			st.Error = ""
		})
		return snap, nil
	}

	asset := SelectAPKAsset(rel.Assets, s.abis)
	var expectedSHA, shaSource string
	if asset != nil {
		expectedSHA, shaSource, err = ResolveExpectedSHA256(checkCtx, s.cfg.HTTPClient, ua, rel, asset)
		if checkCtx.Err() != nil {
			return s.State(), checkCtx.Err()
		}
		if err != nil {
			snap := s.updateState(func(st *domain.UpdateState) {
				st.ManualCheck = manual
				st.CanInstallPackages = s.inst.CanRequestPackageInstalls()
				if s.downloadDone != nil {
					return
				}
				st.Release = &domain.UpdateRelease{
					Version:    version,
					Tag:        rel.TagName,
					ReleaseURL: rel.HTMLURL,
					Notes:      rel.Body,
					APKName:    asset.Name,
					APKURL:     asset.BrowserDownloadURL,
					APKSize:    asset.Size,
				}
				st.Phase = domain.UpdateFailed
				st.Error = err.Error()
			})
			return snap, err
		}
	}

	updateRel := &domain.UpdateRelease{
		Version:        version,
		Tag:            rel.TagName,
		ReleaseURL:     rel.HTMLURL,
		Notes:          rel.Body,
		ExpectedSHA256: expectedSHA,
		SHASource:      shaSource,
	}
	if asset != nil {
		updateRel.APKName = asset.Name
		updateRel.APKURL = asset.BrowserDownloadURL
		updateRel.APKSize = asset.Size
	}

	now := time.Now().Unix()
	snap := s.updateState(func(st *domain.UpdateState) {
		st.ManualCheck = manual
		st.LastCheckedAt = now
		st.CanInstallPackages = s.inst.CanRequestPackageInstalls()
		sameVersion := st.Release != nil && st.Release.Version == version
		if sameVersion && (s.downloadDone != nil ||
			st.Phase == domain.UpdateReady ||
			st.Phase == domain.UpdatePermissionRequired ||
			st.Phase == domain.UpdateInstalling) {
			st.Release = updateRel
			return
		}
		st.Release = updateRel
		st.Phase = domain.UpdateAvailable
		st.DownloadedBytes = 0
		st.TotalBytes = updateRel.APKSize
		st.Progress = 0
		st.VerifiedSHA256 = ""
		st.LocalAPKPath = ""
		st.PermissionDeniedHint = false
		st.Error = ""
	})
	return snap, nil
}

// StartDownload begins a resumable, SHA-256-verified APK download in a background goroutine.
func (s *Service) StartDownload() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed || s.downloadDone != nil || s.state.Release == nil {
		s.mu.Unlock()
		return
	}
	rel := *s.state.Release
	if rel.APKURL == "" {
		s.state.Phase = domain.UpdateFailed
		s.state.Error = "Release does not contain a compatible Android APK"
		snap := s.state.Clone()
		s.mu.Unlock()
		s.emit(snap)
		return
	}
	if s.cfg.requireSHA256() && rel.ExpectedSHA256 == "" {
		s.state.Phase = domain.UpdateFailed
		s.state.Error = "Release has no SHA-256 checksum to verify"
		snap := s.state.Clone()
		s.mu.Unlock()
		s.emit(snap)
		return
	}
	if s.cacheDir == "" {
		s.state.Phase = domain.UpdateFailed
		s.state.Error = "Update cache directory is unavailable"
		snap := s.state.Clone()
		s.mu.Unlock()
		s.emit(snap)
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.downloadCancel = cancel
	s.downloadDone = done
	ua := s.userAgent()
	s.state.Phase = domain.UpdateDownloading
	s.state.Error = ""
	s.state.VerifiedSHA256 = ""
	s.state.LocalAPKPath = ""
	s.state.PermissionDeniedHint = false
	s.state.DownloadedBytes = 0
	s.state.TotalBytes = rel.APKSize
	s.state.Progress = 0
	startSnap := s.state.Clone()
	s.mu.Unlock()
	s.emit(startSnap)

	go func() {
		defer func() {
			cancel()
			s.mu.Lock()
			if s.downloadDone == done {
				s.downloadDone = nil
				s.downloadCancel = nil
			}
			s.mu.Unlock()
			close(done)
		}()

		finalPath, actualSHA, err := DownloadAPK(ctx, s.cfg.HTTPClient, DownloadOptions{
			URL:            rel.APKURL,
			Version:        rel.Version,
			CacheDir:       s.cacheDir,
			ExpectedSize:   rel.APKSize,
			ExpectedSHA256: rel.ExpectedSHA256,
			UserAgent:      ua,
			MaxRetries:     s.cfg.MaxRetries,
			RetryBaseDelay: s.cfg.RetryBaseDelay,
			OnProgress: func(downloaded, total int64, fraction float32) {
				s.updateState(func(st *domain.UpdateState) {
					if st.Phase != domain.UpdateDownloading {
						return
					}
					st.DownloadedBytes = downloaded
					if total > 0 {
						st.TotalBytes = total
					}
					st.Progress = fraction
				})
			},
			OnVerifying: func() {
				s.updateState(func(st *domain.UpdateState) {
					st.Phase = domain.UpdateVerifying
					st.Progress = 1
				})
			},
			VerifyPackage: s.inst.VerifyAPKPackage,
		})

		if ctx.Err() != nil {
			s.updateState(func(st *domain.UpdateState) {
				if st.Release != nil {
					st.Phase = domain.UpdateAvailable
				} else {
					st.Phase = domain.UpdateIdle
				}
				st.Error = ""
				st.Progress = 0
			})
			return
		}
		if err != nil {
			s.updateState(func(st *domain.UpdateState) {
				st.Phase = domain.UpdateFailed
				st.Error = err.Error()
				st.LocalAPKPath = ""
				st.VerifiedSHA256 = ""
			})
			return
		}

		canInstall := s.inst.CanRequestPackageInstalls()
		s.updateState(func(st *domain.UpdateState) {
			st.LocalAPKPath = finalPath
			st.VerifiedSHA256 = actualSHA
			st.Progress = 1
			st.Error = ""
			st.CanInstallPackages = canInstall
			st.PermissionDeniedHint = false
			if canInstall {
				st.Phase = domain.UpdateReady
			} else {
				st.Phase = domain.UpdatePermissionRequired
			}
		})
	}()
}

// CancelDownload aborts any active download while keeping the .part file for later resume.
func (s *Service) CancelDownload() {
	if s == nil {
		return
	}
	s.mu.Lock()
	cancel := s.downloadCancel
	done := s.downloadDone
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

// RequestInstallPermission checks the current install permission and opens Android's
// "Install unknown apps" settings screen when needed (falling back to the installer
// directly on OEM/TV builds lacking that settings screen).
func (s *Service) RequestInstallPermission() error {
	if s == nil {
		return errors.New("android updater is unavailable")
	}
	canInstall := s.inst.CanRequestPackageInstalls()
	s.mu.Lock()
	localPath := s.state.LocalAPKPath
	s.state.CanInstallPackages = canInstall
	if canInstall && localPath != "" {
		s.state.Phase = domain.UpdateReady
		s.state.AwaitingPermission = false
		s.state.PermissionDeniedHint = false
		snap := s.state.Clone()
		s.mu.Unlock()
		s.emit(snap)
		return s.Install()
	}
	s.mu.Unlock()

	err := s.inst.OpenInstallPermissionSettings()
	if err != nil {
		if errors.Is(err, androidupdater.ErrSettingsUnavailable) && localPath != "" {
			if instErr := s.inst.InstallAPK(localPath, true); instErr != nil {
				s.handleInstallError(localPath, instErr)
				return instErr
			}
			s.updateState(func(st *domain.UpdateState) {
				st.AwaitingPermission = false
				st.PermissionDeniedHint = false
				st.Phase = domain.UpdateReady
				st.Error = ""
			})
			return nil
		}
		s.updateState(func(st *domain.UpdateState) {
			st.Error = err.Error()
		})
		return err
	}

	s.updateState(func(st *domain.UpdateState) {
		st.AwaitingPermission = true
		st.PermissionDeniedHint = false
		st.Error = ""
	})
	return nil
}

func (s *Service) handleAppResume(canInstall bool) {
	if s == nil {
		return
	}
	autoInstall := false
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	prevCanInstall := s.state.CanInstallPackages
	awaiting := s.state.AwaitingPermission
	localPath := s.state.LocalAPKPath
	s.state.CanInstallPackages = canInstall

	changed := prevCanInstall != canInstall
	if awaiting {
		s.state.AwaitingPermission = false
		changed = true
		if canInstall {
			s.state.PermissionDeniedHint = false
			if localPath != "" {
				s.state.Phase = domain.UpdateReady
				s.state.Error = ""
				autoInstall = true
			}
		} else if localPath != "" {
			s.state.Phase = domain.UpdatePermissionRequired
			s.state.PermissionDeniedHint = true
		}
	} else if canInstall && s.state.Phase == domain.UpdatePermissionRequired {
		s.state.Phase = domain.UpdateReady
		s.state.PermissionDeniedHint = false
		changed = true
	}

	var snap domain.UpdateState
	if changed {
		snap = s.state.Clone()
	}
	s.mu.Unlock()

	if changed {
		s.emit(snap)
	}
	if autoInstall {
		go func() {
			_ = s.Install()
		}()
	}
}

// Install hands the verified local APK to the Android system installer.
func (s *Service) Install() error {
	if s == nil {
		return errors.New("android updater is unavailable")
	}
	s.mu.Lock()
	localPath := s.state.LocalAPKPath
	s.mu.Unlock()
	if localPath == "" {
		err := errors.New("no downloaded APK is ready to install")
		s.updateState(func(st *domain.UpdateState) {
			if st.Release != nil {
				st.Phase = domain.UpdateAvailable
			}
			st.Error = err.Error()
		})
		return err
	}

	err := s.inst.InstallAPK(localPath, false)
	if err != nil {
		if errors.Is(err, androidupdater.ErrPermissionRequired) {
			s.updateState(func(st *domain.UpdateState) {
				st.CanInstallPackages = false
				st.Phase = domain.UpdatePermissionRequired
				st.Error = ""
			})
			return s.RequestInstallPermission()
		}
		s.handleInstallError(localPath, err)
		return err
	}

	s.updateState(func(st *domain.UpdateState) {
		st.CanInstallPackages = s.inst.CanRequestPackageInstalls()
		st.Phase = domain.UpdateReady
		st.PermissionDeniedHint = false
		st.Error = ""
	})
	return nil
}

func (s *Service) handleInstallError(localPath string, err error) {
	switch {
	case errors.Is(err, androidupdater.ErrPackageMismatch):
		_ = os.Remove(localPath)
		s.updateState(func(st *domain.UpdateState) {
			st.LocalAPKPath = ""
			st.VerifiedSHA256 = ""
			st.Phase = domain.UpdateFailed
			st.Error = "Downloaded APK does not match Takt's package ID"
		})
	case errors.Is(err, androidupdater.ErrFileMissing):
		s.updateState(func(st *domain.UpdateState) {
			st.LocalAPKPath = ""
			st.VerifiedSHA256 = ""
			if st.Release != nil {
				st.Phase = domain.UpdateAvailable
			} else {
				st.Phase = domain.UpdateIdle
			}
			st.Error = "Downloaded APK is no longer available"
		})
	default:
		s.updateState(func(st *domain.UpdateState) {
			st.Phase = domain.UpdateFailed
			st.Error = err.Error()
		})
	}
}

// ResetDownload clears a failed update state back to UpdateAvailable so the user can retry.
func (s *Service) ResetDownload() {
	if s == nil {
		return
	}
	s.updateState(func(st *domain.UpdateState) {
		if st.Phase == domain.UpdateFailed {
			if st.Release != nil {
				st.Phase = domain.UpdateAvailable
			} else {
				st.Phase = domain.UpdateIdle
			}
			st.Error = ""
			st.Progress = 0
			st.DownloadedBytes = 0
		}
	})
}
