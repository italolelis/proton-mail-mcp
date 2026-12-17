package drafts

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/emersion/go-message"
	"github.com/emersion/go-message/mail"
	"github.com/emersion/go-message/textproto"

	"github.com/italolelis/proton-mail-mcp/internal/mailbox"
)

// Errors of resolving and saving Server drafts. Their text is safe to show an agent.
var (
	// ErrLimit means the hourly draft write budget is spent.
	ErrLimit = errors.New("hourly draft write limit reached")
	// ErrNotFound means no current item in Drafts carries the draft ID.
	ErrNotFound = errors.New("draft not found in Drafts")
	// ErrAmbiguous means several items in Drafts carry the same draft ID.
	ErrAmbiguous = errors.New("several drafts carry this draft ID")
	// ErrNotVerified means the draft was appended but reading it back did not show the
	// requested draft; it may exist in Drafts in a changed form.
	ErrNotVerified = errors.New("draft was saved but could not be verified")
)

// Draft is a Server draft as it currently stands in Drafts.
type Draft struct {
	Marker
	// UID is the item's UID in Drafts for this connection epoch; never persist it.
	UID     uint32
	From    string
	To      []string
	Cc      []string
	Bcc     []string
	Subject string
	// Unsent reports that the item carries the \Draft flag.
	Unsent bool
}

// Service creates and resolves Server drafts in one mailbox.
type Service struct {
	store      mailbox.DraftStore
	codec      Codec
	budget     Budget
	identities Identities
}

// Identities are the mailbox owner's trusted sender addresses.
type Identities struct {
	Primary string
	Allowed []string
}

// NewService returns a Service writing through store.
func NewService(store mailbox.DraftStore, codec Codec, budget Budget, ids Identities) *Service {
	return &Service{store: store, codec: codec, budget: budget, identities: ids}
}

// Resolve finds the current item in Drafts for a draft ID and proves the Mail server made it:
// the item's own Message-ID must be a marker minted with this server's secret and equal to id.
// It returns ErrNotServerDraft for an ID that is not such a marker, ErrNotFound when no item
// carries it, and ErrAmbiguous when several do.
func (s *Service) Resolve(ctx context.Context, id string) (Draft, error) {
	want, err := s.codec.Verify(id)
	if err != nil || want.ID != strings.TrimSpace(id) {
		return Draft{}, ErrNotServerDraft
	}
	items, err := s.store.FindDrafts(ctx, want.ID)
	if err != nil {
		return Draft{}, err
	}
	var found []Draft
	for _, it := range items {
		d, err := s.parse(it)
		if err != nil || d.ID != want.ID {
			continue
		}
		found = append(found, d)
	}
	switch len(found) {
	case 0:
		return Draft{}, ErrNotFound
	case 1:
		return found[0], nil
	default:
		return Draft{}, ErrAmbiguous
	}
}

// parse reads an item's header and verifies its own Message-ID.
func (s *Service) parse(it mailbox.StoredDraft) (Draft, error) {
	th, err := textproto.ReadHeader(bufio.NewReader(bytes.NewReader(it.Header)))
	if err != nil {
		return Draft{}, err
	}
	h := mail.Header{Header: message.Header{Header: th}}
	mid, err := h.MessageID()
	if err != nil {
		return Draft{}, err
	}
	m, err := s.codec.Verify(mid)
	if err != nil {
		return Draft{}, err
	}
	d := Draft{Marker: m, UID: it.UID, Unsent: slices.Contains(it.Flags, mailbox.FlagDraft)}
	if from := addresses(h, "From"); len(from) > 0 {
		d.From = from[0]
	}
	d.To, d.Cc, d.Bcc = addresses(h, "To"), addresses(h, "Cc"), addresses(h, "Bcc")
	d.Subject, _ = h.Subject()
	return d, nil
}

func addresses(h mail.Header, field string) []string {
	list, _ := h.AddressList(field)
	out := []string{}
	for _, a := range list {
		out = append(out, strings.ToLower(a.Address))
	}
	return out
}
