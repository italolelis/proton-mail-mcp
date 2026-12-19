package protonapi_test

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/ProtonMail/go-proton-api/server"

	"github.com/italolelis/proton-mail-mcp/internal/proton"
	"github.com/italolelis/proton-mail-mcp/internal/protonapi"
	"github.com/italolelis/proton-mail-mcp/internal/testkit/protonserver"
)

// signInRequests counts the requests that starting the fake server and signing in take, so
// a rate limit can be set to bite just after them.
func signInRequests(t *testing.T) int {
	s := protonserver.Start(t)
	calls := s.Calls()
	s.SignIn()
	return len(calls.All())
}

func TestRateLimitedRequestsWaitAsProtonAsksAndThenSucceed(t *testing.T) {
	// The limit lets sign-in and the session restore through, then refuses the rest of
	// the window.
	limit := signInRequests(t) + 3
	s := protonserver.Start(t, server.WithRateLimit(limit, 2*time.Second))
	calls := s.Calls()
	s.SignIn()
	a := s.Account(func(o *protonapi.Options) { o.Backoff = 50 * time.Millisecond })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if _, err := a.Labels(ctx); err != nil {
		t.Fatalf("labels under a rate limit: %v", err)
	}

	all := calls.All()
	limited := -1
	for i, c := range all {
		if c.Status == http.StatusTooManyRequests {
			limited = i
			break
		}
	}
	if limited < 0 {
		t.Fatal("the rate limit never applied; the test does not exercise back-off")
	}
	after, _ := strconv.Atoi(all[limited].ResponseHeader.Get("Retry-After"))
	if limited+1 >= len(all) {
		t.Fatal("no request followed the rate-limited one")
	}
	if waited := all[limited+1].Time.Sub(all[limited].Time); waited < time.Duration(after)*time.Second {
		t.Errorf("retried after %s, want at least the %ds Proton asked for", waited, after)
	}
}

func TestARateLimitLongerThanTheCallsDeadlineFailsAtOnce(t *testing.T) {
	limit := signInRequests(t) + 3
	s := protonserver.Start(t, server.WithRateLimit(limit, time.Minute))
	s.SignIn()
	a := s.Account()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	start := time.Now()
	_, err := a.Labels(ctx)

	if !errors.Is(err, proton.ErrUnavailable) {
		t.Fatalf("labels = %v, want ErrUnavailable", err)
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("failing took %s; a wait past the deadline should fail at once", took)
	}
}

func TestARequestThatStallsFailsAfterTheStallTimeout(t *testing.T) {
	s := protonserver.Start(t)
	s.SignIn()
	a := s.Account(func(o *protonapi.Options) { o.StallTimeout = 100 * time.Millisecond })
	ctx := context.Background()
	if _, err := a.Addresses(ctx); err != nil {
		t.Fatal(err)
	}
	s.AddStatusHook(func(r *http.Request) (int, bool) {
		if r.URL.Path == "/core/v4/labels" {
			time.Sleep(time.Second)
		}
		return 0, false
	})
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	start := time.Now()
	_, err := a.Labels(ctx)

	if !errors.Is(err, proton.ErrUnavailable) {
		t.Fatalf("labels = %v, want ErrUnavailable", err)
	}
	if took := time.Since(start); took > 800*time.Millisecond {
		t.Errorf("a stalled request took %s to fail, want about the 100ms stall timeout", took)
	}
}

func TestEveryRequestIdentifiesTheMailServerAsItself(t *testing.T) {
	if got := protonapi.AppVersion("1.2.3"); got != "linux-mail-mcp@1.2.3" {
		t.Errorf("AppVersion = %q, want linux-mail-mcp@1.2.3", got)
	}
	s := protonserver.Start(t)
	s.SignIn()
	calls := s.Calls()

	if _, err := s.Account().Labels(context.Background()); err != nil {
		t.Fatal(err)
	}

	all := calls.All()
	if len(all) == 0 {
		t.Fatal("no requests recorded")
	}
	for _, c := range all {
		if got := c.RequestHeader.Get("x-pm-appversion"); got != protonserver.AppVersion {
			t.Errorf("%s %s sent app version %q, want %q", c.Method, c.URL.Path, got, protonserver.AppVersion)
		}
	}
}
