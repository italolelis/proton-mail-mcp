// Command mail-mcp is the Mail server: bearer-authenticated MCP over streamable HTTP at /mcp,
// backed by Proton Mail Bridge IMAP on loopback (or, with MAIL_MCP_BACKEND=proton, the Proton
// API), with /healthz for monitoring.
//
// Configuration comes from MAIL_MCP_* environment variables (see docs/setup.md). Audit records
// go to stdout as JSON lines; operational logs go to stderr.
//
// "mail-mcp sign-in" is the mailbox owner's interactive sign-in for the Proton backend: it
// asks for the Proton username, password, TOTP code and, for two-password accounts, the
// mailbox password, then stores the session the server restores, and exits. The server itself
// never asks.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/italolelis/proton-mail-mcp/internal/app"
	"github.com/italolelis/proton-mail-mcp/internal/config"
	"github.com/italolelis/proton-mail-mcp/internal/mcpserver"
	"github.com/italolelis/proton-mail-mcp/internal/protonapi"
	"github.com/italolelis/proton-mail-mcp/internal/signin"
)

func main() {
	if len(os.Args) > 1 {
		if os.Args[1] != "sign-in" || len(os.Args) > 2 {
			fmt.Fprintln(os.Stderr, "usage: mail-mcp [sign-in]")
			os.Exit(2)
		}
		if err := signIn(); err != nil {
			fmt.Fprintln(os.Stderr, "sign-in failed:", err)
			os.Exit(1)
		}
		return
	}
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

// signIn runs the owner's interactive sign-in on the terminal and stores the session in
// MAIL_MCP_DATA_DIR, sealed with MAIL_MCP_SESSION_KEY_FILE.
func signIn() error {
	cfg, err := config.LoadSignIn(os.Getenv)
	if err != nil {
		return err
	}
	key, err := protonapi.ReadKey(cfg.SessionKeyFile)
	if err != nil {
		return err
	}
	// Ctrl-C ends the sign-in cleanly, with the terminal's echo back on.
	if fd := int(os.Stdin.Fd()); term.IsTerminal(fd) {
		if state, err := term.GetState(fd); err == nil {
			defer term.Restore(fd, state)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return signin.Run(ctx, signin.Options{
		AppVersion: protonapi.AppVersion(mcpserver.Version),
		Store:      protonapi.NewSessionStore(cfg.DataDir, key),
		In:         os.Stdin,
		Out:        os.Stderr,
	})
}
