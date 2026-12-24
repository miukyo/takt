package auth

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
	"time"

	"github.com/egoist/mygo"
)

const (
	secretServiceName = "takt"
	masterKeyName     = "session-master-key-v1"
	masterKeyLen      = 32
	sessionFileMagic  = "TAKTAUTH1"
	sessionNonceLen   = 12
	sessionVersion    = 1
)

var (
	sessionAAD = []byte("takt-session-v1")

	// ErrNotFound is returned by SecretBackend.Get when a secret does not exist.
	ErrNotFound = errors.New("auth: secret not found")
	// ErrCorruptSession is returned when the encrypted session file fails validation or decryption.
	ErrCorruptSession = errors.New("auth: encrypted session is invalid or corrupted")
)

// SecretBackend abstracts OS credential storage for the session master key.
type SecretBackend interface {
	Get(key string) ([]byte, error)
	Set(key string, value []byte) error
	Delete(key string) error
}

// DefaultSecretBackend returns the OS credential store backend backed by mygo.Secrets.
func DefaultSecretBackend() SecretBackend { return mygoSecretBackend{} }

// WriteAtomicSecure writes data atomically with 0600 permissions.
func WriteAtomicSecure(path string, data []byte) error { return writeAtomicSecure(path, data) }

type mygoSecretBackend struct{}

func (mygoSecretBackend) Get(key string) ([]byte, error) {
	v, err := mygo.Secrets.Service(secretServiceName).Get(key)
	if errors.Is(err, mygo.ErrSecretNotFound) {
		return nil, ErrNotFound
	}
	return v, err
}

func (mygoSecretBackend) Set(key string, value []byte) error {
	return mygo.Secrets.Service(secretServiceName).Set(key, value)
}

func (mygoSecretBackend) Delete(key string) error {
	err := mygo.Secrets.Service(secretServiceName).Delete(key)
	if errors.Is(err, mygo.ErrSecretNotFound) {
		return ErrNotFound
	}
	return err
}

// Store persists YouTube Music auth sessions encrypted with AES-256-GCM using a
// random master key kept in the OS credential store (mygo.Secrets).
type Store struct {
	mu      sync.Mutex
	path    string
	secrets SecretBackend
}

// NewDefaultStore returns a Store backed by os.UserConfigDir()/takt/session.enc
// and the OS credential store via mygo.Secrets.
func NewDefaultStore() *Store {
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		dir = "."
	}
	return NewStore(filepath.Join(dir, "takt", "session.enc"), mygoSecretBackend{})
}

// NewStore creates a Store with an explicit file path and injectable secret backend.
func NewStore(path string, secrets SecretBackend) *Store {
	return &Store{
		path:    path,
		secrets: secrets,
	}
}

// Path returns the encrypted session file path.
func (s *Store) Path() string { return s.path }

// Save encrypts data with AES-256-GCM and writes it atomically to disk with 0600 permissions.
func (s *Store) Save(data SessionData) error {
	if s == nil {
		return errors.New("auth: session store is nil")
	}
	if strings.TrimSpace(data.CookieHeader) == "" {
		return errors.New("auth: cannot save empty cookie header")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.secrets == nil {
		return errors.New("auth: secret backend is not configured")
	}
	key, err := s.ensureKeyLocked()
	if err != nil {
		return err
	}
	defer clear(key)

	data.Version = sessionVersion
	if data.SavedAt == 0 {
		data.SavedAt = time.Now().Unix()
	}

	plaintext, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("auth: encode session: %w", err)
	}
	defer clear(plaintext)

	block, err := aes.NewCipher(key)
	if err != nil {
		return fmt.Errorf("auth: init cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return fmt.Errorf("auth: init gcm: %w", err)
	}
	nonce := make([]byte, sessionNonceLen)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return fmt.Errorf("auth: generate nonce: %w", err)
	}

	out := make([]byte, 0, len(sessionFileMagic)+len(nonce)+len(plaintext)+gcm.Overhead())
	out = append(out, sessionFileMagic...)
	out = append(out, nonce...)
	out = gcm.Seal(out, nonce, plaintext, sessionAAD)

	if err := writeAtomicSecure(s.path, out); err != nil {
		return fmt.Errorf("auth: write encrypted session: %w", err)
	}
	return nil
}

// Load reads and decrypts the persisted session. Missing files or missing OS keys
// return (zero, false, nil) so callers fall back cleanly to the signed-out state.
func (s *Store) Load() (SessionData, bool, error) {
	if s == nil {
		return SessionData{}, false, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	raw, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return SessionData{}, false, nil
		}
		return SessionData{}, false, fmt.Errorf("auth: read encrypted session: %w", err)
	}
	if s.secrets == nil {
		return SessionData{}, false, errors.New("auth: secret backend is not configured")
	}
	key, err := s.secrets.Get(masterKeyName)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return SessionData{}, false, nil
		}
		return SessionData{}, false, fmt.Errorf("auth: read session key: %w", err)
	}
	defer clear(key)
	if len(key) != masterKeyLen {
		return SessionData{}, false, ErrCorruptSession
	}

	magic := []byte(sessionFileMagic)
	if len(raw) < len(magic)+sessionNonceLen+16 || !bytes.HasPrefix(raw, magic) {
		return SessionData{}, false, ErrCorruptSession
	}
	nonce := raw[len(magic) : len(magic)+sessionNonceLen]
	ciphertext := raw[len(magic)+sessionNonceLen:]

	block, err := aes.NewCipher(key)
	if err != nil {
		return SessionData{}, false, ErrCorruptSession
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return SessionData{}, false, ErrCorruptSession
	}
	plaintext, err := gcm.Open(nil, nonce, ciphertext, sessionAAD)
	if err != nil {
		return SessionData{}, false, ErrCorruptSession
	}
	defer clear(plaintext)

	var data SessionData
	if err := json.Unmarshal(plaintext, &data); err != nil {
		return SessionData{}, false, ErrCorruptSession
	}
	if strings.TrimSpace(data.CookieHeader) == "" {
		return SessionData{}, false, ErrCorruptSession
	}
	return data, true, nil
}

// Clear deletes the encrypted session file and removes the master key from the OS credential store.
func (s *Store) Clear() error {
	if s == nil {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var errs []error
	if err := os.Remove(s.path); err != nil && !os.IsNotExist(err) {
		errs = append(errs, fmt.Errorf("auth: remove session file: %w", err))
	}
	if s.secrets != nil {
		if err := s.secrets.Delete(masterKeyName); err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, errors.ErrUnsupported) {
			errs = append(errs, fmt.Errorf("auth: delete session key: %w", err))
		}
	}
	return errors.Join(errs...)
}

func (s *Store) ensureKeyLocked() ([]byte, error) {
	key, err := s.secrets.Get(masterKeyName)
	if err == nil && len(key) == masterKeyLen {
		return key, nil
	}
	if err != nil && !errors.Is(err, ErrNotFound) {
		clear(key)
		return nil, fmt.Errorf("auth: read session key: %w", err)
	}
	clear(key)

	newKey := make([]byte, masterKeyLen)
	if _, err := io.ReadFull(rand.Reader, newKey); err != nil {
		return nil, fmt.Errorf("auth: generate session key: %w", err)
	}
	if err := s.secrets.Set(masterKeyName, newKey); err != nil {
		clear(newKey)
		return nil, fmt.Errorf("auth: store session key: %w", err)
	}
	return newKey, nil
}

func writeAtomicSecure(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".takt-session-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		// On Windows, os.Rename may fail if destination exists on some filesystems.
		_ = os.Remove(path)
		if err2 := os.Rename(tmpName, path); err2 != nil {
			_ = os.Remove(tmpName)
			return err2
		}
	}
	return nil
}
