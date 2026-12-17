package drafts

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"

	"github.com/emersion/go-message"
	"github.com/emersion/go-message/mail"
	"github.com/emersion/go-message/textproto"

	"github.com/italolelis/proton-mail-mcp/internal/mailbox"
	"github.com/italolelis/proton-mail-mcp/internal/quota"
)

// Errors of resolving and saving Server drafts. Their text is safe to show an agent.
var (
	// ErrLimit means the hourly draft write budget is spent.
	ErrLimit = errors.New("hourly draft write limit reached")
	// ErrNotFound means no current item in Drafts carries the draft ID.
	ErrNotFound = errors.New("draft not found in Drafts")
	// ErrConflict means Drafts holds several versions of a draft and at least one of them was
	// changed outside the Mail server, so none can safely be replaced.
	ErrConflict = errors.New("several versions of this draft are in Drafts and one was edited outside this server; " +
		"nothing was changed")
	// ErrAmbiguous means several items in Drafts carry the same draft ID.
	ErrAmbiguous = errors.New("several drafts carry this draft ID")
	// ErrNotVerified means the draft was appended but reading it back did not show the
	// requested draft; it may exist in Drafts in a changed form.
	ErrNotVerified = errors.New("draft was saved but could not be verified")
)

// UnverifiedError is ErrNotVerified for a draft that was appended: ID is its draft ID, so an
// agent can still revise the draft and the owner can find it. Its text is safe to show an agent.
type UnverifiedError struct{ ID string }

func (e *UnverifiedError) Error() string { return ErrNotVerified.Error() }
func (e *UnverifiedError) Unwrap() error { return ErrNotVerified }

// Draft is a Server draft as it currently stands in Drafts.
type Draft struct {
	Marker
	// UID is the item's UID in Drafts for this connection epoch; never persist it.
	UID uint32
	// UIDValidity is Drafts' UIDVALIDITY when UID was read.
	UIDValidity uint32
	From        string
	To          []string
	Cc          []string
	Bcc         []string
	Subject     string
	// InReplyTo and References are the reply headers, when the item still carries them; stock
	// Bridge drops both.
	InReplyTo  string
	References []string
	// Unsent reports that the item carries the \Draft flag.
	Unsent bool
	// Intact reports that the item's content still matches the stamp the Mail server wrote
	// into its Message-ID: nobody changed this version since the server saved it.
	Intact bool
}

// Service creates and resolves Server drafts in one mailbox.
type Service struct {
	store      mailbox.DraftStore
	codec      Codec
	budget     quota.Budget
	identities Identities
	// updateMu serialises Update, so concurrent replacements of one draft cannot both trash
	// the same version or leave two current ones.
	updateMu sync.Mutex
}

// Identities are the mailbox owner's trusted sender addresses.
type Identities struct {
	Primary string
	Allowed []string
}

// NewService returns a Service writing through store.
func NewService(store mailbox.DraftStore, codec Codec, budget quota.Budget, ids Identities) *Service {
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
	found, err := s.items(ctx, want.ID)
	if err != nil {
		return Draft{}, err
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

// items are the items in Drafts whose own Message-ID verifies as the marker id, in UID order.
func (s *Service) items(ctx context.Context, id string) ([]Draft, error) {
	stored, err := s.store.FindDrafts(ctx, id)
	if err != nil {
		return nil, err
	}
	var found []Draft
	for _, it := range stored {
		d, err := s.parse(it)
		if err != nil || d.ID != id {
			continue
		}
		found = append(found, d)
	}
	slices.SortFunc(found, func(a, b Draft) int { return cmp.Compare(a.UID, b.UID) })
	return found, nil
}

// parse reads an item, verifies its own Message-ID and checks its content against its stamp.
func (s *Service) parse(it mailbox.StoredDraft) (Draft, error) {
	th, err := textproto.ReadHeader(bufio.NewReader(bytes.NewReader(it.Message)))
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
	d := Draft{Marker: m, UID: it.UID, UIDValidity: it.UIDValidity, Unsent: slices.Contains(it.Flags, mailbox.FlagDraft)}
	if from := addresses(h, "From"); len(from) > 0 {
		d.From = from[0]
	}
	d.To, d.Cc, d.Bcc = addresses(h, "To"), addresses(h, "Cc"), addresses(h, "Bcc")
	d.Subject, _ = h.Subject()
	if ids, err := h.MsgIDList("In-Reply-To"); err == nil && len(ids) > 0 {
		d.InReplyTo = ids[0]
	}
	refs, _ := h.MsgIDList("References")
	for _, r := range refs {
		// Bridge adds its own Proton message ID to References; it is not a real Message-ID.
		if !strings.HasSuffix(r, "@protonmail.internalid") {
			d.References = append(d.References, r)
		}
	}
	if body, ok := plainBody(it.Message); ok && m.Stamp != "" && len(it.Message) < mailbox.MaxStoredDraftBytes {
		env := envelope{from: &mail.Address{Address: d.From}, subject: d.Subject,
			to: asAddresses(d.To), cc: asAddresses(d.Cc), bcc: asAddresses(d.Bcc)}
		d.Intact = hmac.Equal([]byte(m.Stamp), []byte(s.codec.stamp(m.ID, env, body)))
	}
	return d, nil
}

// plainBody is the decoded text of msg's first text/plain part.
func plainBody(msg []byte) (string, bool) {
	r, err := mail.CreateReader(bytes.NewReader(msg))
	if err != nil {
		return "", false
	}
	for {
		p, err := r.NextPart()
		if err != nil {
			return "", false
		}
		if h, ok := p.Header.(*mail.InlineHeader); ok {
			if ct, _, _ := h.ContentType(); ct == "text/plain" || ct == "" {
				b, err := io.ReadAll(io.LimitReader(p.Body, mailbox.MaxStoredDraftBytes))
				return string(b), err == nil
			}
		}
	}
}

func asAddresses(list []string) []*mail.Address {
	out := make([]*mail.Address, 0, len(list))
	for _, a := range list {
		out = append(out, &mail.Address{Address: a})
	}
	return out
}

func addresses(h mail.Header, field string) []string {
	list, _ := h.AddressList(field)
	out := []string{}
	for _, a := range list {
		out = append(out, strings.ToLower(a.Address))
	}
	return out
}
