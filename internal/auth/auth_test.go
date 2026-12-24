package auth

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"takt/internal/domain"
)

type memSecretBackend struct {
	items map[string][]byte
}

func newMemSecretBackend() *memSecretBackend {
	return &memSecretBackend{items: make(map[string][]byte)}
}

func (m *memSecretBackend) Get(key string) ([]byte, error) {
	v, ok := m.items[key]
	if !ok {
		return nil, ErrNotFound
	}
	return bytes.Clone(v), nil
}

func (m *memSecretBackend) Set(key string, value []byte) error {
	m.items[key] = bytes.Clone(value)
	return nil
}

func (m *memSecretBackend) Delete(key string) error {
	delete(m.items, key)
	return nil
}

func TestStoreSaveLoadClearAndTamperRejection(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.enc")
	secrets := newMemSecretBackend()
	store := NewStore(path, secrets)

	// Missing file returns (zero, false, nil).
	if _, ok, err := store.Load(); err != nil || ok {
		t.Fatalf("empty Load() = ok:%v err:%v, want false, nil", ok, err)
	}

	const rawCookie = "SAPISID=secret-sapisid-value; SID=secret-sid-value"
	want := SessionData{
		CookieHeader:       rawCookie,
		DataSyncID:         "1234567890",
		DelegatedSessionID: "page-id-1",
		AuthUser:           "0",
		Source:             "WebView",
		Account: domain.AccountInfo{
			Name:          "Test Listener",
			Email:         "listener@example.com",
			ChannelHandle: "@listener",
			AvatarURL:     "https://lh3.googleusercontent.com/avatar=s160",
			Source:        "WebView",
		},
	}

	if err := store.Save(want); err != nil {
		t.Fatalf("Save() error: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", path, err)
	}
	if bytes.Contains(raw, []byte("secret-sapisid-value")) || bytes.Contains(raw, []byte("secret-sid-value")) {
		t.Fatal("encrypted session file must not contain plaintext cookie values")
	}

	got, ok, err := store.Load()
	if err != nil || !ok {
		t.Fatalf("Load() = ok:%v err:%v, want true, nil", ok, err)
	}
	if got.CookieHeader != rawCookie || got.Account.Name != want.Account.Name || got.DataSyncID != want.DataSyncID || got.DelegatedSessionID != want.DelegatedSessionID {
		t.Fatalf("Load() mismatch: got=%+v want=%+v", got, want)
	}
	if got.Version != sessionVersion || got.SavedAt == 0 {
		t.Fatalf("expected Version=%d and SavedAt!=0, got %+v", sessionVersion, got)
	}

	// Tampering with ciphertext must fail GCM authentication.
	tampered := bytes.Clone(raw)
	tampered[len(tampered)-1] ^= 0xFF
	if err := os.WriteFile(path, tampered, 0o600); err != nil {
		t.Fatalf("write tampered: %v", err)
	}
	if _, ok, err := store.Load(); ok || !errors.Is(err, ErrCorruptSession) {
		t.Fatalf("tampered Load() = ok:%v err:%v, want false, ErrCorruptSession", ok, err)
	}

	// Missing master key falls back cleanly to signed-out.
	_ = os.WriteFile(path, raw, 0o600)
	_ = secrets.Delete(masterKeyName)
	if _, ok, err := store.Load(); err != nil || ok {
		t.Fatalf("Load without key = ok:%v err:%v, want false, nil", ok, err)
	}

	// Re-save and Clear removes both file and key.
	if err := store.Save(want); err != nil {
		t.Fatalf("re-Save() error: %v", err)
	}
	if err := store.Clear(); err != nil {
		t.Fatalf("Clear() error: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected session file removed after Clear, stat err=%v", err)
	}
	if _, err := secrets.Get(masterKeyName); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected master key deleted after Clear, err=%v", err)
	}
}

func TestBuildYouTubeCookieHeader(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	cookies := []Cookie{
		{Name: "SAPISID", Value: "root-sap", Domain: ".youtube.com", Expires: now.Add(time.Hour)},
		{Name: "SAPISID", Value: "music-sap", Domain: "music.youtube.com", Expires: now.Add(time.Hour)},
		{Name: "SID", Value: "sid-ok", Domain: ".youtube.com", Expires: now.Add(2 * time.Hour)},
		{Name: "EXPIRED", Value: "old", Domain: ".youtube.com", Expires: now.Add(-time.Minute)},
		{Name: "GOOGLE_ONLY", Value: "skip", Domain: ".google.com", Expires: now.Add(time.Hour)},
		{Name: "BADCTRL", Value: "x\ny", Domain: ".youtube.com", Expires: now.Add(time.Hour)},
		{Name: "BADSEMI", Value: "a;b", Domain: ".youtube.com", Expires: now.Add(time.Hour)},
		{Name: "BAD=NAME", Value: "v", Domain: ".youtube.com", Expires: now.Add(time.Hour)},
		{Name: "PREF", Value: "tz=UTC", Domain: ".youtube.com"},
	}

	header, ok := BuildYouTubeCookieHeader(cookies, now)
	if !ok {
		t.Fatalf("expected valid auth cookie header, got %q", header)
	}
	want := "PREF=tz=UTC; SAPISID=music-sap; SID=sid-ok"
	if header != want {
		t.Fatalf("BuildYouTubeCookieHeader() = %q, want %q", header, want)
	}

	// Missing SID/LOGIN_INFO fails HasRequiredAuthCookies.
	if HasRequiredAuthCookies("SAPISID=only-sapisid; PREF=hl=en") {
		t.Fatal("expected SAPISID without session cookie to fail HasRequiredAuthCookies")
	}
	// Missing SAPISID fails HasRequiredAuthCookies.
	if HasRequiredAuthCookies("SID=only-sid; LOGIN_INFO=abc") {
		t.Fatal("expected session cookies without SAPISID to fail HasRequiredAuthCookies")
	}
}

func TestClassifyBrowserCookieError(t *testing.T) {
	v20Err := ClassifyBrowserCookieError("Google Chrome · Default", errors.New("unsupported v20 App-Bound Encryption"))
	if !strings.Contains(strings.ToLower(v20Err.Error()), "app-bound") || !strings.Contains(strings.ToLower(v20Err.Error()), "webview") {
		t.Fatalf("unexpected v20 message: %v", v20Err)
	}

	lockErr := ClassifyBrowserCookieError("Microsoft Edge", errors.New("The process cannot access the file because it is being used by another process"))
	if !strings.Contains(strings.ToLower(lockErr.Error()), "locked") || !strings.Contains(strings.ToLower(lockErr.Error()), "close") {
		t.Fatalf("unexpected lock message: %v", lockErr)
	}

	missingErr := ClassifyBrowserCookieError("Firefox · default", nil)
	if !strings.Contains(strings.ToLower(missingErr.Error()), "no signed-in youtube music session") {
		t.Fatalf("unexpected missing message: %v", missingErr)
	}
}

func TestNormalizeBrowserProfilesDeduplicates(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	candidates := []browserCandidate{
		{
			Browser:          "chrome",
			Profile:          "Person 1",
			FilePath:         `C:\Users\u\AppData\Local\Google\Chrome\User Data\Default\Cookies`,
			IsDefaultProfile: true,
			Size:             500,
			ModTime:          base.Add(time.Hour),
			IsModernNetwork:  false,
		},
		{
			Browser:          "chrome",
			Profile:          "Person 1",
			FilePath:         `C:\Users\u\AppData\Local\Google\Chrome\User Data\Default\Network\Cookies`,
			IsDefaultProfile: true,
			Size:             400,
			ModTime:          base,
			IsModernNetwork:  true,
		},
		{
			Browser:          "chrome",
			Profile:          "Person 1",
			FilePath:         `C:\Users\u\AppData\Local\Google\Chrome\User Data\Profile 2\Network\Cookies`,
			IsDefaultProfile: false,
			Size:             800,
			ModTime:          base.Add(2 * time.Hour),
			IsModernNetwork:  true,
		},
		{
			Browser:          "edge",
			Profile:          "",
			FilePath:         `C:\Users\u\AppData\Local\Microsoft\Windows\WebCache\WebCacheV01.dat`,
			IsDefaultProfile: true,
			Size:             9999,
			ModTime:          base.Add(3 * time.Hour),
		},
		{
			Browser:          "edge",
			Profile:          "Default",
			FilePath:         `C:\Users\u\AppData\Local\Microsoft\Edge\User Data\Default\Network\Cookies`,
			IsDefaultProfile: true,
			Size:             1200,
			ModTime:          base,
			IsModernNetwork:  true,
		},
	}

	got := normalizeBrowserProfiles(candidates)
	if len(got) != 2 {
		t.Fatalf("len(normalizeBrowserProfiles) = %d, want 2 (%+v)", len(got), got)
	}
	if got[0].Browser != "edge" || got[0].Profile != "Default" || !got[0].IsDefaultProfile {
		t.Fatalf("expected default Chromium Edge profile first and legacy WebCache dropped, got %+v", got[0])
	}
	if got[1].Browser != "chrome" || !strings.Contains(got[1].FilePath, `Profile 2\Network\Cookies`) {
		t.Fatalf("expected newest modern chrome profile second, got %+v", got[1])
	}
}

func TestCloseBrowserProcessesWithMockRunner(t *testing.T) {
	var calls [][]string
	waitedPath := ""
	err := closeBrowserProcessesWith(
		context.Background(),
		"windows",
		"chrome",
		`C:\tmp\Cookies`,
		func(_ context.Context, name string, args ...string) ([]byte, error) {
			calls = append(calls, append([]string{name}, args...))
			return []byte(`ERROR: The process "chrome.exe" not found.`), errors.New("exit status 128")
		},
		func(_ context.Context, path string, _ time.Duration) {
			waitedPath = path
		},
	)
	if err != nil {
		t.Fatalf("expected benign taskkill not-found to succeed, got %v", err)
	}
	wantCall := []string{"cmd", "/C", "taskkill", "/F", "/IM", "chrome.exe", "/T"}
	if len(calls) != 1 || !reflect.DeepEqual(calls[0], wantCall) {
		t.Fatalf("calls = %q, want [%q]", calls, wantCall)
	}
	if waitedPath != `C:\tmp\Cookies` {
		t.Fatalf("waitedPath = %q, want %q", waitedPath, `C:\tmp\Cookies`)
	}

	if err := closeBrowserProcessesWith(context.Background(), "windows", "unknown-browser", "", nil, nil); err == nil {
		t.Fatal("expected unsupported browser error")
	}
}
