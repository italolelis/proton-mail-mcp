package drafts

import (
	"context"
	netmail "net/mail"
	"strings"

	"github.com/emersion/go-message/mail"

	"github.com/italolelis/proton-mail-mcp/internal/proton"
	"github.com/italolelis/proton-mail-mcp/internal/quota"
)

// ProtonService creates Server drafts in a Proton account, on the Proton backend (ADR-0002).
//
// A draft's ownership travels with it, as on Bridge: its ExternalID (the Message-ID Proton
// gives it) is the stamped marker, written bare because Proton refuses angle brackets. No
// record of draft IDs is kept; the live spike (#15) showed the ExternalID survives as written.
type ProtonService struct {
	account    proton.Account
	codec      Codec
	budget     quota.Budget
	identities Identities
}

// NewProtonService returns a ProtonService writing to account.
func NewProtonService(account proton.Account, codec Codec, budget quota.Budget, ids Identities) *ProtonService {
	return &ProtonService{account: account, codec: codec, budget: budget, identities: ids}
}

// CreateNew validates req, takes one unit of the draft write budget and creates the New draft,
// with no parent, from req's sender. A draft Proton saved otherwise than asked returns an
// *UnverifiedError naming it.
func (s *ProtonService) CreateNew(ctx context.Context, req NewDraft) (Draft, error) {
	from, err := s.identities.sender(req.From)
	if err != nil {
		return Draft{}, err
	}
	env, err := newEnvelope(from, req.To, req.Cc, req.Bcc, req.Subject)
	if err != nil {
		return Draft{}, err
	}
	return s.create(ctx, New, env, req.Body, "", proton.NoAction)
}

// create is the one path that saves a Server draft in the account: a fresh marker of kind,
// stamped with env and body, as the draft's ExternalID.
func (s *ProtonService) create(ctx context.Context, kind Kind, env envelope, body, parentID string,
	action proton.DraftAction,
) (Draft, error) {
	if err := checkBody(body); err != nil {
		return Draft{}, err
	}
	addressID, err := s.addressID(ctx, env.from.Address)
	if err != nil {
		return Draft{}, err
	}
	marker := s.codec.Mint(kind)
	marker.Stamp = s.codec.stamp(marker.ID, env, body)
	if !s.budget.Take() {
		return Draft{}, ErrLimit
	}
	m, err := s.account.CreateDraft(ctx, proton.Draft{
		AddressID:  addressID,
		From:       *env.from,
		To:         values(env.to),
		CC:         values(env.cc),
		BCC:        values(env.bcc),
		Subject:    env.subject,
		Body:       body,
		ExternalID: marker.MessageID(domainOf(s.identities.Primary)),
		ParentID:   parentID,
		Action:     action,
	})
	if err != nil {
		return Draft{}, err
	}
	got, err := s.codec.Verify(m.ExternalID)
	if err != nil || got.ID != marker.ID || !m.Draft || !strings.EqualFold(m.From.Address, env.from.Address) {
		return Draft{}, &UnverifiedError{ID: marker.ID}
	}
	return Draft{
		Marker: got, From: strings.ToLower(m.From.Address),
		To: bare(m.To), Cc: bare(m.CC), Bcc: bare(m.BCC),
		Subject: m.Subject, Unsent: m.Draft, Intact: true,
	}, nil
}

// addressID is the ID of the account address email. The allowed addresses were checked
// against the account's at startup, so a miss means the account changed since.
func (s *ProtonService) addressID(ctx context.Context, email string) (string, error) {
	addrs, err := s.account.Addresses(ctx)
	if err != nil {
		return "", err
	}
	for _, a := range addrs {
		if strings.EqualFold(a.Email, email) {
			return a.ID, nil
		}
	}
	return "", ErrSenderNotAllowed
}

func values(as []*mail.Address) []netmail.Address {
	out := make([]netmail.Address, 0, len(as))
	for _, a := range as {
		out = append(out, *a)
	}
	return out
}

// bare is as's addresses, lower-cased, without display names.
func bare(as []netmail.Address) []string {
	out := []string{}
	for _, a := range as {
		out = append(out, strings.ToLower(a.Address))
	}
	return out
}
