package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ProtonMail/go-proton-api"
)

type session struct {
	UID           string
	RefreshToken  string
	KeyPassphrase []byte

	path             string
	seal             cipher.AEAD
	refreshSaveError error
}

func openSession(path, keyPath string) (*session, error) {
	key, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	if len(key) != 32 {
		return nil, errors.New("session key file must contain 32 random bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	seal, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return &session{path: path, seal: seal}, nil
}

func (s *session) save(auth proton.Auth) error {
	if auth.UID != "" {
		s.UID = auth.UID
	}
	s.RefreshToken = auth.RefreshToken
	if s.UID == "" || s.RefreshToken == "" || len(s.KeyPassphrase) == 0 {
		return errors.New("session is missing UID, refresh token, or key passphrase")
	}
	plain, err := json.Marshal(s)
	if err != nil {
		return err
	}
	defer clear(plain)
	file, err := os.CreateTemp(filepath.Dir(s.path), ".proton-prototype-session-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(s.seal.Seal(nil, nil, plain, nil))
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), s.path)
}

func (s *session) resume(ctx context.Context, manager *proton.Manager) (*proton.Client, error) {
	sealed, err := os.ReadFile(s.path)
	if err != nil {
		return nil, err
	}
	plain, err := s.seal.Open(nil, nil, sealed, nil)
	if err != nil {
		return nil, fmt.Errorf("decrypt prototype session: %w", err)
	}
	defer clear(plain)
	if err := json.Unmarshal(plain, s); err != nil {
		return nil, err
	}
	client, auth, err := manager.NewClientWithRefresh(ctx, s.UID, s.RefreshToken)
	if err != nil {
		return nil, fmt.Errorf("resume using refresh token: %w", err)
	}
	rotated := auth.RefreshToken != s.RefreshToken
	if err := s.save(auth); err != nil {
		client.Close()
		return nil, fmt.Errorf("save token after refresh: %w", err)
	}
	fmt.Printf("Session resumed without login; token rotated=%t; current token saved\n", rotated)
	client.AddAuthHandler(func(auth proton.Auth) { s.refreshSaveError = s.save(auth) })
	return client, nil
}
