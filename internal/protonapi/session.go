package protonapi

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// KeySize is the session key's length in bytes: an AES-256 key.
const KeySize = 32

// SessionFile is the name of the stored session in the data directory.
const SessionFile = "proton-session"

// Session is what restores a Proton session without logging in. Whoever holds it, with the
// key sealing it, controls the mailbox.
type Session struct {
	// UID is the Proton session's UID.
	UID string
	// RefreshToken trades for a new access token. Proton rotates it on every refresh.
	RefreshToken string
	// KeyPassphrase is the salted mailbox password that unlocks the account's keys.
	KeyPassphrase []byte
}

// ErrNoSession means the data directory holds no stored session.
var ErrNoSession = errors.New("no stored Proton session")

// ErrSessionUnreadable means the stored session cannot be opened with the session key: the
// key changed or the file is damaged.
var ErrSessionUnreadable = errors.New("stored Proton session cannot be opened with the session key")

// SessionStore keeps one Session in a data directory, sealed with a key held elsewhere.
type SessionStore struct {
	path string
	aead cipher.AEAD
	mu   sync.Mutex
}

// NewSessionStore returns the store for the session in dir, sealed with key (KeySize bytes).
// It panics on a key of the wrong size; ReadKey returns only valid keys.
func NewSessionStore(dir string, key []byte) *SessionStore {
	block, err := aes.NewCipher(key)
	if err != nil || len(key) != KeySize {
		panic("protonapi: session key must be 32 bytes")
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		panic(err)
	}
	return &SessionStore{path: filepath.Join(dir, SessionFile), aead: aead}
}

// OpenSessionStore returns the store for the session in dir, sealed with the key read from
// keyFile (see ReadKey).
func OpenSessionStore(dir, keyFile string) (*SessionStore, error) {
	key, err := ReadKey(keyFile)
	if err != nil {
		return nil, err
	}
	return NewSessionStore(dir, key), nil
}

// ReadKey reads a session key file: exactly KeySize raw bytes, or their standard base64
// encoding (surrounding whitespace ignored).
func ReadKey(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read session key: %w", err)
	}
	return ParseKey(b)
}

// ParseKey decodes a session key file's content; see ReadKey.
func ParseKey(b []byte) ([]byte, error) {
	if len(b) == KeySize {
		return b, nil
	}
	key, err := base64.StdEncoding.DecodeString(string(bytes.TrimSpace(b)))
	if err != nil || len(key) != KeySize {
		return nil, errors.New("session key must be 32 random bytes, raw or base64-encoded")
	}
	return key, nil
}

// sealed reads the stored session's sealed bytes; ErrNoSession if there are none.
func (s *SessionStore) sealed() ([]byte, error) {
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoSession
	}
	return b, err
}

// open decrypts sealed bytes into a Session.
func (s *SessionStore) open(sealed []byte) (Session, error) {
	plain, err := s.aead.Open(nil, nil, sealed, nil)
	if err != nil {
		return Session{}, ErrSessionUnreadable
	}
	defer clear(plain)
	var sess Session
	if err := json.Unmarshal(plain, &sess); err != nil || sess.UID == "" || sess.RefreshToken == "" || len(sess.KeyPassphrase) == 0 {
		return Session{}, ErrSessionUnreadable
	}
	return sess, nil
}

// Load reads the stored session: ErrNoSession if there is none, ErrSessionUnreadable if it
// cannot be opened.
func (s *SessionStore) Load() (Session, error) {
	b, err := s.sealed()
	if err != nil {
		return Session{}, err
	}
	return s.open(b)
}

// Save replaces the stored session atomically, readable by the owner only.
func (s *SessionStore) Save(sess Session) error {
	if sess.UID == "" || sess.RefreshToken == "" || len(sess.KeyPassphrase) == 0 {
		return errors.New("session lacks its UID, refresh token or key passphrase")
	}
	plain, err := json.Marshal(sess)
	if err != nil {
		return err
	}
	defer clear(plain)
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := os.CreateTemp(filepath.Dir(s.path), "."+SessionFile+"-*")
	if err != nil {
		return fmt.Errorf("save Proton session: %w", err)
	}
	defer os.Remove(f.Name())
	_, werr := f.Write(s.aead.Seal(nil, nil, plain, nil))
	if err := errors.Join(werr, f.Sync(), f.Close()); err != nil {
		return fmt.Errorf("save Proton session: %w", err)
	}
	if err := os.Rename(f.Name(), s.path); err != nil {
		return fmt.Errorf("save Proton session: %w", err)
	}
	return nil
}
