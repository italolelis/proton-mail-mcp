package testkit

import (
	"context"
	"testing"

	"github.com/italolelis/proton-mail-mcp/internal/app"
)

// RunStartup starts another Mail server process against the harness's IMAP fake, as a
// restart would, runs its startup work and stops it again. It returns the startup error.
func (h *Harness) RunStartup(t testing.TB) error {
	t.Helper()
	a, err := app.New(h.Config, h.audit)
	if err != nil {
		t.Fatalf("testkit: app.New: %v", err)
	}
	defer a.Close()
	return a.Startup(context.Background())
}
