package app_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/italolelis/proton-mail-mcp/internal/mcpserver"
	"github.com/italolelis/proton-mail-mcp/internal/testkit"
	"github.com/italolelis/proton-mail-mcp/internal/testkit/protonserver"
)

func TestProtonStatusAndHealthzAreOKWithAStoredSession(t *testing.T) {
	s := protonserver.Start(t)
	s.SignIn()
	calls := s.Calls()
	h := testkit.StartProtonAPI(t, s)
	if err := h.WaitStartup(t); err != nil {
		t.Fatalf("startup: %v", err)
	}

	st := status(t, h)
	if st.Access != "ok" || !slices.Equal(st.TriageLabels, mailboxTriageLabels) {
		t.Errorf("status access = %q, triage_labels = %v; want ok and %v", st.Access, st.TriageLabels, mailboxTriageLabels)
	}
	if !slices.Equal(st.AllowedAddresses, []string{s.Email}) {
		t.Errorf("allowed_addresses = %v, want %s", st.AllowedAddresses, s.Email)
	}
	code, doc, _ := healthz(t, h)
	if code != http.StatusOK || doc["access"] != "ok" {
		t.Errorf("/healthz = %d %v, want 200 access=ok", code, doc)
	}

	want := "linux-mail-mcp@" + mcpserver.Version
	for _, c := range calls.All() {
		if got := c.RequestHeader.Get("x-pm-appversion"); got != want {
			t.Fatalf("%s %s identified as %q, want %q", c.Method, c.URL.Path, got, want)
		}
	}
}

func TestWithoutAStoredSessionTheServerSaysSignInIsNeededUntilTheOwnerSignsIn(t *testing.T) {
	s := protonserver.Start(t)
	h := testkit.StartProtonAPI(t, s)
	h.WaitStartupFailure(t)

	if st := status(t, h); st.Access != "sign_in_needed" {
		t.Errorf("status access = %q, want sign_in_needed", st.Access)
	}
	if code, doc, _ := healthz(t, h); code != http.StatusServiceUnavailable || doc["access"] != "sign_in_needed" {
		t.Errorf("/healthz = %d %v, want 503 access=sign_in_needed", code, doc)
	}

	// The sign-in command stores a session; the running server picks it up.
	s.SignIn()
	if err := h.WaitStartup(t); err != nil {
		t.Fatalf("startup after sign-in: %v", err)
	}
	if code, doc, _ := healthz(t, h); code != http.StatusOK {
		t.Errorf("/healthz after sign-in = %d %v, want 200", code, doc)
	}
}

func TestARevokedSessionTurnsHealthzToSignInNeededWithoutALogin(t *testing.T) {
	s := protonserver.Start(t)
	s.SignIn()
	h := testkit.StartProtonAPI(t, s)
	if err := h.WaitStartup(t); err != nil {
		t.Fatalf("startup: %v", err)
	}
	calls := s.Calls()

	if err := s.RevokeUser(s.UserID); err != nil {
		t.Fatal(err)
	}

	if code, doc, _ := healthz(t, h); code != http.StatusServiceUnavailable || doc["access"] != "sign_in_needed" {
		t.Errorf("/healthz = %d %v, want 503 access=sign_in_needed", code, doc)
	}
	if st := status(t, h); st.Access != "sign_in_needed" {
		t.Errorf("status access = %q, want sign_in_needed", st.Access)
	}
	for _, c := range calls.All() {
		if strings.HasPrefix(c.URL.Path, "/auth/v4") && c.URL.Path != "/auth/v4/refresh" {
			t.Errorf("the server called %s %s: it must never log in", c.Method, c.URL.Path)
		}
	}
}
