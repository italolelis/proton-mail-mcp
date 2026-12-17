package drafts

import (
	"context"
	"errors"
	"slices"

	"github.com/emersion/go-message/mail"
)

// envelope is everything a Server draft's header holds besides its Message-ID: its sender,
// recipients, subject and, for a Reply draft, the reply headers.
type envelope struct {
	from        *mail.Address
	to, cc, bcc []*mail.Address
	subject     string
	inReplyTo   string
	references  []string
}

// newEnvelope parses the recipient lists an agent sent and validates the result.
func newEnvelope(from *mail.Address, to, cc, bcc []string, subject string) (envelope, error) {
	env := envelope{from: from, subject: subject}
	var err error
	if env.to, err = addressList("to", to, 1); err != nil {
		return envelope{}, err
	}
	if env.cc, err = addressList("cc", cc, 0); err != nil {
		return envelope{}, err
	}
	if env.bcc, err = addressList("bcc", bcc, 0); err != nil {
		return envelope{}, err
	}
	return env, env.validate()
}

// validate checks the bounds every Server draft keeps, however its envelope was built.
func (e envelope) validate() error {
	if len(e.to)+len(e.cc)+len(e.bcc) > MaxRecipients {
		return invalid("too many recipients")
	}
	return checkSubject(e.subject)
}

// write is the one path that saves a Server draft. It validates body, takes one unit of the
// draft write budget, appends the draft carrying marker and verifies it: the one item carrying
// marker that is not among before must be the unsent draft of marker's kind from env's sender.
// When that item reads back otherwise, the error is an *unverified naming it.
func (s *Service) write(ctx context.Context, marker Marker, env envelope, body string, before []Draft) (Draft, error) {
	if err := checkBody(body); err != nil {
		return Draft{}, err
	}
	marker.Stamp = s.codec.stamp(marker.ID, env, body)
	raw, err := buildMIME(marker.MessageID(domainOf(s.identities.Primary)), env, body)
	if err != nil {
		return Draft{}, invalid("draft could not be encoded")
	}
	if !s.budget.Take() {
		return Draft{}, ErrLimit
	}
	if err := s.store.AppendDraft(ctx, raw); err != nil {
		return Draft{}, err
	}
	return s.appended(ctx, marker, before, env.from.Address)
}

// create writes a new Server draft carrying a fresh marker of kind. A draft that was appended
// but did not verify returns an *UnverifiedError naming it.
func (s *Service) create(ctx context.Context, kind Kind, env envelope, body string) (Draft, error) {
	marker := s.codec.Mint(kind)
	d, err := s.write(ctx, marker, env, body, nil)
	if errors.Is(err, ErrNotVerified) {
		return Draft{}, &UnverifiedError{ID: marker.ID}
	}
	return d, err
}

// appended finds the one item carrying marker that is not among before and checks it is the
// unsent draft of marker's kind from sender.
func (s *Service) appended(ctx context.Context, marker Marker, before []Draft, sender string) (Draft, error) {
	after, err := s.items(ctx, marker.ID)
	if err != nil {
		return Draft{}, err
	}
	var fresh []Draft
	for _, d := range after {
		if len(before) > 0 && d.UIDValidity != before[0].UIDValidity {
			// Drafts was renumbered between the reads, so UIDs cannot tell old from new.
			return Draft{}, ErrNotVerified
		}
		if !slices.ContainsFunc(before, func(b Draft) bool { return b.UID == d.UID }) {
			fresh = append(fresh, d)
		}
	}
	if len(fresh) != 1 {
		return Draft{}, ErrNotVerified
	}
	d := fresh[0]
	if d.Kind != marker.Kind || !d.Unsent || d.From != sender {
		return Draft{}, &unverified{uid: d.UID, uidValidity: d.UIDValidity}
	}
	return d, nil
}

// unverified is the one fresh item that read back as something other than the draft written.
type unverified struct{ uid, uidValidity uint32 }

func (u *unverified) Error() string { return ErrNotVerified.Error() }
func (u *unverified) Unwrap() error { return ErrNotVerified }
