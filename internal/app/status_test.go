package app_test

import (
	"slices"
	"testing"

	"github.com/italolelis/proton-mail-mcp/internal/testkit"
)

type mailboxStatus struct {
	Access           string   `json:"access"`
	PrimaryAddress   string   `json:"primary_address"`
	AllowedAddresses []string `json:"allowed_addresses"`
	TriageLabels     []string `json:"triage_labels"`
	Note             string   `json:"note"`
}

func status(t *testing.T, h *testkit.Harness) mailboxStatus {
	t.Helper()
	res := h.Call(t, h.Connect(t), "mailbox_status", nil)
	if res.IsError {
		t.Fatalf("mailbox_status returned a tool error: %s", testkit.Text(res))
	}
	var st mailboxStatus
	testkit.Structured(t, res, &st)
	return st
}

func TestStatusReportsAccessAddressesAndExistingTriageLabels(t *testing.T) {
	h := testkit.Start(t)
	h.IMAP.CreateMailbox("Labels/Triage: FYI")
	h.IMAP.CreateMailbox("Labels/Triage: Reply")
	h.IMAP.CreateMailbox("Labels/Personal")
	h.IMAP.CreateMailbox("Folders/Triage: Waiting")

	st := status(t, h)

	if st.Access != "ok" {
		t.Errorf("access = %q, want ok", st.Access)
	}
	if st.PrimaryAddress != testkit.PrimaryAddress {
		t.Errorf("primary_address = %q, want %q", st.PrimaryAddress, testkit.PrimaryAddress)
	}
	if want := []string{testkit.PrimaryAddress, testkit.AliasAddress}; !slices.Equal(st.AllowedAddresses, want) {
		t.Errorf("allowed_addresses = %v, want %v", st.AllowedAddresses, want)
	}
	// Only the fixed Triage labels under Labels/, in their canonical order; a folder that
	// shares a Triage name is not a label.
	if want := []string{"Triage: Reply", "Triage: FYI"}; !slices.Equal(st.TriageLabels, want) {
		t.Errorf("triage_labels = %v, want %v", st.TriageLabels, want)
	}
	if st.Note == "" {
		t.Error("status does not say what an ok access establishes")
	}
}

func TestStatusOnFreshMailboxHasNoTriageLabels(t *testing.T) {
	h := testkit.Start(t)

	st := status(t, h)

	if st.Access != "ok" {
		t.Fatalf("access = %q, want ok", st.Access)
	}
	if len(st.TriageLabels) != 0 {
		t.Errorf("triage_labels = %v, want none", st.TriageLabels)
	}
}

func TestStatusReportsUnreachableBridge(t *testing.T) {
	h := testkit.Start(t)
	h.IMAP.CreateMailbox("Labels/Triage: Seen")
	h.IMAP.Down()

	st := status(t, h)

	if st.Access != "unreachable" {
		t.Errorf("access = %q, want unreachable", st.Access)
	}
	if len(st.TriageLabels) != 0 {
		t.Errorf("triage_labels = %v while Bridge is down, want none", st.TriageLabels)
	}
	if st.PrimaryAddress != testkit.PrimaryAddress {
		t.Errorf("primary_address = %q, want the configured address even when Bridge is down", st.PrimaryAddress)
	}
}

func TestStatusReportsRefusedLogin(t *testing.T) {
	h := testkit.Start(t)
	h.IMAP.SignOut()

	if st := status(t, h); st.Access != "auth_failed" {
		t.Errorf("access = %q, want auth_failed", st.Access)
	}
}

func TestStatusRecoversWhenBridgeReturns(t *testing.T) {
	h := testkit.Start(t)
	h.IMAP.CreateMailbox("Labels/Triage: Waiting")
	if st := status(t, h); st.Access != "ok" {
		t.Fatalf("before outage: access = %q", st.Access)
	}

	h.IMAP.Down()
	if st := status(t, h); st.Access != "unreachable" {
		t.Fatalf("during outage: access = %q", st.Access)
	}

	h.IMAP.Up()
	st := status(t, h)
	if st.Access != "ok" {
		t.Fatalf("after outage: access = %q, want ok", st.Access)
	}
	if want := []string{"Triage: Waiting"}; !slices.Equal(st.TriageLabels, want) {
		t.Errorf("triage_labels after recovery = %v, want %v", st.TriageLabels, want)
	}
}
