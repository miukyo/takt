// Package androidupdater is a native Android module providing app version/ABI
// inspection, install-unknown-apps permission checks and settings navigation,
// activity-resume callbacks, APK package validation, and FileProvider-backed
// handoff to the system package installer.
package androidupdater

import (
	"io"

	"github.com/egoist/mygo/native"
)

// Errors returned by the Android updater backend.
var (
	ErrPermissionRequired  = native.NewError("permission_required")
	ErrPackageMismatch     = native.NewError("package_mismatch")
	ErrFileMissing         = native.NewError("file_missing")
	ErrSettingsUnavailable = native.NewError("settings_unavailable")
)

// DeviceInfo describes the running Android package, SDK level, supported ABIs,
// and dedicated update cache directory.
type DeviceInfo struct {
	PackageName   string
	VersionName   string
	VersionCode   int64
	SDKInt        int32
	SupportedABIs []string
	CacheDir      string
}

// Installer exposes Android package-install permission and system-installer APIs.
//
//mygo:native
type Installer interface {
	// DeviceInfo returns the running package identity, ABIs, and cache path.
	DeviceInfo() DeviceInfo
	// CanRequestPackageInstalls reports whether this app may launch the package installer.
	CanRequestPackageInstalls() bool
	// OpenInstallPermissionSettings opens Android's per-app "Install unknown apps" switch.
	OpenInstallPermissionSettings() error
	// WatchAppResume invokes onResume whenever an app activity resumes with the current permission state.
	WatchAppResume(onResume func(canInstall bool)) io.Closer
	// VerifyAPKPackage checks that path exists and matches this app's package name.
	VerifyAPKPackage(path string) error
	// InstallAPK shares path through FileProvider and launches the Android package installer.
	InstallAPK(path string, bypassPermissionCheck bool) error
}
