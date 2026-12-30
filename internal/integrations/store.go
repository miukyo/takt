package integrations

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"takt/internal/auth"
	"takt/internal/domain"
)

const (
	masterKeyName       = "integrations-master-key-v1"
	fileMagic           = "TAKTINT1"
	configVersion       = 1
	DefaultDiscordAppID = "1585599375986401323"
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

type LosslessConfig struct {
	Mode    string `json:"mode,omitempty"`
	Enabled bool   `json:"enabled,omitempty"` // legacy migration field
	Session string `json:"session,omitempty"`
	Expires int64  `json:"expires,omitempty"`
}

// Config holds all integration settings persisted inside integrations.enc.
type Config struct {
	Version  int            `json:"version"`
	Spotify  SpotifyConfig  `json:"spotify"`
	Discord  DiscordConfig  `json:"discord"`
	Lossless LosslessConfig `json:"lossless"`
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
	enc *auth.EncryptedStore[Config]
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
	return &Store{
		enc: auth.NewEncryptedStore[Config](path, secrets, masterKeyName, fileMagic, configAAD, "integrations", ErrCorruptConfig),
	}
}

// Path returns the encrypted config file path.
func (s *Store) Path() string {
	if s == nil {
		return ""
	}
	return s.enc.Path()
}

// Save encrypts cfg with AES-256-GCM and writes it atomically with 0600 permissions.
func (s *Store) Save(cfg Config) error {
	if s == nil {
		return errors.New("integrations: store is nil")
	}
	return s.enc.Save(cfg.normalized())
}

// Load decrypts the stored Config, returning (DefaultConfig(), false, nil) when absent.
func (s *Store) Load() (Config, bool, error) {
	if s == nil {
		return DefaultConfig(), false, nil
	}
	cfg, ok, err := s.enc.Load()
	if err != nil || !ok {
		return DefaultConfig(), false, err
	}
	return cfg.normalized(), true, nil
}

// Clear removes integrations.enc and deletes the master key from the OS credential store.
func (s *Store) Clear() error {
	if s == nil {
		return nil
	}
	return s.enc.Clear()
}
