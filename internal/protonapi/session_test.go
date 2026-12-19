package protonapi_test

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/italolelis/proton-mail-mcp/internal/protonapi"
	"github.com/italolelis/proton-mail-mcp/internal/testkit/protonserver"
)

func TestRestoresTheStoredSession(t *testing.T) {
	s := protonserver.Start(t)
	s.SignIn()

	addrs, err := s.Account().Addresses(context.Background())

	if err != nil {
		t.Fatalf("addresses: %v", err)
	}
	if len(addrs) != 1 || addrs[0].Email != s.Email || addrs[0].ID != s.AddressID {
		t.Errorf("addresses = %+v, want the owner's %s", addrs, s.Email)
	}
}

func TestEveryRefreshRewritesTheStoredSessionSoARestartRestoresIt(t *testing.T) {
	s := protonserver.Start(t)
	s.SignIn()
	signedIn := mustLoad(t, s)
	ctx := context.Background()
	a := s.Account()

	if _, err := a.Addresses(ctx); err != nil {
		t.Fatalf("addresses after restore: %v", err)
	}
	restored := mustLoad(t, s)
	if restored.RefreshToken == signedIn.RefreshToken {
		t.Error("restoring did not rewrite the stored refresh token")
	}

	// The access token expires; the adapter refreshes on its own. The fake server judges a
	// token's age against the auth life current at each request, so the life must outlast
	// the refresh and retry (slow under -race) while still being shorter than the old
	// token's age.
	time.Sleep(3 * time.Second)
	s.SetAuthLife(2 * time.Second)
	if _, err := a.Addresses(ctx); err != nil {
		t.Fatalf("addresses after expiry: %v", err)
	}
	s.SetAuthLife(time.Hour)
	refreshed := mustLoad(t, s)
	if refreshed.RefreshToken == restored.RefreshToken {
		t.Error("refreshing the expired session did not rewrite the stored refresh token")
	}
	if refreshed.UID != signedIn.UID || !bytes.Equal(refreshed.KeyPassphrase, signedIn.KeyPassphrase) {
		t.Error("the stored session lost its UID or key passphrase")
	}

	// A restart: a new adapter restores from what was stored last.
	if _, err := s.Account().Addresses(ctx); err != nil {
		t.Errorf("addresses after restart: %v", err)
	}
}

func mustLoad(t *testing.T, s *protonserver.Server) protonapi.Session {
	t.Helper()
	sess, err := s.Store().Load()
	if err != nil {
		t.Fatalf("load stored session: %v", err)
	}
	return sess
}
