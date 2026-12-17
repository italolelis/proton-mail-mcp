package drafts

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/emersion/go-message/mail"

	"github.com/italolelis/proton-mail-mcp/internal/mailbox"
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
	if err != nil || marker.ID != strings.TrimSpace(req.ID) {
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
	// Several versions are left by a failed cleanup. Each may be moved to Trash only while it
	// is exactly what the server wrote; an owner's edit to any of them stops the update.
	if len(versions) > 1 && slices.ContainsFunc(versions, func(v Draft) bool { return !v.Intact }) {
		return Draft{}, ErrConflict
	}

	env, err := newEnvelope(&mail.Address{Address: cur.From},
		keep(req.To, cur.To), keep(req.Cc, cur.Cc), keep(req.Bcc, cur.Bcc), cmp.Or(req.Subject, cur.Subject))
	if err != nil {
		return Draft{}, err
	}
	env.inReplyTo, env.references = cur.InReplyTo, cur.References
	d, err := s.write(ctx, marker, env, req.Body, versions)
	if err != nil {
		var bad *unverified
		if !errors.As(err, &bad) {
			return Draft{}, err
		}
		sel := mailbox.DraftSelection{Fragment: marker.ID, UIDValidity: bad.uidValidity, UIDs: []uint32{bad.uid}}
		if err := s.store.TrashDrafts(ctx, sel); err != nil {
			return Draft{}, ErrReplacementStuck
		}
		return Draft{}, ErrReplacementRejected
	}
	old := mailbox.DraftSelection{Fragment: marker.ID, UIDValidity: cur.UIDValidity}
	for _, v := range versions {
		old.UIDs = append(old.UIDs, v.UID)
	}
	if err := s.store.TrashDrafts(ctx, old); err != nil {
		return d, ErrCleanup
	}
	return d, nil
}

// keep is requested when the agent sent it, else current.
func keep(requested, current []string) []string {
	if requested == nil {
		return current
	}
	return requested
}
