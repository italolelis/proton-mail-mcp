package testkit

import (
	"context"
	"testing"
	"time"

	"github.com/italolelis/proton-mail-mcp/internal/app"
)

// RunStartup starts another Mail server process against the harness's IMAP fake or Proton
// account, as a restart would, runs its startup work and stops it again. It returns the startup error.
func (h *Harness) RunStartup(t testing.TB) error {
	t.Helper()
	a, err := app.New(h.Config, h.audit, h.appOpts...)
	if err != nil {
		t.Fatalf("testkit: app.New: %v", err)
	}
	defer a.Close()
	return a.Startup(context.Background())
}

// RunStartupRetrying is RunStartup with the retry the deployed server uses: it keeps trying
// every retry until the Triage labels are ensured or ctx ends, calling onErr after each
// failed attempt. It returns nil on success and ctx's error otherwise.
func (h *Harness) RunStartupRetrying(t testing.TB, ctx context.Context, retry time.Duration, onErr func(error)) error {
	t.Helper()
	a, err := app.New(h.Config, h.audit, h.appOpts...)
	if err != nil {
		t.Fatalf("testkit: app.New: %v", err)
	}
	defer a.Close()
	return a.StartupRetrying(ctx, retry, onErr)
}
