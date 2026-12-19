package drafts

import (
	"context"
	"errors"
	netmail "net/mail"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/emersion/go-message/mail"

	"github.com/italolelis/proton-mail-mcp/internal/threads"
)

// Errors of choosing what a Reply draft answers. Their text is safe to show an agent.
var (
	// ErrNoParent means the Thread has no incoming message a Reply draft can answer.
	ErrNoParent = errors.New("thread has no incoming message with a Message-ID and a sender to reply to")
	// ErrNoSender means none of the owner's allowed addresses received the message being answered.
	ErrNoSender = errors.New("none of the mailbox owner's allowed addresses received the message being answered")
)

// maxReferences bounds the References written into a Reply draft; the root is always kept.
const maxReferences = 20

// CreateReply saves a Reply draft answering the last incoming message of t. The Mail server, not
// the agent, chooses the sender (the owner address that received that message), the recipients
// (its Reply-To, else its From; with replyAll, the other Thread participants in CC) and the
// subject. It takes one unit of the draft write budget and verifies the saved draft like
// CreateNew.
func (s *Service) CreateReply(ctx context.Context, t threads.Thread, body string, replyAll bool) (Draft, error) {
	_, env, err := s.identities.planReply(t, replyAll)
	if err != nil {
		return Draft{}, err
	}
	return s.create(ctx, Reply, env, body)
}

// planReply chooses what a Reply draft to t answers and builds its envelope: the parent is the
// last incoming message, the sender the owner address that received it, the recipients its
// Reply-To (else its From) and, with replyAll, the other participants in CC.
func (ids Identities) planReply(t threads.Thread, replyAll bool) (threads.Message, envelope, error) {
	parent, ok := lastIncoming(t)
	if !ok {
		return threads.Message{}, envelope{}, ErrNoParent
	}
	from, ok := ids.receiver(parent)
	if !ok {
		return threads.Message{}, envelope{}, ErrNoSender
	}
	to := ids.replyTargets(parent)
	if len(to) == 0 {
		return threads.Message{}, envelope{}, ErrNoParent
	}
	env := envelope{
		from: from, to: to, subject: replySubject(parent.Subject),
		inReplyTo: parent.MessageID, references: references(parent),
	}
	if replyAll {
		env.cc = ids.otherParticipants(t, to)
	}
	if err := env.validate(); err != nil {
		return threads.Message{}, envelope{}, err
	}
	return parent, env, nil
}

// lastIncoming is the newest message of t that the owner did not write and that can be answered.
func lastIncoming(t threads.Thread) (threads.Message, bool) {
	for i := len(t.Messages) - 1; i >= 0; i-- {
		m := t.Messages[i]
		if !m.Sent && m.MessageID != "" && m.From != nil {
			return m, true
		}
	}
	return threads.Message{}, false
}

// receiver is the owner address in m's To, then Cc.
func (ids Identities) receiver(m threads.Message) (*mail.Address, bool) {
	for _, a := range slices.Concat(m.To, m.Cc) {
		if addr := strings.ToLower(a.Address); slices.Contains(ids.Allowed, addr) {
			return &mail.Address{Address: addr}, true
		}
	}
	return nil, false
}

// replyTargets are m's Reply-To addresses, else its From, without the owner's addresses.
func (ids Identities) replyTargets(m threads.Message) []*mail.Address {
	if to := ids.clean(m.ReplyTo, nil); len(to) > 0 {
		return to
	}
	return ids.clean([]*mail.Address{m.From}, nil)
}

// otherParticipants are every address in t's From, Reply-To, To and Cc that is not in direct and
// not the owner's.
func (ids Identities) otherParticipants(t threads.Thread, direct []*mail.Address) []*mail.Address {
	var all []*mail.Address
	for _, m := range t.Messages {
		if m.From != nil {
			all = append(all, m.From)
		}
		all = slices.Concat(all, m.ReplyTo, m.To, m.Cc)
	}
	return ids.clean(all, direct)
}

// clean returns the valid, unique bare addresses of list that are neither in exclude nor the
// owner's.
func (ids Identities) clean(list, exclude []*mail.Address) []*mail.Address {
	skip := map[string]bool{}
	for _, a := range ids.Allowed {
		skip[strings.ToLower(a)] = true
	}
	skip[strings.ToLower(ids.Primary)] = true
	for _, a := range exclude {
		skip[strings.ToLower(a.Address)] = true
	}
	var out []*mail.Address
	for _, a := range list {
		if a == nil || hasControl(a.Address) {
			continue
		}
		p, err := netmail.ParseAddress(a.Address)
		if err != nil {
			continue
		}
		addr := strings.ToLower(p.Address)
		if skip[addr] {
			continue
		}
		skip[addr] = true
		out = append(out, &mail.Address{Address: addr})
	}
	return out
}

// replySubject is the parent's subject as one line with exactly one "Re: " prefix.
func replySubject(parent string) string {
	s := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return ' '
		}
		return r
	}, parent)), " ")
	for {
		rest, ok := cutReplyPrefix(s)
		if !ok {
			break
		}
		s = rest
	}
	s = "Re: " + s
	if utf8.RuneCountInString(s) > MaxSubjectRunes {
		s = string([]rune(s)[:MaxSubjectRunes])
	}
	return strings.TrimSpace(s)
}

func cutReplyPrefix(s string) (string, bool) {
	if len(s) < 3 || !strings.EqualFold(s[:2], "re") {
		return s, false
	}
	rest := strings.TrimLeft(s[2:], " ")
	if !strings.HasPrefix(rest, ":") {
		return s, false
	}
	return strings.TrimLeft(rest[1:], " "), true
}

// references is the parent's References followed by its Message-ID, without duplicates, keeping
// the root and the newest entries when there are too many.
func references(parent threads.Message) []string {
	var refs []string
	for _, id := range append(slices.Clone(parent.References), parent.MessageID) {
		if !slices.Contains(refs, id) {
			refs = append(refs, id)
		}
	}
	if len(refs) > maxReferences {
		refs = append(refs[:1], refs[len(refs)-maxReferences+1:]...)
	}
	return refs
}
