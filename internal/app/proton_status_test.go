package app_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/italolelis/proton-mail-mcp/internal/app"
	"github.com/italolelis/proton-mail-mcp/internal/config"
	"github.com/italolelis/proton-mail-mcp/internal/proton"
	"github.com/italolelis/proton-mail-mcp/internal/testkit"
)

func TestProtonStatusReportsAllowedAddressesAndTheTriageLabelsStartupCreated(t *testing.T) {
	h := testkit.StartProton(t)
	if err := h.WaitStartup(t); err != nil {
		t.Fatalf("startup: %v", err)
	}

	st := status(t, h)

	if st.Access != "ok" {
		t.Errorf("access = %q, want ok", st.Access)
	}
	if st.PrimaryAddress != testkit.PrimaryAddress {
		t.Errorf("primary_address = %q, want %q", st.PrimaryAddress, testkit.PrimaryAddress)
	}
	// The account also has testkit.UnlistedAddress; an address the operator did not
	// configure is ignored, never offered as a sender.
	if want := []string{testkit.PrimaryAddress, testkit.AliasAddress}; !slices.Equal(st.AllowedAddresses, want) {
		t.Errorf("allowed_addresses = %v, want %v", st.AllowedAddresses, want)
	}
	if !slices.Equal(st.TriageLabels, mailboxTriageLabels) {
		t.Errorf("triage_labels = %v, want %v", st.TriageLabels, mailboxTriageLabels)
	}
	if st.Note == "" {
		t.Error("status does not say what an ok access establishes")
	}
}

func TestProtonStartupCreatesOnlyMissingTriageLabelsAndLeavesTheOwnersAlone(t *testing.T) {
	account := testkit.NewProtonAccount()
	account.AddLabel("Triage: Reply", proton.KindLabel)
	account.AddLabel("Personal", proton.KindLabel)
	account.AddLabel("Triage: Waiting", proton.KindFolder)
	h := testkit.StartProtonOn(t, account)
	if err := h.WaitStartup(t); err != nil {
		t.Fatalf("startup: %v", err)
	}

	if st := status(t, h); !slices.Equal(st.TriageLabels, mailboxTriageLabels) {
		t.Errorf("triage_labels = %v, want %v", st.TriageLabels, mailboxTriageLabels)
	}
	for name, want := range map[string][]proton.LabelKind{
		"Triage: Reply":   {proton.KindLabel},
		"Triage: Waiting": {proton.KindFolder, proton.KindLabel},
		"Triage: FYI":     {proton.KindLabel},
		"Triage: Seen":    {proton.KindLabel},
		"Personal":        {proton.KindLabel},
	} {
		var got []proton.LabelKind
		for _, l := range account.LabelsNamed(name) {
			got = append(got, l.Kind)
		}
		if !slices.Equal(got, want) {
			t.Errorf("account has %q as %v, want %v", name, got, want)
		}
	}
}

func TestProtonStartupStopsOnAnAllowedAddressTheAccountLacks(t *testing.T) {
	h := testkit.StartProton(t, func(c *config.Config) {
		c.AllowedAddresses = append(c.AllowedAddresses, "typo@example.test")
	})

	err := h.WaitStartup(t)

	if !errors.Is(err, app.ErrAddressNotInAccount) {
		t.Fatalf("startup error = %v, want ErrAddressNotInAccount", err)
	}
	if !strings.Contains(err.Error(), "typo@example.test") {
		t.Errorf("startup error %q does not name the address the operator must fix", err)
	}
}

func TestProtonStartupRetriesUntilProtonIsReachable(t *testing.T) {
	account := testkit.NewProtonAccount()
	account.Down()
	h := testkit.StartProtonOn(t, account)

	h.WaitStartupFailure(t)
	if st := status(t, h); st.Access != "unreachable" || len(st.TriageLabels) != 0 {
		t.Fatalf("while Proton is down: access = %q, triage_labels = %v; want unreachable and none",
			st.Access, st.TriageLabels)
	}
	account.Up()

	if err := h.WaitStartup(t); err != nil {
		t.Fatalf("startup after Proton came back: %v", err)
	}
	st := status(t, h)
	if st.Access != "ok" || !slices.Equal(st.TriageLabels, mailboxTriageLabels) {
		t.Errorf("after startup: access = %q, triage_labels = %v; want ok and %v",
			st.Access, st.TriageLabels, mailboxTriageLabels)
	}
}

func TestProtonStatusReportsSignInNeeded(t *testing.T) {
	h := testkit.StartProton(t)
	if err := h.WaitStartup(t); err != nil {
		t.Fatalf("startup: %v", err)
	}

	h.Proton.SignOut()
	st := status(t, h)

	if st.Access != "sign_in_needed" {
		t.Errorf("access = %q, want sign_in_needed", st.Access)
	}
	if len(st.TriageLabels) != 0 {
		t.Errorf("triage_labels = %v without a session, want none", st.TriageLabels)
	}
	if want := []string{testkit.PrimaryAddress, testkit.AliasAddress}; !slices.Equal(st.AllowedAddresses, want) {
		t.Errorf("allowed_addresses = %v, want the configured %v even without a session", st.AllowedAddresses, want)
	}
}

func TestProtonStatusReportsTheIndexBuildingUntilItsFirstBuildCompletes(t *testing.T) {
	account := testkit.NewProtonAccount()
	account.AddMessage(proton.FullMessage{Message: proton.Message{
		Subject: "Hello", LabelIDs: []string{proton.InboxLabel, proton.AllMailLabel}, Unread: true,
	}})
	account.HoldMetadata()
	h := testkit.StartProtonOn(t, account)

	if st := status(t, h); st.Access != "index_building" {
		t.Errorf("during the first build: access = %q, want index_building", st.Access)
	}
	account.ReleaseMetadata()
	if err := h.WaitStartup(t); err != nil {
		t.Fatalf("startup: %v", err)
	}

	if st := status(t, h); st.Access != "ok" {
		t.Errorf("after the first build: access = %q, want ok", st.Access)
	}
}

func TestProtonStatusRecoversWhenProtonReturns(t *testing.T) {
	h := testkit.StartProton(t)
	if err := h.WaitStartup(t); err != nil {
		t.Fatalf("startup: %v", err)
	}

	h.Proton.Down()
	if st := status(t, h); st.Access != "unreachable" {
		t.Errorf("during outage: access = %q, want unreachable", st.Access)
	}
	h.Proton.Up()
	if st := status(t, h); st.Access != "ok" || !slices.Equal(st.TriageLabels, mailboxTriageLabels) {
		t.Errorf("after outage: access = %q, triage_labels = %v; want ok and all", st.Access, st.TriageLabels)
	}
}
