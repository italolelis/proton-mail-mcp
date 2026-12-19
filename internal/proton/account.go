// Package proton is the port between the Mail server and one Proton account: the only way the
// Mail server reaches Proton (ADR-0002).
//
// It holds domain types, errors and the Account interface; it never imports go-proton-api.
// Two adapters implement Account: the real one on go-proton-api, and an in-memory one for the
// app tests (internal/testkit/protonfake).
package proton

import (
	"context"
	"errors"
	"net/mail"
	"time"
)

// Errors every Account method can wrap. They describe the kind of failure only; their text is
// safe to show an agent.
var (
	// ErrSignInNeeded means the account has no valid session: it was never stored, could not
	// be restored or refreshed, or was revoked. Only the owner's sign-in command fixes it; the
	// Mail server never logs in by itself.
	ErrSignInNeeded = errors.New("Proton sign-in needed")
	// ErrUnavailable means Proton could not be reached or did not answer in time.
	ErrUnavailable = errors.New("Proton unreachable")
	// ErrNotFound means the message, draft or label does not exist in the account.
	ErrNotFound = errors.New("not found in the Proton account")
)

// Account is one signed-in Proton account. Every method may wrap ErrSignInNeeded or
// ErrUnavailable; each documents its other errors.
type Account interface {
	// Addresses lists the account's own email addresses.
	Addresses(ctx context.Context) ([]Address, error)

	// Labels lists the account's labels, folders and system locations.
	Labels(ctx context.Context) ([]Label, error)
	// CreateLabel creates a label (never a folder) named name at the top level and returns it.
	CreateLabel(ctx context.Context, name string) (Label, error)
	// LabelMessages adds the label labelID to every message in messageIDs in one request,
	// leaving their location and other labels as they are. Messages that already carry it are
	// not an error; ErrNotFound if the label or a message does not exist.
	LabelMessages(ctx context.Context, labelID string, messageIDs []string) error

	// MessagePage returns page number page (from 0) of the account's message metadata,
	// newest first, size messages at most. A page shorter than size is the last one.
	MessagePage(ctx context.Context, page, size int) ([]Message, error)
	// Message returns the metadata of one message; ErrNotFound if the account lacks it.
	Message(ctx context.Context, id string) (Message, error)
	// FetchMessage fetches one message and decrypts its body; ErrNotFound if the account
	// lacks it.
	FetchMessage(ctx context.Context, id string) (FullMessage, error)

	// LatestEventID is the ID of the account's newest event: where to start following
	// changes after reading the metadata pages.
	LatestEventID(ctx context.Context) (string, error)
	// EventsSince returns the changes after event since, up to some batch size.
	EventsSince(ctx context.Context, since string) (Events, error)

	// CreateDraft creates a draft. With a ParentID and an Action it is a reply that Proton
	// places in the parent's conversation.
	CreateDraft(ctx context.Context, d Draft) (Message, error)
	// UpdateDraft changes the draft id in place; ErrNotFound if the account has no such
	// draft. The draft's parent and action stay as they were created.
	UpdateDraft(ctx context.Context, id string, d Draft) (Message, error)
}

// Address is one of the account's own addresses.
type Address struct {
	ID string
	// Email is lower-cased.
	Email string
}

// LabelKind says what a Proton label is.
type LabelKind int

// Label kinds.
const (
	// KindLabel is a user label: a message can carry several.
	KindLabel LabelKind = iota + 1
	// KindFolder is a user folder: a message is in at most one.
	KindFolder
	// KindSystem is one of Proton's own locations, such as Inbox or Sent.
	KindSystem
)

// Label is a Proton label, folder or system location.
type Label struct {
	ID   string
	Name string
	Kind LabelKind
}

// IsLabelNamed reports whether l is a user label called name: a folder or system location of
// that name is not one.
func (l Label) IsLabelNamed(name string) bool { return l.Kind == KindLabel && l.Name == name }

// Proton's fixed system label IDs that the Mail server relies on.
const (
	InboxLabel     = "0"
	AllDraftsLabel = "1"
	AllSentLabel   = "2"
	TrashLabel     = "3"
	SpamLabel      = "4"
	AllMailLabel   = "5"
	ArchiveLabel   = "6"
	SentLabel      = "7"
	DraftsLabel    = "8"
)

// Message is one message's metadata, as listed: everything but the body.
type Message struct {
	ID string
	// ConversationID is Proton's conversation: the Mail server's Thread.
	ConversationID string
	// AddressID is the account address the message belongs to.
	AddressID string
	// LabelIDs are its location and labels, system ones included.
	LabelIDs []string
	// ExternalID is the RFC 5322 Message-ID without angle brackets; on a draft the Mail
	// server made, it carries the Server draft marker.
	ExternalID string
	Subject    string
	From       mail.Address
	To         []mail.Address
	CC         []mail.Address
	BCC        []mail.Address
	ReplyTo    []mail.Address
	Time       time.Time
	Unread     bool
	// Draft is set for a draft, Sent for a message the account sent.
	Draft bool
	Sent  bool
}

// FullMessage is a message with its decrypted body.
type FullMessage struct {
	Message
	// MIMEType is the body's type: text/plain or text/html.
	MIMEType string
	Body     string
	// Attachments are the message's attachments as Proton lists them, content left out.
	Attachments []Attachment
}

// Attachment is one attachment's metadata. Name and MIMEType are untrusted data.
type Attachment struct {
	Name     string
	MIMEType string
	// Size is the decoded size in bytes.
	Size int64
	// Inline is set for a part the body displays in place, such as an embedded image.
	Inline bool
}

// ChangeKind is what an event did to a message or label.
type ChangeKind int

// Change kinds.
const (
	Created ChangeKind = iota + 1
	Updated
	Deleted
)

// MessageChange is one message changed by an event. Message is empty for Deleted.
type MessageChange struct {
	Kind    ChangeKind
	ID      string
	Message Message
}

// LabelChange is one label changed by an event. Label is empty for Deleted.
type LabelChange struct {
	Kind  ChangeKind
	ID    string
	Label Label
}

// Events is one batch of changes after an event ID.
type Events struct {
	// Next is the event ID to ask for changes after this batch.
	Next string
	// More means further changes are pending after Next.
	More bool
	// Refresh means Proton asks the client to reload everything: the changes are not
	// enough to bring a copy of the metadata up to date.
	Refresh  bool
	Messages []MessageChange
	Labels   []LabelChange
}

// DraftAction is how a draft relates to its parent message.
type DraftAction int

// Draft actions.
const (
	// NoAction is a New draft: it starts its own conversation.
	NoAction DraftAction = iota
	Reply
	ReplyAll
	Forward
)

// Draft is the content of a draft to create or update.
type Draft struct {
	// AddressID is the account address it is sent from.
	AddressID string
	From      mail.Address
	To        []mail.Address
	CC        []mail.Address
	BCC       []mail.Address
	Subject   string
	// Body is plain text.
	Body string
	// ExternalID becomes the draft's Message-ID: bare, without angle brackets, because
	// Proton refuses them.
	ExternalID string
	// ParentID and Action make it a reply placed in the parent's conversation. Both are
	// set only at creation.
	ParentID string
	Action   DraftAction
}
