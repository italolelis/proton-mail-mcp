package testkit

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/italolelis/proton-mail-mcp/internal/app"
	"github.com/italolelis/proton-mail-mcp/internal/config"
	"github.com/italolelis/proton-mail-mcp/internal/testkit/protonfake"
)

// UnlistedAddress is an address the harness's Proton account has but the configuration does
// not allow; the Mail server must ignore it.
const UnlistedAddress = "unlisted@example.test"

// StartupWait bounds how long the harness waits for the served app's startup.
const StartupWait = 5 * time.Second

// NewProtonAccount returns an in-memory Proton account with the harness's addresses:
// PrimaryAddress, AliasAddress and UnlistedAddress.
func NewProtonAccount() *protonfake.Fake {
	return protonfake.New(PrimaryAddress, AliasAddress, UnlistedAddress)
}

// StartProton runs the Mail server on the Proton backend against a fresh NewProtonAccount.
func StartProton(t testing.TB, opts ...func(*config.Config)) *Harness {
	t.Helper()
	return StartProtonOn(t, NewProtonAccount(), opts...)
}

// StartProtonOn runs the Mail server on the Proton backend against account, which a test may
// set up or break first. As the deployed server does, it runs the startup in the background,
// retrying until it succeeds or fails for good; WaitStartup reports its outcome. Options
// adjust the configuration before the server starts.
func StartProtonOn(t testing.TB, account *protonfake.Fake, opts ...func(*config.Config)) *Harness {
	t.Helper()
	cfg := config.Config{
		Token:            Token,
		Backend:          config.BackendProton,
		PrimaryAddress:   PrimaryAddress,
		AllowedAddresses: []string{PrimaryAddress, AliasAddress},
		Limits:           config.DefaultLimits(),
		DraftSecret:      DraftSecret,
	}
	for _, o := range opts {
		o(&cfg)
	}
	h, a := serve(t, cfg, app.WithProtonAccount(account))
	h.Proton = account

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
	return h
}

// WaitStartup waits for the served app's startup on the Proton backend and returns its error:
// nil once it succeeded, or the error that stopped it for good.
func (h *Harness) WaitStartup(t testing.TB) error {
	t.Helper()
	select {
	case <-h.startup.done:
		return h.startup.err
	case <-time.After(StartupWait):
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
