// Command mail-mcp is the Mail server: bearer-authenticated MCP over streamable HTTP at /mcp,
// backed by Proton Mail Bridge IMAP on loopback (or, with MAIL_MCP_BACKEND=proton, the Proton
// API), with /healthz for monitoring.
//
// Configuration comes from MAIL_MCP_* environment variables (see docs/setup.md). Audit records
// go to stdout as JSON lines; operational logs go to stderr.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/italolelis/proton-mail-mcp/internal/app"
	"github.com/italolelis/proton-mail-mcp/internal/config"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	if err := run(log); err != nil {
		log.Error("mail-mcp stopped", "error", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	a, err := app.New(cfg, os.Stdout)
	if err != nil {
		return err
	}
	defer a.Close()
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           a.Handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Bridge or Proton may not be reachable yet, so keep trying in the background while the
	// server serves; label_thread creates a missing label on demand meanwhile. A startup
	// error no retry can fix, such as an allowed address the Proton account lacks, stops
	// the server.
	errc := make(chan error, 2)
	go func() {
		err := a.StartupRetrying(ctx, time.Second, func(err error) {
			log.Warn("startup failed, retrying", "error", err)
		})
		switch {
		case err == nil:
			log.Info("startup complete")
		case ctx.Err() == nil:
			errc <- err
		}
	}()

	go func() { errc <- srv.ListenAndServe() }()
	log.Info("mail-mcp listening", "addr", cfg.Listen)

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdown); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
