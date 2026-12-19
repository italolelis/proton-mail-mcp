package protonapi_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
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

// refuseFirstLabels answers the first labels request with a rate limit naming a wait of
// one second, and records when each labels request was sent. It sits under the adapter's
// transport so the test does not depend on how long sign-in takes, which a time-window
// limit on the fake server does (under -race sign-in can outlast the window).
type refuseFirstLabels struct {
	base  http.RoundTripper
	mu    sync.Mutex
	sends []time.Time
}

func (r *refuseFirstLabels) RoundTrip(req *http.Request) (*http.Response, error) {
	if !strings.HasSuffix(req.URL.Path, "/labels") {
		return r.base.RoundTrip(req)
	}
	r.mu.Lock()
	r.sends = append(r.sends, time.Now())
	first := len(r.sends) == 1
	r.mu.Unlock()
	if first {
		return &http.Response{
			StatusCode: http.StatusTooManyRequests,
			Header:     http.Header{"Retry-After": []string{"1"}},
			Body:       http.NoBody,
			Request:    req,
		}, nil
	}
	return r.base.RoundTrip(req)
}

func TestRateLimitedRequestsWaitAsProtonAsksAndThenSucceed(t *testing.T) {
	s := protonserver.Start(t)
	s.SignIn()
	refuse := &refuseFirstLabels{base: s.Transport()}
	a := s.Account(func(o *protonapi.Options) {
		o.Transport = refuse
		o.Backoff = 50 * time.Millisecond
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if _, err := a.Labels(ctx); err != nil {
		t.Fatalf("labels under a rate limit: %v", err)
	}

	refuse.mu.Lock()
	defer refuse.mu.Unlock()
	if len(refuse.sends) < 2 {
		t.Fatalf("labels sent %d times, want a retry after the rate limit", len(refuse.sends))
	}
	if waited := refuse.sends[1].Sub(refuse.sends[0]); waited < time.Second {
		t.Errorf("retried after %s, want at least the 1s Proton asked for", waited)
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
