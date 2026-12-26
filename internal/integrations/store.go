package integrations

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"takt/internal/auth"
	"takt/internal/domain"
)

const (
	masterKeyName       = "integrations-master-key-v1"
	masterKeyLen        = 32
	fileMagic           = "TAKTINT1"
	nonceLen            = 12
	configVersion       = 1
	DefaultDiscordAppID = "1585599375986401323"
	DefaultListenBrainz = "https://api.listenbrainz.org"
)

var (
	configAAD = []byte("takt-integrations-v1")

	// ErrCorruptConfig is returned when integrations.enc cannot be authenticated or decoded.
	ErrCorruptConfig = errors.New("integrations: encrypted config is invalid or corrupted")
)

// SpotifyConfig stores encrypted Spotify WebView/cookie credentials.
type SpotifyConfig struct {
	Enabled      bool   `json:"enabled"`
	SpDcCookie   string `json:"spDcCookie,omitempty"`
	CookieHeader string `json:"cookieHeader,omitempty"`
	DisplayName  string `json:"displayName,omitempty"`
	SavedAt      int64  `json:"savedAt,omitempty"`
}

// DiscordConfig configures local Discord Desktop IPC Rich Presence.
type DiscordConfig struct {
	Enabled           bool   `json:"enabled"`
	AppID             string `json:"appId,omitempty"`
	ActivityType      int    `json:"activityType"`
	StatusDisplayType int    `json:"statusDisplayType"`
	ShowWhenPaused    bool   `json:"showWhenPaused"`
	ShowListenButton  bool   `json:"showListenButton"`
}

// LastFMConfig stores user-supplied Last.fm API credentials and session key.
type LastFMConfig struct {
	Enabled    bool   `json:"enabled"`
	APIKey     string `json:"apiKey,omitempty"`
	APISecret  string `json:"apiSecret,omitempty"`
	SessionKey string `json:"sessionKey,omitempty"`
	Username   string `json:"username,omitempty"`
}

// ListenBrainzConfig stores the ListenBrainz user token and server URL.
type ListenBrainzConfig struct {
	Enabled  bool   `json:"enabled"`
	Token    string `json:"token,omitempty"`
	Username string `json:"username,omitempty"`
	BaseURL  string `json:"baseUrl,omitempty"`
}

type LosslessConfig struct {
	Mode    string `json:"mode,omitempty"`
	Enabled bool   `json:"enabled,omitempty"` // legacy migration field
	Session string `json:"session,omitempty"`
	Expires int64  `json:"expires,omitempty"`
}

// Config holds all integration settings persisted inside integrations.enc.
type Config struct {
	Version      int                `json:"version"`
	Spotify      SpotifyConfig      `json:"spotify"`
	Discord      DiscordConfig      `json:"discord"`
	LastFM       LastFMConfig       `json:"lastfm"`
	ListenBrainz ListenBrainzConfig `json:"listenbrainz"`
	Lossless     LosslessConfig     `json:"lossless"`
}

// DefaultConfig returns sensible defaults with all integrations disabled.
func DefaultConfig() Config {
	return Config{
		Version: configVersion,
		Discord: DiscordConfig{
			AppID:             DefaultDiscordAppID,
			ActivityType:      2, // Listening
			StatusDisplayType: 2, // Details (track title)
			ShowWhenPaused:    false,
			ShowListenButton:  true,
		},
		ListenBrainz: ListenBrainzConfig{
			BaseURL: DefaultListenBrainz,
		},
		Lossless: LosslessConfig{
			Mode: domain.LosslessModeManual,
		},
	}
}

func (c Config) normalized() Config {
	c.Version = configVersion
	c.Discord.AppID = DefaultDiscordAppID
	if c.Discord.ActivityType != 0 && c.Discord.ActivityType != 2 && c.Discord.ActivityType != 3 {
		c.Discord.ActivityType = 2
	}
	if c.Discord.StatusDisplayType < 0 || c.Discord.StatusDisplayType > 2 {
		c.Discord.StatusDisplayType = 2
	}
	if c.ListenBrainz.BaseURL == "" {
		c.ListenBrainz.BaseURL = DefaultListenBrainz
	}
	if strings.TrimSpace(c.Lossless.Mode) == "" {
		if c.Lossless.Enabled {
			c.Lossless.Mode = domain.LosslessModeEnable
		} else {
			c.Lossless.Mode = domain.LosslessModeManual
		}
	} else {
		c.Lossless.Mode = domain.NormalizeLosslessMode(c.Lossless.Mode)
	}
	c.Lossless.Enabled = c.Lossless.Mode == domain.LosslessModeEnable
	return c
}

// Store persists integration secrets encrypted with AES-256-GCM using an OS-keystore master key.
type Store struct {
	mu      sync.Mutex
	path    string
	secrets auth.SecretBackend
}

// NewDefaultStore returns a Store backed by os.UserConfigDir()/takt/integrations.enc.
func NewDefaultStore() *Store {
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		dir = "."
	}
	return NewStore(filepath.Join(dir, "takt", "integrations.enc"), auth.DefaultSecretBackend())
}

// NewStore creates a Store with an explicit file path and injectable secret backend.
func NewStore(path string, secrets auth.SecretBackend) *Store {
	return &Store{path: path, secrets: secrets}
}

// Path returns the encrypted config file path.
func (s *Store) Path() string { return s.path }

// Save encrypts cfg with AES-256-GCM and writes it atomically with 0600 permissions.
func (s *Store) Save(cfg Config) error {
	if s == nil {
		return errors.New("integrations: store is nil")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.secrets == nil {
		return errors.New("integrations: secret backend is not configured")
	}
	key, err := s.ensureKeyLocked()
	if err != nil {
		return err
	}
	defer clear(key)

	plaintext, err := json.Marshal(cfg.normalized())
	if err != nil {
		return fmt.Errorf("integrations: encode config: %w", err)
	}
	defer clear(plaintext)

	block, err := aes.NewCipher(key)
	if err != nil {
		return fmt.Errorf("integrations: init cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return fmt.Errorf("integrations: init gcm: %w", err)
	}
	nonce := make([]byte, nonceLen)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return fmt.Errorf("integrations: generate nonce: %w", err)
	}
	out := make([]byte, 0, len(fileMagic)+len(nonce)+len(plaintext)+gcm.Overhead())
	out = append(out, fileMagic...)
	out = append(out, nonce...)
	out = gcm.Seal(out, nonce, plaintext, configAAD)

	if err := auth.WriteAtomicSecure(s.path, out); err != nil {
		return fmt.Errorf("integrations: write config: %w", err)
	}
	return nil
}

// Load decrypts the stored Config, returning (DefaultConfig(), false, nil) when absent.
func (s *Store) Load() (Config, bool, error) {
	if s == nil {
		return DefaultConfig(), false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	raw, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return DefaultConfig(), false, nil
		}
		return DefaultConfig(), false, fmt.Errorf("integrations: read config: %w", err)
	}
	if s.secrets == nil {
		return DefaultConfig(), false, errors.New("integrations: secret backend is not configured")
	}
	key, err := s.secrets.Get(masterKeyName)
	if err != nil {
		if errors.Is(err, auth.ErrNotFound) {
			return DefaultConfig(), false, nil
		}
		return DefaultConfig(), false, fmt.Errorf("integrations: read key: %w", err)
	}
	defer clear(key)
	if len(key) != masterKeyLen {
		return DefaultConfig(), false, ErrCorruptConfig
	}

	magic := []byte(fileMagic)
	if len(raw) < len(magic)+nonceLen+16 || !bytes.HasPrefix(raw, magic) {
		return DefaultConfig(), false, ErrCorruptConfig
	}
	nonce := raw[len(magic) : len(magic)+nonceLen]
	ciphertext := raw[len(magic)+nonceLen:]

	block, err := aes.NewCipher(key)
	if err != nil {
		return DefaultConfig(), false, ErrCorruptConfig
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return DefaultConfig(), false, ErrCorruptConfig
	}
	plaintext, err := gcm.Open(nil, nonce, ciphertext, configAAD)
	if err != nil {
		return DefaultConfig(), false, ErrCorruptConfig
	}
	defer clear(plaintext)

	var cfg Config
	if err := json.Unmarshal(plaintext, &cfg); err != nil {
		return DefaultConfig(), false, ErrCorruptConfig
	}
	return cfg.normalized(), true, nil
}

// Clear removes integrations.enc and deletes the master key from the OS credential store.
func (s *Store) Clear() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var errs []error
	if err := os.Remove(s.path); err != nil && !os.IsNotExist(err) {
		errs = append(errs, err)
	}
	if s.secrets != nil {
		if err := s.secrets.Delete(masterKeyName); err != nil && !errors.Is(err, auth.ErrNotFound) && !errors.Is(err, errors.ErrUnsupported) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *Store) ensureKeyLocked() ([]byte, error) {
	key, err := s.secrets.Get(masterKeyName)
	if err == nil && len(key) == masterKeyLen {
		return key, nil
	}
	if err != nil && !errors.Is(err, auth.ErrNotFound) {
		clear(key)
		return nil, fmt.Errorf("integrations: read key: %w", err)
	}
	clear(key)

	newKey := make([]byte, masterKeyLen)
	if _, err := io.ReadFull(rand.Reader, newKey); err != nil {
		return nil, fmt.Errorf("integrations: generate key: %w", err)
	}
	if err := s.secrets.Set(masterKeyName, newKey); err != nil {
		clear(newKey)
		return nil, fmt.Errorf("integrations: save key: %w", err)
	}
	return newKey, nil
}
