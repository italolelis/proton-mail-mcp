package app_test

import (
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
