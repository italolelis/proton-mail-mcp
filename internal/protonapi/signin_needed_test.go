package protonapi_test

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/italolelis/proton-mail-mcp/internal/proton"
	"github.com/italolelis/proton-mail-mcp/internal/protonapi"
	"github.com/italolelis/proton-mail-mcp/internal/testkit/protonserver"
)

func TestWithoutAStoredSessionSignInIsNeeded(t *testing.T) {
	s := protonserver.Start(t)
	calls := s.Calls()

	_, err := s.Account().Labels(context.Background())

	if !errors.Is(err, proton.ErrSignInNeeded) {
		t.Fatalf("labels = %v, want ErrSignInNeeded", err)
	}
	if n := len(calls.All()); n != 0 {
		t.Errorf("the adapter made %d requests without a session, want none", n)
	}
}

func TestASessionSealedWithAnotherKeyNeedsSignIn(t *testing.T) {
	s := protonserver.Start(t)
	s.SignIn()
	other := make([]byte, protonapi.KeySize)
	_, _ = rand.Read(other)

	a := s.Account(func(o *protonapi.Options) { o.Store = protonapi.NewSessionStore(s.DataDir, other) })
	_, err := a.Labels(context.Background())

	if !errors.Is(err, proton.ErrSignInNeeded) {
		t.Fatalf("labels = %v, want ErrSignInNeeded", err)
	}
}

func TestARevokedSessionNeedsSignInAndTheAdapterNeverLogsIn(t *testing.T) {
	s := protonserver.Start(t)
	s.SignIn()
	ctx := context.Background()
	a := s.Account()
	if _, err := a.Labels(ctx); err != nil {
		t.Fatalf("labels before revocation: %v", err)
	}
	calls := s.Calls()

	if err := s.RevokeUser(s.UserID); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := a.Labels(ctx); !errors.Is(err, proton.ErrSignInNeeded) {
			t.Fatalf("labels after revocation = %v, want ErrSignInNeeded", err)
		}
	}

	for _, c := range calls.All() {
		if strings.HasPrefix(c.URL.Path, "/auth/v4") && c.URL.Path != "/auth/v4/refresh" {
			t.Errorf("the adapter called %s %s: it must never log in", c.Method, c.URL.Path)
		}
	}
	if n := len(calls.All()); n > 4 {
		t.Errorf("the adapter made %d requests for a revoked session; it should stop asking", n)
	}

	// The owner signs in again: the next call uses the new session, without a restart.
	s.SignIn()
	if _, err := a.Labels(ctx); err != nil {
		t.Errorf("labels after a new sign-in: %v", err)
	}
}

func TestAnExpiredSessionWhoseRefreshTokenProtonRefusesNeedsSignIn(t *testing.T) {
	s := protonserver.Start(t)
	s.SignIn()
	ctx := context.Background()
	a := s.Account()
	if _, err := a.Labels(ctx); err != nil {
		t.Fatalf("labels: %v", err)
	}
	// Another process restores the same stored session, so the token this adapter holds
	// is no longer the current one.
	if _, err := s.Account().Labels(ctx); err != nil {
		t.Fatalf("labels from the other process: %v", err)
	}

	s.SetAuthLife(time.Millisecond)
	time.Sleep(5 * time.Millisecond)
	_, err := a.Labels(ctx)

	if !errors.Is(err, proton.ErrSignInNeeded) {
		t.Fatalf("labels after expiry = %v, want ErrSignInNeeded", err)
	}
}
