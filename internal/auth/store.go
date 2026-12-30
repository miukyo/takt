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

	"takt/internal/cache"
)

const (
	secretServiceName = "takt"
	masterKeyName     = "session-master-key-v1"
	masterKeyLen      = 32
	sessionFileMagic  = "TAKTAUTH1"
	sessionNonceLen   = 12
	sessionVersion    = 2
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

// EncryptedStore persists a JSON-encoded value encrypted with AES-256-GCM using a
// random master key kept in the OS credential store.
type EncryptedStore[T any] struct {
	mu         sync.Mutex
	path       string
	secrets    SecretBackend
	keyName    string
	magic      string
	aad        []byte
	errPrefix  string
	errCorrupt error
}

// NewEncryptedStore creates an AES-256-GCM encrypted JSON file store.
func NewEncryptedStore[T any](path string, secrets SecretBackend, keyName, magic string, aad []byte, errPrefix string, errCorrupt error) *EncryptedStore[T] {
	return &EncryptedStore[T]{
		path:       path,
		secrets:    secrets,
		keyName:    keyName,
		magic:      magic,
		aad:        aad,
		errPrefix:  errPrefix,
		errCorrupt: errCorrupt,
	}
}

// Path returns the encrypted file path.
func (s *EncryptedStore[T]) Path() string {
	if s == nil {
		return ""
	}
	return s.path
}

// HasFile reports whether the encrypted file exists on disk without touching the OS keystore.
func (s *EncryptedStore[T]) HasFile() bool {
	if s == nil || s.path == "" {
		return false
	}
	info, err := os.Stat(s.path)
	return err == nil && !info.IsDir()
}

// Save encrypts val with AES-256-GCM and writes it atomically with 0600 permissions.
func (s *EncryptedStore[T]) Save(val T) error {
	if s == nil {
		return fmt.Errorf("%s: store is nil", s.errPrefix)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.secrets == nil {
		return fmt.Errorf("%s: secret backend is not configured", s.errPrefix)
	}
	key, err := s.ensureKeyLocked()
	if err != nil {
		return err
	}
	defer clear(key)

	plaintext, err := json.Marshal(val)
	if err != nil {
		return fmt.Errorf("%s: encode: %w", s.errPrefix, err)
	}
	defer clear(plaintext)

	block, err := aes.NewCipher(key)
	if err != nil {
		return fmt.Errorf("%s: init cipher: %w", s.errPrefix, err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return fmt.Errorf("%s: init gcm: %w", s.errPrefix, err)
	}
	nonce := make([]byte, sessionNonceLen)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return fmt.Errorf("%s: generate nonce: %w", s.errPrefix, err)
	}

	out := make([]byte, 0, len(s.magic)+len(nonce)+len(plaintext)+gcm.Overhead())
	out = append(out, s.magic...)
	out = append(out, nonce...)
	out = gcm.Seal(out, nonce, plaintext, s.aad)

	if err := cache.WriteAtomic(s.path, out, 0o700, 0o600); err != nil {
		return fmt.Errorf("%s: write encrypted file: %w", s.errPrefix, err)
	}
	return nil
}

// Load reads and decrypts the persisted value. Missing files or keys return (zero, false, nil).
func (s *EncryptedStore[T]) Load() (T, bool, error) {
	var zero T
	if s == nil {
		return zero, false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	raw, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return zero, false, nil
		}
		return zero, false, fmt.Errorf("%s: read encrypted file: %w", s.errPrefix, err)
	}
	if s.secrets == nil {
		return zero, false, fmt.Errorf("%s: secret backend is not configured", s.errPrefix)
	}
	key, err := s.secrets.Get(s.keyName)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return zero, false, nil
		}
		return zero, false, fmt.Errorf("%s: read key: %w", s.errPrefix, err)
	}
	defer clear(key)
	if len(key) != masterKeyLen {
		return zero, false, s.errCorrupt
	}

	magic := []byte(s.magic)
	if len(raw) < len(magic)+sessionNonceLen+16 || !bytes.HasPrefix(raw, magic) {
		return zero, false, s.errCorrupt
	}
	nonce := raw[len(magic) : len(magic)+sessionNonceLen]
	ciphertext := raw[len(magic)+sessionNonceLen:]

	block, err := aes.NewCipher(key)
	if err != nil {
		return zero, false, s.errCorrupt
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return zero, false, s.errCorrupt
	}
	plaintext, err := gcm.Open(nil, nonce, ciphertext, s.aad)
	if err != nil {
		return zero, false, s.errCorrupt
	}
	defer clear(plaintext)

	var val T
	if err := json.Unmarshal(plaintext, &val); err != nil {
		return zero, false, s.errCorrupt
	}
	return val, true, nil
}

// Clear deletes the encrypted file and removes the master key from the OS credential store.
func (s *EncryptedStore[T]) Clear() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	var errs []error
	if err := os.Remove(s.path); err != nil && !os.IsNotExist(err) {
		errs = append(errs, fmt.Errorf("%s: remove file: %w", s.errPrefix, err))
	}
	if s.secrets != nil {
		if err := s.secrets.Delete(s.keyName); err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, errors.ErrUnsupported) {
			errs = append(errs, fmt.Errorf("%s: delete key: %w", s.errPrefix, err))
		}
	}
	return errors.Join(errs...)
}

func (s *EncryptedStore[T]) ensureKeyLocked() ([]byte, error) {
	key, err := s.secrets.Get(s.keyName)
	if err == nil && len(key) == masterKeyLen {
		return key, nil
	}
	if err != nil && !errors.Is(err, ErrNotFound) {
		clear(key)
		return nil, fmt.Errorf("%s: read key: %w", s.errPrefix, err)
	}
	clear(key)

	newKey := make([]byte, masterKeyLen)
	if _, err := io.ReadFull(rand.Reader, newKey); err != nil {
		return nil, fmt.Errorf("%s: generate key: %w", s.errPrefix, err)
	}
	if err := s.secrets.Set(s.keyName, newKey); err != nil {
		clear(newKey)
		return nil, fmt.Errorf("%s: store key: %w", s.errPrefix, err)
	}
	return newKey, nil
}

// Store persists YouTube Music auth sessions encrypted with AES-256-GCM using a
// random master key kept in the OS credential store (mygo.Secrets).
type Store struct {
	enc *EncryptedStore[SessionVault]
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
		enc: NewEncryptedStore[SessionVault](path, secrets, masterKeyName, sessionFileMagic, sessionAAD, "auth", ErrCorruptSession),
	}
}

// Path returns the encrypted session file path.
func (s *Store) Path() string {
	if s == nil {
		return ""
	}
	return s.enc.Path()
}

// HasSavedSession reports whether a session file exists on disk without reading the OS keystore.
func (s *Store) HasSavedSession() bool {
	return s != nil && s.enc.HasFile()
}

// LoadVault reads, decrypts, and normalizes all saved YouTube Music sessions.
func (s *Store) LoadVault() (SessionVault, bool, error) {
	if s == nil {
		return SessionVault{}, false, nil
	}
	vault, ok, err := s.enc.Load()
	if err != nil || !ok {
		return SessionVault{}, false, err
	}
	vault.Normalize()
	if len(vault.Accounts) == 0 {
		return SessionVault{}, false, ErrCorruptSession
	}
	return vault, true, nil
}

// SaveVault normalizes and persists vault atomically, clearing disk/key when empty.
func (s *Store) SaveVault(vault SessionVault) error {
	if s == nil {
		return errors.New("auth: session store is nil")
	}
	vault.Normalize()
	if len(vault.Accounts) == 0 {
		return s.Clear()
	}
	vault.Version = sessionVersion
	now := time.Now().Unix()
	for i := range vault.Accounts {
		vault.Accounts[i].Version = sessionVersion
		if vault.Accounts[i].SavedAt == 0 {
			vault.Accounts[i].SavedAt = now
		}
	}
	return s.enc.Save(vault)
}

// Upsert inserts or updates data in the encrypted vault while keeping other accounts intact.
func (s *Store) Upsert(data SessionData, replaceID string, makeActive bool) (SessionVault, SessionData, error) {
	if s == nil {
		return SessionVault{}, SessionData{}, errors.New("auth: session store is nil")
	}
	if strings.TrimSpace(data.CookieHeader) == "" {
		return SessionVault{}, SessionData{}, errors.New("auth: cannot save empty cookie header")
	}
	vault, ok, err := s.LoadVault()
	if err != nil {
		if !errors.Is(err, ErrCorruptSession) {
			return SessionVault{}, SessionData{}, err
		}
		vault = SessionVault{}
	} else if !ok {
		vault = SessionVault{}
	}

	id := AccountSessionID(data)
	data.ID = id
	data.Account.ID = id
	data.Version = sessionVersion
	if data.SavedAt == 0 {
		data.SavedAt = time.Now().Unix()
	}

	targetIdx := -1
	if rid := strings.TrimSpace(replaceID); rid != "" {
		for i, entry := range vault.Accounts {
			if entry.ID == rid {
				targetIdx = i
				break
			}
		}
	}
	if targetIdx < 0 {
		for i, entry := range vault.Accounts {
			if entry.ID == id {
				targetIdx = i
				break
			}
		}
	}

	wasActive := false
	if targetIdx >= 0 {
		wasActive = vault.ActiveID == vault.Accounts[targetIdx].ID
		vault.Accounts[targetIdx] = data
	} else {
		vault.Accounts = append(vault.Accounts, data)
	}
	if makeActive || vault.ActiveID == "" || wasActive {
		vault.ActiveID = id
	}
	if err := s.SaveVault(vault); err != nil {
		return SessionVault{}, SessionData{}, err
	}
	vault.Normalize()
	for _, entry := range vault.Accounts {
		if entry.ID == id {
			return vault, entry, nil
		}
	}
	return vault, data, nil
}

// SetActive switches the active account ID in the encrypted vault.
func (s *Store) SetActive(id string) (SessionVault, SessionData, bool, error) {
	if s == nil {
		return SessionVault{}, SessionData{}, false, nil
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return SessionVault{}, SessionData{}, false, nil
	}
	vault, ok, err := s.LoadVault()
	if err != nil || !ok {
		return SessionVault{}, SessionData{}, false, err
	}
	for _, entry := range vault.Accounts {
		if entry.ID == id {
			vault.ActiveID = id
			if err := s.SaveVault(vault); err != nil {
				return SessionVault{}, SessionData{}, false, err
			}
			return vault, entry, true, nil
		}
	}
	return vault, SessionData{}, false, nil
}

// Remove deletes the account matching id, promoting the first remaining account if it was active.
func (s *Store) Remove(id string) (SessionVault, *SessionData, bool, error) {
	if s == nil {
		return SessionVault{}, nil, false, nil
	}
	id = strings.TrimSpace(id)
	vault, ok, err := s.LoadVault()
	if err != nil || !ok {
		return SessionVault{}, nil, false, err
	}
	removed := false
	remaining := make([]SessionData, 0, len(vault.Accounts))
	for _, entry := range vault.Accounts {
		if entry.ID == id && !removed {
			removed = true
			continue
		}
		remaining = append(remaining, entry)
	}
	if !removed {
		return vault, nil, false, nil
	}
	if len(remaining) == 0 {
		if err := s.Clear(); err != nil {
			return SessionVault{}, nil, true, err
		}
		return SessionVault{}, nil, true, nil
	}
	vault.Accounts = remaining
	if vault.ActiveID == id {
		vault.ActiveID = remaining[0].ID
	}
	if err := s.SaveVault(vault); err != nil {
		return SessionVault{}, nil, true, err
	}
	active, _ := vault.Active()
	activeCopy := active
	return vault, &activeCopy, true, nil
}

// Save upserts data as the active session while keeping other accounts intact.
func (s *Store) Save(data SessionData) error {
	_, _, err := s.Upsert(data, data.ID, true)
	return err
}

// Load reads and decrypts the active session. Missing files or missing OS keys
// return (zero, false, nil) so callers fall back cleanly to the signed-out state.
func (s *Store) Load() (SessionData, bool, error) {
	vault, ok, err := s.LoadVault()
	if err != nil || !ok {
		return SessionData{}, false, err
	}
	active, ok := vault.Active()
	if !ok || strings.TrimSpace(active.CookieHeader) == "" {
		return SessionData{}, false, ErrCorruptSession
	}
	return active, true, nil
}

// Clear deletes the encrypted session file and removes the master key from the OS credential store.
func (s *Store) Clear() error {
	if s == nil {
		return nil
	}
	return s.enc.Clear()
}
