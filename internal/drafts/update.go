package drafts

import (
	"cmp"
	"context"
	"errors"
	netmail "net/mail"
	"slices"
	"strings"

	"github.com/emersion/go-message/mail"

	"github.com/italolelis/proton-mail-mcp/internal/proton"
)

// Update is what an agent asks to change in a Server draft. A nil list or empty subject keeps the
// current value; the body is always replaced.
type Update struct {
	ID      string
	To      []string
	Cc      []string
	Bcc     []string
	Subject string
	Body    string
}

// DraftFinder finds the account's drafts by ExternalID: the Thread index.
type DraftFinder interface {
	// Drafts returns the drafts, Trash left out, whose ExternalID match accepts.
	Drafts(ctx context.Context, match func(externalID string) bool) ([]proton.Message, error)
}

// Update changes the Server draft named by req.ID in place. Proton keeps one draft and
// rewrites it, so no older version is left to move to Trash. Every call proves ownership
// afresh: it finds the draft whose ExternalID verifies as req.ID's marker, then reads that
// draft back from the account and checks the marker again before writing. The new version's
// ExternalID carries the same draft ID with a fresh stamp of its content. It takes one unit of
// the draft write budget. Updates run one at a time.
func (s *Service) Update(ctx context.Context, req Update) (Draft, error) {
	marker, err := s.codec.Verify(req.ID)
	if err != nil || marker.ID != strings.TrimSpace(req.ID) {
		return Draft{}, ErrNotServerDraft
	}
	if marker.Kind == Reply && (req.To != nil || req.Cc != nil || req.Bcc != nil || req.Subject != "") {
		return Draft{}, invalid("a Reply draft accepts only a new body")
	}
	s.updateMu.Lock()
	defer s.updateMu.Unlock()

	cur, err := s.current(ctx, marker.ID)
	if err != nil {
		return Draft{}, err
	}
	from := cur.From
	env := envelope{from: &from, subject: cmp.Or(req.Subject, cur.Subject)}
	if env.to, err = keepOr("to", req.To, cur.To, 1); err != nil {
		return Draft{}, err
	}
	if env.cc, err = keepOr("cc", req.Cc, cur.CC, 0); err != nil {
		return Draft{}, err
	}
	if env.bcc, err = keepOr("bcc", req.Bcc, cur.BCC, 0); err != nil {
		return Draft{}, err
	}
	if err := env.validate(); err != nil {
		return Draft{}, err
	}
	if err := checkBody(req.Body); err != nil {
		return Draft{}, err
	}
	return s.save(ctx, marker, env, req.Body, func(d proton.Draft) (proton.Message, error) {
		d.AddressID = cur.AddressID
		m, err := s.account.UpdateDraft(ctx, cur.ID, d)
		if errors.Is(err, proton.ErrNotFound) {
			return m, ErrNotFound
		}
		return m, err
	})
}

// current is the one draft in the account carrying the marker id, as the account holds it
// now. ErrNotFound when no draft carries it, or the draft stopped being one, ErrAmbiguous when
// several do.
func (s *Service) current(ctx context.Context, id string) (proton.Message, error) {
	ours := func(externalID string) bool {
		m, err := s.codec.Verify(externalID)
		return err == nil && m.ID == id
	}
	found, err := s.drafts.Drafts(ctx, ours)
	if err != nil {
		return proton.Message{}, err
	}
	switch len(found) {
	case 0:
		return proton.Message{}, ErrNotFound
	case 1:
	default:
		return proton.Message{}, ErrAmbiguous
	}
	// The index trails the account by whatever Proton's events have not yet said; the
	// account itself decides.
	live, err := s.account.Message(ctx, found[0].ID)
	if errors.Is(err, proton.ErrNotFound) {
		return proton.Message{}, ErrNotFound
	}
	if err != nil {
		return proton.Message{}, err
	}
	if !live.Draft || slices.Contains(live.LabelIDs, proton.TrashLabel) || !ours(live.ExternalID) {
		return proton.Message{}, ErrNotFound
	}
	return live, nil
}

// keepOr is the requested list, validated, when the agent sent one, else current.
func keepOr(field string, requested []string, current []netmail.Address, min int) ([]*mail.Address, error) {
	if requested == nil {
		return pointers(current), nil
	}
	return addressList(field, requested, min)
}
