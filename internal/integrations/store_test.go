package integrations

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"takt/internal/auth"
)

type memSecrets struct {
	data map[string][]byte
}

func newMemSecrets() *memSecrets {
	return &memSecrets{data: make(map[string][]byte)}
}

func (m *memSecrets) Get(key string) ([]byte, error) {
	v, ok := m.data[key]
	if !ok {
		return nil, auth.ErrNotFound
	}
	out := make([]byte, len(v))
	copy(out, v)
	return out, nil
}

func (m *memSecrets) Set(key string, value []byte) error {
	cp := make([]byte, len(value))
	copy(cp, value)
	m.data[key] = cp
	return nil
}

func (m *memSecrets) Delete(key string) error {
	if _, ok := m.data[key]; !ok {
		return auth.ErrNotFound
	}
	delete(m.data, key)
	return nil
}

func TestStoreSaveLoadClearAndTamper(t *testing.T) {
	path := filepath.Join(t.TempDir(), "integrations.enc")
	sec := newMemSecrets()
	st := NewStore(path, sec)

	cfg, ok, err := st.Load()
	if err != nil || ok || cfg.Discord.AppID != DefaultDiscordAppID {
		t.Fatalf("missing Load = (%+v, %v, %v)", cfg, ok, err)
	}

	in := DefaultConfig()
	in.Discord.AppID = "1543679166967193620"
	in.Spotify = SpotifyConfig{Enabled: true, SpDcCookie: "super-secret-spdc", DisplayName: "Ada"}
	in.LastFM = LastFMConfig{Enabled: true, APIKey: "k", APISecret: "s", SessionKey: "sk", Username: "ada"}
	in.ListenBrainz = ListenBrainzConfig{Enabled: true, Token: "lb-tok", Username: "ada"}
	in.Discord.Enabled = true
	if err := st.Save(in); err != nil {
		t.Fatalf("Save: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if bytes.Contains(raw, []byte("super-secret-spdc")) || bytes.Contains(raw, []byte("lb-tok")) {
		t.Fatal("encrypted file leaked plaintext secret")
	}

	got, ok, err := st.Load()
	if err != nil || !ok {
		t.Fatalf("Load = (%v, %v)", ok, err)
	}
	if got.Discord.AppID != DefaultDiscordAppID || DefaultDiscordAppID != "1585599375986401323" {
		t.Fatalf("expected migrated AppID %s, got %q", DefaultDiscordAppID, got.Discord.AppID)
	}
	if got.Spotify.SpDcCookie != "super-secret-spdc" || got.LastFM.SessionKey != "sk" || got.ListenBrainz.Token != "lb-tok" {
		t.Fatalf("Load mismatch: %+v", got)
	}

	// Tampering must return ErrCorruptConfig.
	raw[len(raw)-1] ^= 0xff
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("WriteFile tamper: %v", err)
	}
	if _, _, err := st.Load(); !errors.Is(err, ErrCorruptConfig) {
		t.Fatalf("expected ErrCorruptConfig on tampered file, got %v", err)
	}

	if err := st.Clear(); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if _, ok, err := st.Load(); err != nil || ok {
		t.Fatalf("expected missing after Clear, got (%v, %v)", ok, err)
	}
}
