package mcpserver

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/italolelis/proton-mail-mcp/internal/audit"
	"github.com/italolelis/proton-mail-mcp/internal/threads"
)

type saveReplyDraftIn struct {
	ThreadID string `json:"thread_id" jsonschema:"a thread_id returned by list_threads"`
	Body     string `json:"body" jsonschema:"plain-text reply body"`
	ReplyAll bool   `json:"reply_all,omitempty" jsonschema:"also CC the Thread's other participants; default false"`
}

func registerSaveReplyDraft(ts *toolset) {
	svc := draftService(ts.deps)
	found := threads.New(ts.deps.Mailbox, ts.deps.Config.AllowedAddresses)
	addTool(ts, &mcp.Tool{
		Name: "save_reply_draft",
		Description: "Save an unsent Reply draft to a Thread in Drafts for the owner to review. It is never sent. " +
			"The server answers the Thread's last incoming message: it writes to that message's Reply-To (else From), " +
			"sends from the owner address that received it and uses one \"Re:\" subject prefix. reply_all adds the " +
			"Thread's other participants as CC, never the owner's addresses. Each call counts toward the hourly " +
			"draft write limit. Proton Mail may show the draft apart from the original conversation.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in saveReplyDraftIn) (*mcp.CallToolResult, draftOut, error) {
		t, err := found.Find(ctx, in.ThreadID)
		switch {
		case errors.Is(err, threads.ErrInvalidID):
			return nil, draftOut{}, toolError(ctx, audit.InvalidInput, "invalid thread_id")
		case errors.Is(err, threads.ErrNotFound):
			return nil, draftOut{}, toolError(ctx, audit.NotFound, "thread not found")
		case err != nil:
			return nil, draftOut{}, draftError(ctx, err)
		}
		audit.SetThreadID(ctx, t.ID)
		d, err := svc.CreateReply(ctx, t, in.Body, in.ReplyAll)
		if err != nil {
			return nil, draftOut{}, draftError(ctx, err)
		}
		return nil, toDraftOut(d), nil
	})
}
