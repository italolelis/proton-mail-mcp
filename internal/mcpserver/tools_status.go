package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/italolelis/proton-mail-mcp/internal/access"
	"github.com/italolelis/proton-mail-mcp/internal/audit"
	"github.com/italolelis/proton-mail-mcp/internal/mailbox"
)

type statusIn struct{}

type statusOut struct {
	Access           string   `json:"access" jsonschema:"mailbox access: ok, unreachable, auth_failed or error"`
	PrimaryAddress   string   `json:"primary_address" jsonschema:"the mailbox owner's default sender address"`
	AllowedAddresses []string `json:"allowed_addresses" jsonschema:"the owner's addresses a draft may be sent from"`
	TriageLabels     []string `json:"triage_labels" jsonschema:"Triage labels that exist in the mailbox"`
	Note             string   `json:"note" jsonschema:"what the access state establishes"`
}

func registerStatus(ts *toolset) {
	addTool(ts, &mcp.Tool{
		Name: "mailbox_status",
		Description: "Report whether the mailbox can be used now, the owner's trusted addresses, " +
			"and which Triage labels exist. Call it before starting triage.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ statusIn) (*mcp.CallToolResult, statusOut, error) {
		a := ts.deps.Access.Assess(ctx)
		out := statusOut{
			Access:           string(a.State),
			PrimaryAddress:   ts.deps.Config.PrimaryAddress,
			AllowedAddresses: ts.deps.Config.AllowedAddresses,
			TriageLabels:     mailbox.ExistingTriageLabels(a.Folders),
			Note:             access.Note,
		}
		if !a.Usable() {
			audit.SetOutcome(ctx, audit.BackendUnavailable)
		}
		return nil, out, nil
	})
}
