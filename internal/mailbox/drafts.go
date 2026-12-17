package mailbox

import (
	"context"
	"errors"
)

// DraftsMailbox is the mailbox Bridge exposes for Proton drafts (special use \Drafts). It is the
// only destination for draft writes.
const DraftsMailbox = "Drafts"

// TrashMailbox is the mailbox Bridge exposes for Proton's Trash (special use \Trash). Replacing
// a Server draft is the only write that moves anything there.
const TrashMailbox = "Trash"

// FlagDraft is the IMAP flag of an unsent draft.
const FlagDraft = `\Draft`

// StoredDraft is one item in DraftsMailbox, read without changing its flags.
type StoredDraft struct {
	// UID identifies the item in DraftsMailbox for the current connection epoch only: Bridge
	// may renumber after a resync, so never persist it.
	UID uint32
	// UIDValidity is DraftsMailbox's UIDVALIDITY when UID was read; UID means nothing under
	// another.
	UIDValidity uint32
	// Flags are the item's IMAP flags, such as `\Draft`.
	Flags []string
	// Message is the item's raw RFC 5322 message, cut after MaxStoredDraftBytes.
	Message []byte
}

// MaxStoredDraftBytes bounds how much of one item in DraftsMailbox FindDrafts reads. A Server
// draft is far smaller; an item cut at the bound cannot match its content stamp.
const MaxStoredDraftBytes = 1 << 20

// ErrRenumbered means a mailbox's UIDVALIDITY changed since its UIDs were read, so they may name
// other messages now. Nothing was changed.
var ErrRenumbered = errors.New("mailbox was renumbered since it was read")

// DraftSelection names items found in DraftsMailbox, for a write that must touch only them.
type DraftSelection struct {
	// Fragment is what each item's Message-ID must still contain, such as a draft marker.
	Fragment string
	// UIDValidity and UIDs are as FindDrafts returned them.
	UIDValidity uint32
	UIDs        []uint32
}

// DraftStore writes and finds items in DraftsMailbox. Errors wrap ErrUnavailable or ErrAuth
// when the mailbox cannot be used at all.
type DraftStore interface {
	// AppendDraft saves raw (an RFC 5322 message with CRLF line endings) in DraftsMailbox as
	// an unsent draft.
	AppendDraft(ctx context.Context, raw []byte) error
	// FindDrafts returns the items in DraftsMailbox whose Message-ID header contains fragment,
	// each read up to MaxStoredDraftBytes.
	FindDrafts(ctx context.Context, fragment string) ([]StoredDraft, error)
	// TrashDrafts moves the selected items from DraftsMailbox to TrashMailbox. It re-checks the
	// selection on the connection that moves them: if DraftsMailbox's UIDVALIDITY changed it
	// returns ErrRenumbered and moves nothing; otherwise it moves only the selected UIDs whose
	// Message-ID still contains sel.Fragment.
	TrashDrafts(ctx context.Context, sel DraftSelection) error
}
