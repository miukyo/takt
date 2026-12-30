package auth

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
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

func TestNormalizeAndResolveDataSyncIDAndStripAccountsCookies(t *testing.T) {
	tests := []struct {
		raw  string
		want string
	}{
		{"SYNC_PERSONAL||SESSION_A", "SESSION_A"},
		{"SYNC_PERSONAL||", "SYNC_PERSONAL"},
		{"PLAIN", "PLAIN"},
		{"", ""},
		{"  SYNC_BRAND ||  SESSION_B  ", "SESSION_B"},
	}
	for _, tt := range tests {
		if got := NormalizeDataSyncID(tt.raw); got != tt.want {
			t.Errorf("NormalizeDataSyncID(%q) = %q, want %q", tt.raw, got, tt.want)
		}
	}
	if got := ResolveDataSyncID("113355", "SYNC_BRAND||SESSION_B"); got != "113355" {
		t.Fatalf("ResolveDataSyncID with pageID = %q, want 113355", got)
	}
	if got := ResolveDataSyncID("", "SYNC_BRAND||SESSION_B"); got != "SESSION_B" {
		t.Fatalf("ResolveDataSyncID without pageID = %q, want SESSION_B", got)
	}

	stripped := StripAccountsHostCookies("SAPISID=sap; LSID=secret-lsid; SID=sid; osid=secret-osid; PREF=hl=en")
	if stripped != "SAPISID=sap; SID=sid; PREF=hl=en" {
		t.Fatalf("StripAccountsHostCookies() = %q, want SAPISID=sap; SID=sid; PREF=hl=en", stripped)
	}

	now := time.Unix(1_700_000_000, 0)
	header, ok := BuildYouTubeCookieHeader([]Cookie{
		{Name: "SAPISID", Value: "sap", Domain: ".youtube.com", Expires: now.Add(time.Hour)},
		{Name: "SID", Value: "sid", Domain: ".youtube.com", Expires: now.Add(time.Hour)},
		{Name: "LSID", Value: "lsid", Domain: "accounts.youtube.com", Expires: now.Add(time.Hour)},
		{Name: "OSID", Value: "osid", Domain: "accounts.youtube.com", Expires: now.Add(time.Hour)},
	}, now)
	if !ok || strings.Contains(header, "LSID") || strings.Contains(header, "OSID") {
		t.Fatalf("BuildYouTubeCookieHeader must exclude accounts.youtube.com LSID/OSID, got ok=%v header=%q", ok, header)
	}
}

func TestStoreMultiAccountAndV1Migration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.enc")
	secrets := newMemSecretBackend()

	// Seed a legacy v1 single-session encrypted payload.
	type legacyV1Session struct {
		Version      int                `json:"version"`
		CookieHeader string             `json:"cookieHeader"`
		DataSyncID   string             `json:"dataSyncID,omitempty"`
		AuthUser     string             `json:"authUser,omitempty"`
		Source       string             `json:"source,omitempty"`
		Account      domain.AccountInfo `json:"account"`
		SavedAt      int64              `json:"savedAt"`
	}
	legacyStore := NewEncryptedStore[legacyV1Session](path, secrets, masterKeyName, sessionFileMagic, sessionAAD, "auth", ErrCorruptSession)
	if err := legacyStore.Save(legacyV1Session{
		Version:      1,
		CookieHeader: "SAPISID=sap-a; SID=sid-a",
		DataSyncID:   "sync-a",
		AuthUser:     "0",
		Source:       "WebView",
		Account:      domain.AccountInfo{Name: "Alice", Email: "alice@example.com", Source: "WebView"},
		SavedAt:      1700000000,
	}); err != nil {
		t.Fatalf("seed v1 session: %v", err)
	}

	store := NewStore(path, secrets)
	vault, ok, err := store.LoadVault()
	if err != nil || !ok {
		t.Fatalf("LoadVault() migrated ok=%v err=%v", ok, err)
	}
	if len(vault.Accounts) != 1 || vault.Accounts[0].Account.Name != "Alice" || vault.ActiveID != vault.Accounts[0].ID {
		t.Fatalf("unexpected migrated vault: %+v", vault)
	}
	idA := vault.Accounts[0].ID

	// Upsert a second account without overwriting Alice.
	vault, acctB, err := store.Upsert(SessionData{
		CookieHeader: "SAPISID=sap-b; SID=sid-b",
		DataSyncID:   "sync-b",
		AuthUser:     "1",
		Source:       "WebView",
		Account:      domain.AccountInfo{Name: "Bob", Email: "bob@example.com", Source: "WebView"},
	}, "", true)
	if err != nil {
		t.Fatalf("Upsert(Bob) error: %v", err)
	}
	idB := acctB.ID
	if len(vault.Accounts) != 2 || vault.ActiveID != idB {
		t.Fatalf("expected 2 accounts with Bob active, got %+v", vault)
	}

	// Switch active back to Alice.
	vault, active, found, err := store.SetActive(idA)
	if err != nil || !found || active.ID != idA || vault.ActiveID != idA {
		t.Fatalf("SetActive(Alice) = found:%v active:%+v err:%v", found, active, err)
	}

	// Remove inactive Bob; Alice stays active.
	vault, next, removed, err := store.Remove(idB)
	if err != nil || !removed || next == nil || next.ID != idA || len(vault.Accounts) != 1 {
		t.Fatalf("Remove(Bob) = removed:%v next:%+v vault:%+v err:%v", removed, next, vault, err)
	}

	// Add Bob again, then remove active Alice; Bob is promoted.
	_, _, err = store.Upsert(SessionData{
		CookieHeader: "SAPISID=sap-b; SID=sid-b",
		DataSyncID:   "sync-b",
		Account:      domain.AccountInfo{Name: "Bob", Email: "bob@example.com"},
	}, "", false)
	if err != nil {
		t.Fatalf("re-Upsert(Bob) error: %v", err)
	}
	vault, next, removed, err = store.Remove(idA)
	if err != nil || !removed || next == nil || next.ID != idB || vault.ActiveID != idB {
		t.Fatalf("Remove(Alice) = removed:%v next:%+v vault:%+v err:%v", removed, next, vault, err)
	}

	// Remove final account Bob; file and key are cleared.
	_, next, removed, err = store.Remove(idB)
	if err != nil || !removed || next != nil {
		t.Fatalf("Remove(last) = removed:%v next:%+v err:%v", removed, next, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected session file removed after removing last account, err=%v", err)
	}
	if _, err := secrets.Get(masterKeyName); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected master key deleted after removing last account, err=%v", err)
	}
}
