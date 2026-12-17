package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/italolelis/proton-mail-mcp/internal/audit"
	"github.com/italolelis/proton-mail-mcp/internal/drafts"
)

type updateDraftIn struct {
	DraftID string   `json:"draft_id" jsonschema:"a draft_id returned by create_draft, save_reply_draft or update_draft"`
	Body    string   `json:"body" jsonschema:"the complete new plain-text body"`
	To      []string `json:"to,omitempty" jsonschema:"New drafts only: replacement recipient addresses; omit to keep"`
	Cc      []string `json:"cc,omitempty" jsonschema:"New drafts only: replacement carbon-copy addresses; omit to keep, [] to clear"`
	Bcc     []string `json:"bcc,omitempty" jsonschema:"New drafts only: replacement blind carbon-copy addresses; omit to keep, [] to clear"`
	Subject string   `json:"subject,omitempty" jsonschema:"New drafts only: replacement one-line subject; omit to keep"`
}

func registerUpdateDraft(ts *toolset) {
	svc := draftService(ts.deps)
	addTool(ts, &mcp.Tool{
		Name: "update_draft",
		Description: "Replace a Server draft (a draft this server saved) with a revised version; the draft_id stays the same. " +
			"A Reply draft accepts only a new body; a New draft also accepts to, cc, bcc and subject. " +
			"The revision is saved and verified before the previous version moves to Trash, so a failure always " +
			"leaves a usable draft; repeating a failed update is safe. Drafts this server did not create are never " +
			"changed. Each call counts toward the hourly draft write limit. Until the operator has verified the Bridge " +
			"round trip, replacement is disabled and every call is refused.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in updateDraftIn) (*mcp.CallToolResult, draftOut, error) {
		if !ts.deps.Config.DraftReplacement {
			return nil, draftOut{}, toolError(ctx, audit.Forbidden, "draft replacement disabled until the Bridge round "+
				"trip is verified; the operator enables it with MAIL_MCP_DRAFT_REPLACEMENT=enabled")
		}
		d, err := svc.Update(ctx, drafts.Update{
			ID: in.DraftID, To: in.To, Cc: in.Cc, Bcc: in.Bcc, Subject: in.Subject, Body: in.Body,
		})
		if err != nil {
			return nil, draftOut{}, draftError(ctx, err)
		}
		return nil, toDraftOut(d), nil
	})
}
