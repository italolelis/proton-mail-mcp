package drafts

import (
	"context"
	"errors"
	"slices"

	"github.com/emersion/go-message/mail"
)

// ErrCleanup means the replacement was saved and verified but an older version could not be
// moved to Trash. The draft ID now names the replacement; repeating the update cleans up.
var ErrCleanup = errors.New("replacement saved, but the previous version could not be moved to Trash")

// ErrReplacementRejected means the replacement was appended but read back changed, so it was
// moved to Trash and the previous version is still the draft.
var ErrReplacementRejected = errors.New("replacement could not be verified and was moved to Trash; the previous version is kept")

// ErrReplacementStuck means the replacement was appended but read back changed and could not be
// moved to Trash either: Drafts holds both, and the newer one is the unverified replacement.
var ErrReplacementStuck = errors.New("replacement could not be verified or moved to Trash; Drafts may hold it next to the previous version")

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

// Update replaces the Server draft named by req.ID. It resolves the current item in Drafts,
// proves the Mail server made it, builds the replacement from it and req, takes one unit of the
// draft write budget, appends the replacement and verifies it, and only then moves every older
// version to Trash. The replacement keeps the draft ID, so a repeat after any failure finds the
// newest version and finishes the job. Updates run one at a time.
func (s *Service) Update(ctx context.Context, req Update) (Draft, error) {
	marker, err := s.codec.Verify(req.ID)
	if err != nil {
		return Draft{}, ErrNotServerDraft
	}
	if marker.Kind == Reply && (req.To != nil || req.Cc != nil || req.Bcc != nil || req.Subject != "") {
		return Draft{}, invalid("a Reply draft accepts only a new body")
	}
	s.updateMu.Lock()
	defer s.updateMu.Unlock()

	versions, err := s.items(ctx, marker.ID)
	if err != nil {
		return Draft{}, err
	}
	if len(versions) == 0 {
		return Draft{}, ErrNotFound
	}
	cur := versions[len(versions)-1]

	hd := header{
		from: &mail.Address{Address: cur.From}, subject: cur.Subject,
		inReplyTo: cur.InReplyTo, references: cur.References,
	}
	if hd.to, err = keepOr("to", req.To, cur.To, 1); err != nil {
		return Draft{}, err
	}
	if hd.cc, err = keepOr("cc", req.Cc, cur.Cc, 0); err != nil {
		return Draft{}, err
	}
	if hd.bcc, err = keepOr("bcc", req.Bcc, cur.Bcc, 0); err != nil {
		return Draft{}, err
	}
	if len(hd.to)+len(hd.cc)+len(hd.bcc) > MaxRecipients {
		return Draft{}, invalid("too many recipients")
	}
	if req.Subject != "" {
		hd.subject = req.Subject
	}
	if err := checkSubject(hd.subject); err != nil {
		return Draft{}, err
	}
	if err := checkBody(req.Body); err != nil {
		return Draft{}, err
	}
	raw, err := buildMIME(marker.MessageID(domainOf(s.identities.Primary)), hd, req.Body)
	if err != nil {
		return Draft{}, invalid("draft could not be encoded")
	}

	if !s.budget.Take() {
		return Draft{}, ErrLimit
	}
	if err := s.store.AppendDraft(ctx, raw); err != nil {
		return Draft{}, err
	}
	d, err := s.appended(ctx, marker, versions, cur.From)
	if err != nil {
		var bad *unverified
		if !errors.As(err, &bad) {
			return Draft{}, err
		}
		if err := s.store.TrashDrafts(ctx, []uint32{bad.uid}); err != nil {
			return Draft{}, ErrReplacementStuck
		}
		return Draft{}, ErrReplacementRejected
	}
	old := make([]uint32, 0, len(versions))
	for _, v := range versions {
		old = append(old, v.UID)
	}
	if err := s.store.TrashDrafts(ctx, old); err != nil {
		return d, ErrCleanup
	}
	return d, nil
}

// appended finds the one item carrying marker that is not among before and checks it is the
// unsent draft of marker's kind from sender. When that item reads back otherwise, the error is
// an *unverified naming it.
func (s *Service) appended(ctx context.Context, marker Marker, before []Draft, sender string) (Draft, error) {
	after, err := s.items(ctx, marker.ID)
	if err != nil {
		return Draft{}, err
	}
	var fresh []Draft
	for _, d := range after {
		if !slices.ContainsFunc(before, func(b Draft) bool { return b.UID == d.UID }) {
			fresh = append(fresh, d)
		}
	}
	if len(fresh) != 1 {
		return Draft{}, ErrNotVerified
	}
	d := fresh[0]
	if d.Kind != marker.Kind || !d.Unsent || d.From != sender {
		return Draft{}, &unverified{uid: d.UID}
	}
	return d, nil
}

// unverified is the one fresh item that read back as something other than the replacement.
type unverified struct{ uid uint32 }

func (u *unverified) Error() string { return ErrNotVerified.Error() }
func (u *unverified) Unwrap() error { return ErrNotVerified }

// keepOr validates requested when the agent sent it, else keeps current.
func keepOr(field string, requested, current []string, min int) ([]*mail.Address, error) {
	if requested == nil {
		requested = current
	}
	return addressList(field, requested, min)
}
