package updater

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"takt/internal/domain"
	"takt/modules/androidupdater"
)

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

type fakeInstaller struct {
	mu sync.Mutex

	info               androidupdater.DeviceInfo
	canInstall         bool
	settingsErr        error
	verifyErr          error
	installErr         error
	resumeFn           func(bool)
	openSettingsCalls  int
	verifyCalls        []string
	installCalls       []installCall
	resumeCloseCalls   int
}

type installCall struct {
	path   string
	bypass bool
}

func newFakeInstaller(cacheDir string, abis []string, canInstall bool) *fakeInstaller {
	return &fakeInstaller{
		info: androidupdater.DeviceInfo{
			PackageName:   "com.takt.app",
			VersionName:   "0.1.5",
			VersionCode:   105,
			SDKInt:        33,
			SupportedABIs: abis,
			CacheDir:      cacheDir,
		},
		canInstall: canInstall,
	}
}

func (f *fakeInstaller) DeviceInfo() androidupdater.DeviceInfo {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.info
}

func (f *fakeInstaller) CanRequestPackageInstalls() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.canInstall
}

func (f *fakeInstaller) OpenInstallPermissionSettings() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.openSettingsCalls++
	return f.settingsErr
}

func (f *fakeInstaller) WatchAppResume(onResume func(bool)) io.Closer {
	f.mu.Lock()
	f.resumeFn = onResume
	f.mu.Unlock()
	return closeFunc(func() {
		f.mu.Lock()
		f.resumeCloseCalls++
		f.resumeFn = nil
		f.mu.Unlock()
	})
}

func (f *fakeInstaller) triggerResume(canInstall bool) {
	f.mu.Lock()
	f.canInstall = canInstall
	fn := f.resumeFn
	f.mu.Unlock()
	if fn != nil {
		fn(canInstall)
	}
}

func (f *fakeInstaller) VerifyAPKPackage(path string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.verifyCalls = append(f.verifyCalls, path)
	return f.verifyErr
}

func (f *fakeInstaller) InstallAPK(path string, bypassPermissionCheck bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.installCalls = append(f.installCalls, installCall{path: path, bypass: bypassPermissionCheck})
	if !bypassPermissionCheck && !f.canInstall {
		return androidupdater.ErrPermissionRequired
	}
	return f.installErr
}

type closeFunc func()

func (f closeFunc) Close() error { f(); return nil }

func TestSelectAPKAsset(t *testing.T) {
	assets := []ReleaseAsset{
		{Name: "takt-0.2.0.apk", BrowserDownloadURL: "https://x/universal", State: "uploaded", Size: 100},
		{Name: "takt-0.2.0_arm64-v8a.apk", BrowserDownloadURL: "https://x/arm64", State: "uploaded", Size: 70},
		{Name: "takt-0.2.0_armeabi-v7a.apk", BrowserDownloadURL: "https://x/arm", State: "uploaded", Size: 60},
		{Name: "takt-0.2.0-x86_64.apk", BrowserDownloadURL: "https://x/x64", State: "uploaded", Size: 80},
		{Name: "TaktTV-0.2.0_arm64-v8a.apk", BrowserDownloadURL: "https://x/tv", State: "uploaded", Size: 90},
		{Name: "takt-0.2.0-draft_arm64-v8a.apk", BrowserDownloadURL: "https://x/draft", State: "starter", Size: 75},
	}

	got := SelectAPKAsset(assets, []string{"arm64-v8a", "armeabi-v7a"})
	if got == nil || got.Name != "takt-0.2.0_arm64-v8a.apk" {
		t.Fatalf("got %+v, want takt-0.2.0_arm64-v8a.apk", got)
	}

	// Alias match (arm64-v8a device picks -arm64 split).
	got = SelectAPKAsset([]ReleaseAsset{
		{Name: "takt-0.2.0-arm64.apk", BrowserDownloadURL: "https://x/a64", State: "uploaded"},
		{Name: "takt-0.2.0.apk", BrowserDownloadURL: "https://x/uni", State: "uploaded"},
	}, []string{"arm64-v8a"})
	if got == nil || got.Name != "takt-0.2.0-arm64.apk" {
		t.Fatalf("alias match got %+v, want takt-0.2.0-arm64.apk", got)
	}

	// Universal fallback when no ABI matches.
	got = SelectAPKAsset(assets, []string{"mips64"})
	if got == nil || got.Name != "takt-0.2.0.apk" {
		t.Fatalf("universal fallback got %+v, want takt-0.2.0.apk", got)
	}

	// Never pick an APK built exclusively for a different ABI.
	got = SelectAPKAsset([]ReleaseAsset{
		{Name: "takt-0.2.0-x86_64.apk", BrowserDownloadURL: "https://x/x64", State: "uploaded"},
		{Name: "TaktTV-0.2.0.apk", BrowserDownloadURL: "https://x/tv", State: "uploaded"},
	}, []string{"arm64-v8a"})
	if got != nil {
		t.Fatalf("expected nil for mismatched ABI and TV-only assets, got %+v", got)
	}
}

func TestIsNewerVersion(t *testing.T) {
	cases := []struct {
		latest, current string
		want            bool
	}{
		{"0.1.10", "0.1.9", true},
		{"0.1.5", "0.1.5", false},
		{"0.1.4", "0.1.5", false},
		{"1.0.0", "1.0.0-beta.1", true},
		{"1.0.0-beta.2", "1.0.0-beta.1", true},
		{"v0.2.0", "0.1.5", true},
	}
	for _, tc := range cases {
		if got := IsNewerVersion(tc.latest, tc.current); got != tc.want {
			t.Errorf("IsNewerVersion(%q, %q) = %v, want %v", tc.latest, tc.current, got, tc.want)
		}
	}
}

func TestParseAndResolveExpectedSHA256(t *testing.T) {
	validA := strings.Repeat("a", 64)
	validB := strings.Repeat("b", 64)
	sumsData := []byte(strings.ToUpper(validA) + "  takt-0.2.0.apk\r\n" + validB + " *Takt.Setup.0.2.0.exe\n")
	sums := ParseSHA256SUMS(sumsData)
	if got := LookupChecksum(sums, "takt-0.2.0.apk"); got != validA {
		t.Fatalf("LookupChecksum exact = %q, want %q", got, validA)
	}
	if got := LookupChecksum(sums, "Takt Setup 0.2.0.exe"); got != validB {
		t.Fatalf("LookupChecksum space-to-dot = %q, want %q", got, validB)
	}

	var srvBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, srvBody)
	}))
	defer srv.Close()

	asset := &ReleaseAsset{Name: "takt-0.2.0.apk", State: "uploaded", Digest: "sha256:" + validA}
	rel := &GitHubRelease{
		Assets: []ReleaseAsset{
			*asset,
			{Name: "SHA256SUMS", BrowserDownloadURL: srv.URL + "/SHA256SUMS", State: "uploaded"},
		},
	}

	// Both agree.
	srvBody = validA + "  takt-0.2.0.apk\n"
	got, src, err := ResolveExpectedSHA256(context.Background(), srv.Client(), "test", rel, asset)
	if err != nil || got != validA || src != "SHA256SUMS + GitHub" {
		t.Fatalf("agree: got (%q, %q, %v)", got, src, err)
	}

	// Both present and disagree.
	srvBody = validB + "  takt-0.2.0.apk\n"
	if _, _, err := ResolveExpectedSHA256(context.Background(), srv.Client(), "test", rel, asset); err == nil {
		t.Fatal("expected mismatch error when SHA256SUMS and GitHub digest differ")
	}

	// Only SHA256SUMS.
	assetNoDigest := &ReleaseAsset{Name: "takt-0.2.0.apk", State: "uploaded"}
	srvBody = validB + "  takt-0.2.0.apk\n"
	got, src, err = ResolveExpectedSHA256(context.Background(), srv.Client(), "test", rel, assetNoDigest)
	if err != nil || got != validB || src != "SHA256SUMS" {
		t.Fatalf("sums only: got (%q, %q, %v)", got, src, err)
	}

	// Only GitHub digest.
	relNoSums := &GitHubRelease{Assets: []ReleaseAsset{*asset}}
	got, src, err = ResolveExpectedSHA256(context.Background(), srv.Client(), "test", relNoSums, asset)
	if err != nil || got != validA || src != "GitHub digest" {
		t.Fatalf("digest only: got (%q, %q, %v)", got, src, err)
	}
}

func TestDownloadAPKResumeAndVerification(t *testing.T) {
	payload := make([]byte, 220_000)
	for i := range payload {
		payload[i] = byte(i % 251)
	}
	wantSHA := sha256Hex(payload)

	var (
		mu            sync.Mutex
		ranges        []string
		encodings     []string
		supportsRange = true
		mode          = "normal"
		attemptCount  int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ranges = append(ranges, r.Header.Get("Range"))
		encodings = append(encodings, r.Header.Get("Accept-Encoding"))
		curMode := mode
		canRange := supportsRange
		attemptCount++
		curAttempt := attemptCount
		mu.Unlock()

		switch curMode {
		case "drop_once":
			if curAttempt == 1 {
				w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(payload[:80_000])
				hj, ok := w.(http.Hijacker)
				if ok {
					conn, _, _ := hj.Hijack()
					_ = conn.Close()
				}
				return
			}
		case "bad_range":
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(payload)-1, len(payload)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payload)
			return
		case "transient_once":
			if curAttempt == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		case "fatal_404":
			w.WriteHeader(http.StatusNotFound)
			return
		case "stall":
			<-r.Context().Done()
			return
		}

		rng := r.Header.Get("Range")
		if canRange && strings.HasPrefix(rng, "bytes=") {
			startStr := strings.TrimSuffix(strings.TrimPrefix(rng, "bytes="), "-")
			start, _ := strconv.Atoi(startStr)
			if start >= len(payload) {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", len(payload)))
				w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
				return
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(payload)-1, len(payload)))
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)-start))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payload[start:])
			return
		}

		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	// 1. Fresh download + Accept-Encoding: identity.
	dir := t.TempDir()
	path, gotSHA, err := DownloadAPK(context.Background(), srv.Client(), DownloadOptions{
		URL:            srv.URL + "/takt.apk",
		Version:        "0.2.0",
		CacheDir:       dir,
		ExpectedSize:   int64(len(payload)),
		ExpectedSHA256: wantSHA,
		RetryBaseDelay: 5 * time.Millisecond,
	})
	if err != nil || gotSHA != wantSHA {
		t.Fatalf("fresh download failed: sha=%q err=%v", gotSHA, err)
	}
	if b, _ := os.ReadFile(path); !bytes.Equal(b, payload) {
		t.Fatal("fresh download payload mismatch")
	}
	if encodings[0] != "identity" {
		t.Fatalf("Accept-Encoding = %q, want identity", encodings[0])
	}

	// 2. Partial resume (206) and verified SHA matches whole file.
	dir2 := t.TempDir()
	partial := filepath.Join(dir2, "takt-0.2.0.apk.part")
	_ = os.WriteFile(partial, payload[:100_000], 0o644)
	ranges = nil
	_, gotSHA, err = DownloadAPK(context.Background(), srv.Client(), DownloadOptions{
		URL:            srv.URL + "/takt.apk",
		Version:        "0.2.0",
		CacheDir:       dir2,
		ExpectedSize:   int64(len(payload)),
		ExpectedSHA256: wantSHA,
		RetryBaseDelay: 5 * time.Millisecond,
	})
	if err != nil || gotSHA != wantSHA || len(ranges) != 1 || ranges[0] != "bytes=100000-" {
		t.Fatalf("resume failed: ranges=%q sha=%q err=%v", ranges, gotSHA, err)
	}

	// 3. Server ignoring Range (200) restarts cleanly.
	supportsRange = false
	dir3 := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir3, "takt-0.2.0.apk.part"), bytes.Repeat([]byte{9}, 50_000), 0o644)
	p3, _, err := DownloadAPK(context.Background(), srv.Client(), DownloadOptions{
		URL:            srv.URL + "/takt.apk",
		Version:        "0.2.0",
		CacheDir:       dir3,
		ExpectedSize:   int64(len(payload)),
		ExpectedSHA256: wantSHA,
		RetryBaseDelay: 5 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("ignore Range failed: %v", err)
	}
	if b, _ := os.ReadFile(p3); !bytes.Equal(b, payload) {
		t.Fatal("ignore Range payload mismatch")
	}
	supportsRange = true

	// 4. Already complete partial (416).
	dir4 := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir4, "takt-0.2.0.apk.part"), payload, 0o644)
	if _, _, err := DownloadAPK(context.Background(), srv.Client(), DownloadOptions{
		URL:            srv.URL + "/takt.apk",
		Version:        "0.2.0",
		CacheDir:       dir4,
		ExpectedSize:   int64(len(payload)),
		ExpectedSHA256: wantSHA,
		RetryBaseDelay: 5 * time.Millisecond,
	}); err != nil {
		t.Fatalf("416 complete failed: %v", err)
	}

	// 5. Disconnect mid-body resumes and succeeds.
	dir5 := t.TempDir()
	mu.Lock()
	mode = "drop_once"
	attemptCount = 0
	ranges = nil
	mu.Unlock()
	if _, _, err := DownloadAPK(context.Background(), srv.Client(), DownloadOptions{
		URL:            srv.URL + "/takt.apk",
		Version:        "0.2.0",
		CacheDir:       dir5,
		ExpectedSize:   int64(len(payload)),
		ExpectedSHA256: wantSHA,
		MaxRetries:     3,
		RetryBaseDelay: 5 * time.Millisecond,
	}); err != nil {
		t.Fatalf("drop_once failed: %v", err)
	}
	if len(ranges) < 2 || !strings.HasPrefix(ranges[1], "bytes=") {
		t.Fatalf("expected Range retry after disconnect, got %q", ranges)
	}

	// 6. Mismatched Content-Range discards partial and fails after retries.
	dir6 := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir6, "takt-0.2.0.apk.part"), payload[:10_000], 0o644)
	mu.Lock()
	mode = "bad_range"
	mu.Unlock()
	if _, _, err := DownloadAPK(context.Background(), srv.Client(), DownloadOptions{
		URL:            srv.URL + "/takt.apk",
		Version:        "0.2.0",
		CacheDir:       dir6,
		ExpectedSize:   int64(len(payload)),
		ExpectedSHA256: wantSHA,
		MaxRetries:     0,
		RetryBaseDelay: 5 * time.Millisecond,
	}); err == nil {
		t.Fatal("expected error for mismatched Content-Range")
	}
	if _, statErr := os.Stat(filepath.Join(dir6, "takt-0.2.0.apk.part")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("expected partial file to be removed on bad Content-Range")
	}

	// 7. Transient 503 retries and succeeds.
	dir7 := t.TempDir()
	mu.Lock()
	mode = "transient_once"
	attemptCount = 0
	mu.Unlock()
	if _, _, err := DownloadAPK(context.Background(), srv.Client(), DownloadOptions{
		URL:            srv.URL + "/takt.apk",
		Version:        "0.2.0",
		CacheDir:       dir7,
		ExpectedSize:   int64(len(payload)),
		ExpectedSHA256: wantSHA,
		MaxRetries:     2,
		RetryBaseDelay: 5 * time.Millisecond,
	}); err != nil {
		t.Fatalf("transient_once failed: %v", err)
	}

	// 8. Fatal 404 fails immediately without retries.
	dir8 := t.TempDir()
	mu.Lock()
	mode = "fatal_404"
	attemptCount = 0
	mu.Unlock()
	if _, _, err := DownloadAPK(context.Background(), srv.Client(), DownloadOptions{
		URL:            srv.URL + "/takt.apk",
		Version:        "0.2.0",
		CacheDir:       dir8,
		ExpectedSize:   int64(len(payload)),
		ExpectedSHA256: wantSHA,
		MaxRetries:     3,
		RetryBaseDelay: 5 * time.Millisecond,
	}); err == nil {
		t.Fatal("expected 404 failure")
	}
	if attemptCount != 1 {
		t.Fatalf("404 retried %d times, want 1", attemptCount)
	}

	// 9. Cancel while stalled returns context.Canceled promptly.
	dir9 := t.TempDir()
	mu.Lock()
	mode = "stall"
	mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	if _, _, err := DownloadAPK(ctx, srv.Client(), DownloadOptions{
		URL:            srv.URL + "/takt.apk",
		Version:        "0.2.0",
		CacheDir:       dir9,
		MaxRetries:     2,
		RetryBaseDelay: 5 * time.Millisecond,
	}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("stall cancel err = %v, want DeadlineExceeded", err)
	}

	// 10. SHA mismatch & package mismatch delete .part immediately.
	dir10 := t.TempDir()
	mu.Lock()
	mode = "normal"
	mu.Unlock()
	if _, _, err := DownloadAPK(context.Background(), srv.Client(), DownloadOptions{
		URL:            srv.URL + "/takt.apk",
		Version:        "0.2.0",
		CacheDir:       dir10,
		ExpectedSize:   int64(len(payload)),
		ExpectedSHA256: strings.Repeat("f", 64),
		RetryBaseDelay: 5 * time.Millisecond,
	}); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("expected SHA-256 mismatch error, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir10, "takt-0.2.0.apk.part")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("expected .part to be deleted on SHA mismatch")
	}

	dir11 := t.TempDir()
	if _, _, err := DownloadAPK(context.Background(), srv.Client(), DownloadOptions{
		URL:            srv.URL + "/takt.apk",
		Version:        "0.2.0",
		CacheDir:       dir11,
		ExpectedSize:   int64(len(payload)),
		ExpectedSHA256: wantSHA,
		VerifyPackage:  func(string) error { return androidupdater.ErrPackageMismatch },
		RetryBaseDelay: 5 * time.Millisecond,
	}); !errors.Is(err, androidupdater.ErrPackageMismatch) {
		t.Fatalf("expected ErrPackageMismatch, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir11, "takt-0.2.0.apk.part")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("expected .part to be deleted on package mismatch")
	}
}

func TestServicePermissionFlowAndSettingsFallback(t *testing.T) {
	apkBytes := []byte("fake-apk-contents-for-testing-updater-flow")
	apkSHA := sha256Hex(apkBytes)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/miukyo/takt/releases/latest":
			rel := GitHubRelease{
				TagName: "v0.2.0",
				HTMLURL: srv.URL + "/release/v0.2.0",
				Body:    "## What's new\n- Faster playback",
				Assets: []ReleaseAsset{
					{
						Name:               "takt-0.2.0_arm64-v8a.apk",
						BrowserDownloadURL: srv.URL + "/download/takt-0.2.0_arm64-v8a.apk",
						State:              "uploaded",
						Digest:             "sha256:" + apkSHA,
						Size:               int64(len(apkBytes)),
					},
					{
						Name:               "SHA256SUMS",
						BrowserDownloadURL: srv.URL + "/download/SHA256SUMS",
						State:              "uploaded",
					},
				},
			}
			_ = json.NewEncoder(w).Encode(rel)
		case "/download/SHA256SUMS":
			_, _ = fmt.Fprintf(w, "%s  takt-0.2.0_arm64-v8a.apk\n", apkSHA)
		case "/download/takt-0.2.0_arm64-v8a.apk":
			w.Header().Set("Content-Length", strconv.Itoa(len(apkBytes)))
			_, _ = w.Write(apkBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cacheDir := t.TempDir()
	fake := newFakeInstaller(cacheDir, []string{"arm64-v8a"}, false)

	stateCh := make(chan domain.UpdateState, 32)
	svc := NewService(fake, Config{
		APIBaseURL:     srv.URL,
		HTTPClient:     srv.Client(),
		RetryBaseDelay: 5 * time.Millisecond,
	}, func(st domain.UpdateState) {
		stateCh <- st
	})
	defer svc.Close()

	waitPhase := func(want domain.UpdatePhase) domain.UpdateState {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for {
			select {
			case st := <-stateCh:
				if st.Phase == want {
					return st
				}
			case <-deadline:
				t.Fatalf("timed out waiting for phase %q (current=%+v)", want, svc.State())
			}
		}
	}

	st, err := svc.Check(context.Background(), true)
	if err != nil || st.Phase != domain.UpdateAvailable || st.Release == nil {
		t.Fatalf("Check failed: st=%+v err=%v", st, err)
	}
	if st.Release.SHASource != "SHA256SUMS + GitHub" {
		t.Fatalf("SHASource = %q, want SHA256SUMS + GitHub", st.Release.SHASource)
	}

	svc.StartDownload()
	permState := waitPhase(domain.UpdatePermissionRequired)
	if permState.VerifiedSHA256 != apkSHA || permState.CanInstallPackages {
		t.Fatalf("unexpected permission state: %+v", permState)
	}

	// Open settings -> user backs out without granting.
	if err := svc.RequestInstallPermission(); err != nil {
		t.Fatalf("RequestInstallPermission: %v", err)
	}
	if fake.openSettingsCalls != 1 {
		t.Fatalf("openSettingsCalls = %d, want 1", fake.openSettingsCalls)
	}
	fake.triggerResume(false)
	denied := svc.State()
	if !denied.PermissionDeniedHint || denied.Phase != domain.UpdatePermissionRequired || denied.AwaitingPermission {
		t.Fatalf("expected denied hint after resume(false), got %+v", denied)
	}

	// User opens settings again and grants permission -> auto-install triggers on resume.
	if err := svc.RequestInstallPermission(); err != nil {
		t.Fatalf("RequestInstallPermission 2: %v", err)
	}
	fake.triggerResume(true)
	ready := waitPhase(domain.UpdateReady)
	if !ready.CanInstallPackages || ready.PermissionDeniedHint {
		t.Fatalf("expected ready & permitted, got %+v", ready)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		fake.mu.Lock()
		n := len(fake.installCalls)
		fake.mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("expected auto-install after permission granted on resume")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Settings unavailable fallback bypasses permission check directly into installer.
	fakeFallback := newFakeInstaller(t.TempDir(), []string{"arm64-v8a"}, false)
	fakeFallback.settingsErr = androidupdater.ErrSettingsUnavailable
	svc2 := NewService(fakeFallback, Config{
		APIBaseURL:     srv.URL,
		HTTPClient:     srv.Client(),
		RetryBaseDelay: 5 * time.Millisecond,
	}, nil)
	defer svc2.Close()
	if _, err := svc2.Check(context.Background(), true); err != nil {
		t.Fatalf("svc2 Check: %v", err)
	}
	svc2.StartDownload()
	deadline = time.Now().Add(2 * time.Second)
	for svc2.State().Phase != domain.UpdatePermissionRequired {
		if time.Now().After(deadline) {
			t.Fatalf("svc2 timed out waiting for UpdatePermissionRequired, got %+v", svc2.State())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := svc2.RequestInstallPermission(); err != nil {
		t.Fatalf("svc2 fallback RequestInstallPermission: %v", err)
	}
	fakeFallback.mu.Lock()
	defer fakeFallback.mu.Unlock()
	if len(fakeFallback.installCalls) != 1 || !fakeFallback.installCalls[0].bypass {
		t.Fatalf("expected bypass install fallback, got %+v", fakeFallback.installCalls)
	}
}
