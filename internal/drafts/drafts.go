package drafts

import "errors"

// Errors of resolving and saving Server drafts. Their text is safe to show an agent.
var (
	// ErrLimit means the hourly draft write budget is spent.
	ErrLimit = errors.New("hourly draft write limit reached")
	// ErrNotFound means no draft in the account carries the draft ID.
	ErrNotFound = errors.New("draft not found in Drafts")
	// ErrAmbiguous means several drafts carry the same draft ID.
	ErrAmbiguous = errors.New("several drafts carry this draft ID")
	// ErrNotVerified means the draft was saved but Proton's answer did not show the requested
	// draft; it may exist in Drafts in a changed form.
	ErrNotVerified = errors.New("draft was saved but could not be verified")
)

// UnverifiedError is ErrNotVerified for a draft that was saved: ID is its draft ID, so an
// agent can still revise the draft and the owner can find it. Its text is safe to show an agent.
type UnverifiedError struct{ ID string }

func (e *UnverifiedError) Error() string { return ErrNotVerified.Error() }
func (e *UnverifiedError) Unwrap() error { return ErrNotVerified }

// Draft is a Server draft as Proton saved it.
type Draft struct {
	Marker
	From    string
	To      []string
	Cc      []string
	Bcc     []string
	Subject string
	// Unsent reports that Proton holds it as an unsent draft.
	Unsent bool
}

// Identities are the mailbox owner's trusted sender addresses.
type Identities struct {
	Primary string
	Allowed []string
}
