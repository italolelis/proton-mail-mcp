package testkit

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/italolelis/proton-mail-mcp/internal/app"
	"github.com/italolelis/proton-mail-mcp/internal/config"
	"github.com/italolelis/proton-mail-mcp/internal/testkit/protonfake"
	"github.com/italolelis/proton-mail-mcp/internal/testkit/protonserver"
)

// UnlistedAddress is an address the harness's Proton account has but the configuration does
// not allow; the Mail server must ignore it.
const UnlistedAddress = "unlisted@example.test"

// StartupWait bounds how long the harness waits for the served app's startup.
const StartupWait = 5 * time.Second

// NewAccount returns an in-memory Proton account with the harness's addresses:
// PrimaryAddress, AliasAddress and UnlistedAddress.
func NewAccount() *protonfake.Fake {
	return protonfake.New(PrimaryAddress, AliasAddress, UnlistedAddress)
}

// Start runs the Mail server against a fresh NewAccount.
func Start(t testing.TB, opts ...func(*config.Config)) *Harness {
	t.Helper()
	return StartOn(t, NewAccount(), opts...)
}

// StartOn runs the Mail server against account, which a test may
// set up or break first. As the deployed server does, it runs the startup in the background,
// retrying until it succeeds or fails for good; WaitStartup reports its outcome. Options
// adjust the configuration before the server starts.
func StartOn(t testing.TB, account *protonfake.Fake, opts ...func(*config.Config)) *Harness {
	t.Helper()
	return startOn(t, account, nil, opts...)
}

// StartOnWithCallTimeout is StartOn with every tool call that brings no deadline of its own
// bounded by d, so a test can watch a call end at that deadline.
func StartOnWithCallTimeout(t testing.TB, account *protonfake.Fake, d time.Duration, opts ...func(*config.Config)) *Harness {
	t.Helper()
	return startOn(t, account, []app.Option{app.WithCallTimeout(d)}, opts...)
}

func startOn(t testing.TB, account *protonfake.Fake, appOpts []app.Option, opts ...func(*config.Config)) *Harness {
	t.Helper()
	cfg := config.Config{
		Token:            Token,
		PrimaryAddress:   PrimaryAddress,
		AllowedAddresses: []string{PrimaryAddress, AliasAddress},
		Limits:           config.DefaultLimits(),
		DraftSecret:      DraftSecret,
	}
	for _, o := range opts {
		o(&cfg)
	}
	h, a := serve(t, cfg, append(appOpts, app.WithProtonAccount(account))...)
	h.Proton = account
	h.runStartup(t, a)
	return h
}

// StartAPI runs the Mail server wired as deployed: the real
// Proton adapter, reaching the fake Proton server s, with the session s stores. The owner's
// address on s is the only allowed address. As StartOn, it runs the startup in the
// background.
func StartAPI(t testing.TB, s *protonserver.Server, opts ...func(*config.Config)) *Harness {
	t.Helper()
	// The key lives outside the data directory, as configuration requires.
	keyFile := filepath.Join(t.TempDir(), "session-key")
	if err := os.WriteFile(keyFile, s.Key, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		Token:            Token,
		PrimaryAddress:   s.Email,
		AllowedAddresses: []string{s.Email},
		Limits:           config.DefaultLimits(),
		DraftSecret:      DraftSecret,
		SessionKeyFile:   keyFile,
		DataDir:          s.DataDir,
	}
	for _, o := range opts {
		o(&cfg)
	}
	h, a := serve(t, cfg, app.WithProtonAPI(s.GetHostURL(), s.Transport()))
	h.runStartup(t, a)
	return h
}

// Serve runs the Mail server with cfg, wired as deployed: the real
// Proton adapter against Proton itself, restoring the session stored in cfg's data
// directory. As StartOn, it runs the startup in the background; WaitStartupWithin
// reports its outcome. Each call is a separate server process, so calling it again with the
// same cfg is a restart.
func Serve(t testing.TB, cfg config.Config) *Harness {
	t.Helper()
	h, a := serve(t, cfg)
	h.runStartup(t, a)
	return h
}

// runStartup runs a's startup in the background, as the deployed server does, retrying
// until it succeeds or fails for good; WaitStartup reports its outcome.
func (h *Harness) runStartup(t testing.TB, a *app.App) {
	ctx, cancel := context.WithCancel(context.Background())
	run := &startupRun{done: make(chan struct{}), failed: make(chan struct{})}
	h.startup = run
	go func() {
		defer close(run.done)
		run.err = a.StartupRetrying(ctx, 10*time.Millisecond, func(error) { run.fail() })
	}()
	t.Cleanup(func() {
		cancel()
		<-run.done
	})
}

// WaitStartup waits for the served app's startup and returns its error:
// nil once it succeeded, or the error that stopped it for good.
func (h *Harness) WaitStartup(t testing.TB) error {
	t.Helper()
	return h.WaitStartupWithin(t, StartupWait)
}

// WaitStartupWithin is WaitStartup waiting up to d, for a startup that builds the index of a
// real mailbox.
func (h *Harness) WaitStartupWithin(t testing.TB, d time.Duration) error {
	t.Helper()
	select {
	case <-h.startup.done:
		return h.startup.err
	case <-time.After(d):
		t.Fatal("testkit: startup did not finish")
		return nil
	}
}

// WaitStartupFailure waits until the served app's startup has failed at least one attempt.
func (h *Harness) WaitStartupFailure(t testing.TB) {
	t.Helper()
	select {
	case <-h.startup.failed:
	case <-h.startup.done:
		t.Fatalf("testkit: startup finished (%v) without a failed attempt", h.startup.err)
	case <-time.After(StartupWait):
		t.Fatal("testkit: startup never reported a failed attempt")
	}
}

type startupRun struct {
	done     chan struct{}
	err      error
	failOnce sync.Once
	failed   chan struct{}
}

func (r *startupRun) fail() { r.failOnce.Do(func() { close(r.failed) }) }
