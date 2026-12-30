package domain

// UpdatePhase identifies the current lifecycle state of the Android in-app updater.
type UpdatePhase string

const (
	UpdateIdle               UpdatePhase = "idle"
	UpdateChecking           UpdatePhase = "checking"
	UpdateUpToDate           UpdatePhase = "up_to_date"
	UpdateAvailable          UpdatePhase = "available"
	UpdateDownloading        UpdatePhase = "downloading"
	UpdateVerifying          UpdatePhase = "verifying"
	UpdatePermissionRequired UpdatePhase = "permission_required"
	UpdateReady              UpdatePhase = "ready"
	UpdateInstalling         UpdatePhase = "installing"
	UpdateFailed             UpdatePhase = "failed"
)

// UpdateRelease holds metadata for a newer GitHub release offered to Android users.
type UpdateRelease struct {
	Version        string
	Tag            string
	ReleaseURL     string
	Notes          string
	APKName        string
	APKURL         string
	APKSize        int64
	ExpectedSHA256 string
	SHASource      string
}

// ShortSHA256 returns a compact preview of ExpectedSHA256 (e.g., "a1b2c3d4…9f0e1d").
func (r UpdateRelease) ShortSHA256() string {
	return formatShortSHA256(r.ExpectedSHA256)
}

func formatShortSHA256(sha string) string {
	if len(sha) < 16 {
		return sha
	}
	return sha[:8] + "…" + sha[len(sha)-6:]
}

// Equal reports whether r matches other field-for-field.
func (r *UpdateRelease) Equal(other *UpdateRelease) bool {
	if r == nil || other == nil {
		return r == other
	}
	return *r == *other
}

// UpdateState captures the reactive state of the Android in-app updater.
type UpdateState struct {
	Supported            bool
	Phase                UpdatePhase
	CurrentVersion       string
	Release              *UpdateRelease
	DownloadedBytes      int64
	TotalBytes           int64
	Progress             float32
	VerifiedSHA256       string
	LocalAPKPath         string
	CanInstallPackages   bool
	AwaitingPermission   bool
	PermissionDeniedHint bool
	Error                string
	ManualCheck          bool
	LastCheckedAt        int64
}

// ShortVerifiedSHA256 returns a compact preview of VerifiedSHA256.
func (s UpdateState) ShortVerifiedSHA256() string {
	return formatShortSHA256(s.VerifiedSHA256)
}

// HasActionableUpdate reports whether a newer release is available or in progress.
func (s UpdateState) HasActionableUpdate() bool {
	if s.Release == nil {
		return false
	}
	switch s.Phase {
	case UpdateAvailable,
		UpdateDownloading,
		UpdateVerifying,
		UpdatePermissionRequired,
		UpdateReady,
		UpdateInstalling,
		UpdateFailed:
		return true
	default:
		return false
	}
}

// Clone returns a copy of s with its Release pointer deep-copied.
func (s UpdateState) Clone() UpdateState {
	if s.Release != nil {
		rel := *s.Release
		s.Release = &rel
	}
	return s
}

// Equal reports whether s matches other, including Release contents.
func (s UpdateState) Equal(other UpdateState) bool {
	return s.Supported == other.Supported &&
		s.Phase == other.Phase &&
		s.CurrentVersion == other.CurrentVersion &&
		s.Release.Equal(other.Release) &&
		s.DownloadedBytes == other.DownloadedBytes &&
		s.TotalBytes == other.TotalBytes &&
		s.Progress == other.Progress &&
		s.VerifiedSHA256 == other.VerifiedSHA256 &&
		s.LocalAPKPath == other.LocalAPKPath &&
		s.CanInstallPackages == other.CanInstallPackages &&
		s.AwaitingPermission == other.AwaitingPermission &&
		s.PermissionDeniedHint == other.PermissionDeniedHint &&
		s.Error == other.Error &&
		s.ManualCheck == other.ManualCheck &&
		s.LastCheckedAt == other.LastCheckedAt
}
