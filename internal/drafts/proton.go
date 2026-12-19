package drafts

import (
	"context"
	netmail "net/mail"
	"strings"
	"sync"

	"github.com/emersion/go-message/mail"

	"github.com/italolelis/proton-mail-mcp/internal/proton"
	"github.com/italolelis/proton-mail-mcp/internal/quota"
	"github.com/italolelis/proton-mail-mcp/internal/threadindex"
	"github.com/italolelis/proton-mail-mcp/internal/threads"
)

// ProtonService creates Server drafts in a Proton account, on the Proton backend (ADR-0002).
//
// A draft's ownership travels with it, as on Bridge: its ExternalID (the Message-ID Proton
// gives it) is the stamped marker, written bare because Proton refuses angle brackets. No
// record of draft IDs is kept; the live spike (#15) showed the ExternalID survives as written.
type ProtonService struct {
	account    proton.Account
	drafts     ProtonDrafts
	codec      Codec
	budget     quota.Budget
	identities Identities
	// updateMu serialises Update, so each update re-checks and writes the draft as it stands.
	updateMu sync.Mutex
}

// NewProtonService returns a ProtonService writing to account and finding its drafts in
// drafts.
func NewProtonService(account proton.Account, drafts ProtonDrafts, codec Codec, budget quota.Budget,
	ids Identities,
) *ProtonService {
	return &ProtonService{account: account, drafts: drafts, codec: codec, budget: budget, identities: ids}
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

// CreateReply creates a Reply draft answering the last incoming message of t, chosen by the
// same rules as on Bridge: the Mail server, not the agent, picks its sender, recipients and
// subject. The draft names that message as its parent with the reply (or, with replyAll, the
// reply-all) action, so Proton places it in t's conversation. It takes one unit of the draft
// write budget.
func (s *ProtonService) CreateReply(ctx context.Context, t threadindex.Thread, body string, replyAll bool) (Draft, error) {
	parent, env, err := s.identities.planReply(asThread(t), replyAll)
	if err != nil {
		return Draft{}, err
	}
	action := proton.Reply
	if replyAll {
		action = proton.ReplyAll
	}
	return s.create(ctx, Reply, env, body, parent.MessageID, action)
}

// asThread is t in the shape the reply rules read. A Proton reply names its parent by Proton
// message ID, not by Message-ID, so that ID stands in for each message's MessageID.
func asThread(t threadindex.Thread) threads.Thread {
	out := threads.Thread{ID: t.ID}
	for _, m := range t.Messages {
		tm := threads.Message{
			MessageID: m.ID,
			ReplyTo:   pointers(m.ReplyTo),
			To:        pointers(m.To),
			Cc:        pointers(m.CC),
			Subject:   m.Subject,
			Date:      m.Time,
			Unread:    m.Unread,
			Sent:      m.Sent,
		}
		if m.From.Address != "" {
			from := m.From
			tm.From = &from
		}
		out.Messages = append(out.Messages, tm)
	}
	return out
}

// create saves a new Server draft in the account: a fresh marker of kind, stamped with env
// and body, as the draft's ExternalID.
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
	return s.save(ctx, s.codec.Mint(kind), env, body, func(d proton.Draft) (proton.Message, error) {
		d.AddressID, d.ParentID, d.Action = addressID, parentID, action
		return s.account.CreateDraft(ctx, d)
	})
}

// save is the one path that writes a Server draft to the account: it stamps marker with env
// and body, takes one unit of the draft write budget, writes the draft with the stamped marker
// as its ExternalID, and checks that Proton saved the unsent draft of marker from env's
// sender. A draft Proton saved otherwise returns an *UnverifiedError naming it.
func (s *ProtonService) save(ctx context.Context, marker Marker, env envelope, body string,
	write func(proton.Draft) (proton.Message, error),
) (Draft, error) {
	marker.Stamp = s.codec.stamp(marker.ID, env, body)
	if !s.budget.Take() {
		return Draft{}, ErrLimit
	}
	m, err := write(proton.Draft{
		From:       *env.from,
		To:         values(env.to),
		CC:         values(env.cc),
		BCC:        values(env.bcc),
		Subject:    env.subject,
		Body:       body,
		ExternalID: marker.MessageID(domainOf(s.identities.Primary)),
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

func pointers(as []netmail.Address) []*mail.Address {
	out := make([]*mail.Address, 0, len(as))
	for i := range as {
		a := as[i]
		out = append(out, &a)
	}
	return out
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
