package app_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/italolelis/proton-mail-mcp/internal/testkit"
)

func healthz(t *testing.T, h *testkit.Harness) (int, map[string]any, string) {
	t.Helper()
	code, body := h.Get(t, "/healthz")
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatalf("/healthz body is not JSON: %q", body)
	}
	return code, doc, string(body)
}

func TestHealthzTracksProtonLossAndRecovery(t *testing.T) {
	h := start(t)

	code, doc, _ := healthz(t, h)
	if code != http.StatusOK || doc["access"] != "ok" {
		t.Fatalf("Proton reachable: %d %v, want 200 access=ok", code, doc)
	}

	h.Proton.Down()
	code, doc, _ = healthz(t, h)
	if code != http.StatusServiceUnavailable || doc["access"] != "unreachable" {
		t.Fatalf("Proton down: %d %v, want 503 access=unreachable", code, doc)
	}

	h.Proton.Up()
	code, doc, _ = healthz(t, h)
	if code != http.StatusOK || doc["access"] != "ok" {
		t.Fatalf("Proton back: %d %v, want 200 access=ok", code, doc)
	}
}

func TestHealthzFailsWhenTheSessionIsLostAndRecovers(t *testing.T) {
	h := start(t)
	if code, _, _ := healthz(t, h); code != http.StatusOK {
		t.Fatalf("before sign-out: %d", code)
	}

	h.Proton.SignOut()
	code, doc, _ := healthz(t, h)
	if code != http.StatusServiceUnavailable || doc["access"] != "sign_in_needed" {
		t.Fatalf("signed out: %d %v, want 503 access=sign_in_needed", code, doc)
	}

	h.Proton.SignIn()
	if code, doc, _ := healthz(t, h); code != http.StatusOK {
		t.Fatalf("signed back in: %d %v, want 200", code, doc)
	}
}

func TestHealthzAgreesWithMailboxStatus(t *testing.T) {
	h := start(t)
	h.Proton.Down()

	_, doc, _ := healthz(t, h)
	if st := status(t, h); doc["access"] != st.Access {
		t.Fatalf("/healthz access %v, mailbox_status access %q", doc["access"], st.Access)
	}
}

func TestHealthzExposesNoMailboxDetails(t *testing.T) {
	h := start(t)

	_, doc, body := healthz(t, h)
	if len(doc) != 1 {
		t.Errorf("/healthz fields %v, want only access", doc)
	}
	for _, secret := range []string{
		testkit.PrimaryAddress, testkit.AliasAddress, testkit.UnlistedAddress,
		testkit.Token, testkit.DraftSecret, "Triage",
	} {
		if strings.Contains(body, secret) {
			t.Errorf("/healthz exposes %q", secret)
		}
	}
}
