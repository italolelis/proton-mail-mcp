package signin_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/italolelis/proton-mail-mcp/internal/protonapi"
	"github.com/italolelis/proton-mail-mcp/internal/signin"
	"github.com/italolelis/proton-mail-mcp/internal/testkit/protonserver"
)

// run signs in against s, answering the prompts with lines, and returns what the owner saw.
func run(t *testing.T, s *protonserver.Server, lines ...string) (string, error) {
	t.Helper()
	var out strings.Builder
	err := signin.Run(context.Background(), signin.Options{
		HostURL:    s.GetHostURL(),
		AppVersion: protonserver.AppVersion,
		Transport:  s.Transport(),
		Store:      s.Store(),
		In:         strings.NewReader(strings.Join(lines, "\n") + "\n"),
		Out:        &out,
	})
	return out.String(), err
}

// restores reports whether the Mail server's adapter restores the stored session and reads
// the mailbox with it.
func restores(t *testing.T, s *protonserver.Server) {
	t.Helper()
	a := s.Account()
	defer a.Close()
	if _, err := a.Labels(context.Background()); err != nil {
		t.Fatalf("the adapter does not restore the signed-in session: %v", err)
	}
}

func TestSignInWithPasswordWritesASessionTheServerRestores(t *testing.T) {
	s := protonserver.Start(t)

	if _, err := run(t, s, protonserver.Username, protonserver.Password); err != nil {
		t.Fatalf("sign-in: %v", err)
	}

	restores(t, s)
}

func TestSignInWithPasswordAndTOTPWritesASessionTheServerRestores(t *testing.T) {
	s := protonserver.Start(t)
	s.RequireTOTP("123456")

	out, err := run(t, s, protonserver.Username, protonserver.Password, "123456")
	if err != nil {
		t.Fatalf("sign-in: %v", err)
	}

	if !strings.Contains(out, "TOTP") {
		t.Errorf("the owner was not asked for a TOTP code; saw %q", out)
	}
	restores(t, s)
}

// storesNothing fails the test if a session was stored.
func storesNothing(t *testing.T, s *protonserver.Server) {
	t.Helper()
	if _, err := s.Store().Load(); !errors.Is(err, protonapi.ErrNoSession) {
		t.Errorf("a failed sign-in left a stored session (load = %v)", err)
	}
}

func TestAWrongPasswordFailsClearlyAndStoresNothing(t *testing.T) {
	s := protonserver.Start(t)

	_, err := run(t, s, protonserver.Username, "not-the-password")

	if !errors.Is(err, signin.ErrWrongPassword) {
		t.Fatalf("sign-in = %v, want ErrWrongPassword", err)
	}
	storesNothing(t, s)
}

func TestAWrongTOTPFailsClearlyAndStoresNothing(t *testing.T) {
	s := protonserver.Start(t)
	s.RequireTOTP("123456")

	_, err := run(t, s, protonserver.Username, protonserver.Password, "654321")

	if !errors.Is(err, signin.ErrWrongTOTP) {
		t.Fatalf("sign-in = %v, want ErrWrongTOTP", err)
	}
	storesNothing(t, s)
}

func TestTwoPasswordAccountsUnlockTheKeysWithTheMailboxPassword(t *testing.T) {
	s := protonserver.Start(t)
	s.TwoPassword("mailbox-password")

	out, err := run(t, s, protonserver.Username, protonserver.Password, "mailbox-password")
	if err != nil {
		t.Fatalf("sign-in: %v", err)
	}

	if !strings.Contains(out, "Mailbox password") {
		t.Errorf("the owner was not asked for the mailbox password; saw %q", out)
	}
	restores(t, s)
}

func TestAWrongMailboxPasswordFailsClearlyAndStoresNothing(t *testing.T) {
	s := protonserver.Start(t)
	s.TwoPassword("mailbox-password")

	_, err := run(t, s, protonserver.Username, protonserver.Password, protonserver.Password)

	if !errors.Is(err, signin.ErrWrongMailboxPassword) {
		t.Fatalf("sign-in = %v, want ErrWrongMailboxPassword", err)
	}
	storesNothing(t, s)
}

func TestHumanVerificationShowsTheChallengeAndRetriesWithItsToken(t *testing.T) {
	s := protonserver.Start(t)
	token := s.RequireHumanVerification(true)

	// The empty line is the owner pressing ENTER after solving the challenge.
	out, err := run(t, s, protonserver.Username, protonserver.Password, "")
	if err != nil {
		t.Fatalf("sign-in: %v", err)
	}

	if want := "https://verify.proton.me/?methods=captcha&token=" + token; !strings.Contains(out, want) {
		t.Errorf("the owner was not shown %s; saw %q", want, out)
	}
	restores(t, s)
}

func TestACancelledHumanVerificationFailsClearlyAndStoresNothing(t *testing.T) {
	s := protonserver.Start(t)
	s.RequireHumanVerification(true)

	// The input ends where the owner would press ENTER: the owner gave up (Ctrl-D).
	_, err := run(t, s, protonserver.Username, protonserver.Password)

	if !errors.Is(err, signin.ErrVerificationNotCompleted) {
		t.Fatalf("sign-in = %v, want ErrVerificationNotCompleted", err)
	}
	storesNothing(t, s)
}

func TestAnUnsolvedHumanVerificationFailsClearlyAndStoresNothing(t *testing.T) {
	s := protonserver.Start(t)
	s.RequireHumanVerification(false)

	// The owner presses ENTER every time without solving the challenge.
	_, err := run(t, s, protonserver.Username, protonserver.Password, "", "", "", "", "")

	if !errors.Is(err, signin.ErrVerificationNotCompleted) {
		t.Fatalf("sign-in = %v, want ErrVerificationNotCompleted", err)
	}
	storesNothing(t, s)
}
