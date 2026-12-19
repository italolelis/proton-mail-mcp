package drafts

import (
	"errors"
	"net/mail"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/italolelis/proton-mail-mcp/internal/threadindex"
)

// Errors of choosing what a Reply draft answers. Their text is safe to show an agent.
var (
	// ErrNoParent means the Thread has no incoming message a Reply draft can answer.
	ErrNoParent = errors.New("thread has no incoming message with a Message-ID and a sender to reply to")
	// ErrNoSender means none of the owner's allowed addresses received the message being answered.
	ErrNoSender = errors.New("none of the mailbox owner's allowed addresses received the message being answered")
)

// planReply chooses what a Reply draft to t answers and builds its envelope: the parent is the
// last incoming message, the sender the owner address that received it, the recipients its
// Reply-To (else its From) and, with replyAll, the other participants in CC.
func (ids Identities) planReply(t threadindex.Thread, replyAll bool) (threadindex.Message, envelope, error) {
	parent, ok := lastIncoming(t)
	if !ok {
		return threadindex.Message{}, envelope{}, ErrNoParent
	}
	from, ok := ids.receiver(parent)
	if !ok {
		return threadindex.Message{}, envelope{}, ErrNoSender
	}
	to := ids.replyTargets(parent)
	if len(to) == 0 {
		return threadindex.Message{}, envelope{}, ErrNoParent
	}
	env := envelope{from: from, to: to, subject: replySubject(parent.Subject)}
	if replyAll {
		env.cc = ids.otherParticipants(t, to)
	}
	if err := env.validate(); err != nil {
		return threadindex.Message{}, envelope{}, err
	}
	return parent, env, nil
}

// lastIncoming is the newest message of t that the owner did not write and that can be answered.
func lastIncoming(t threadindex.Thread) (threadindex.Message, bool) {
	for i := len(t.Messages) - 1; i >= 0; i-- {
		m := t.Messages[i]
		if !m.Sent && m.ID != "" && m.From.Address != "" {
			return m, true
		}
	}
	return threadindex.Message{}, false
}

// receiver is the owner address in m's To, then Cc.
func (ids Identities) receiver(m threadindex.Message) (*mail.Address, bool) {
	for _, a := range slices.Concat(m.To, m.CC) {
		if addr := strings.ToLower(a.Address); slices.Contains(ids.Allowed, addr) {
			return &mail.Address{Address: addr}, true
		}
	}
	return nil, false
}

// replyTargets are m's Reply-To addresses, else its From, without the owner's addresses.
func (ids Identities) replyTargets(m threadindex.Message) []*mail.Address {
	if to := ids.clean(m.ReplyTo, nil); len(to) > 0 {
		return to
	}
	return ids.clean([]mail.Address{m.From}, nil)
}

// otherParticipants are every address in t's From, Reply-To, To and Cc that is not in direct and
// not the owner's.
func (ids Identities) otherParticipants(t threadindex.Thread, direct []*mail.Address) []*mail.Address {
	var all []mail.Address
	for _, m := range t.Messages {
		all = slices.Concat(all, []mail.Address{m.From}, m.ReplyTo, m.To, m.CC)
	}
	return ids.clean(all, direct)
}

// clean returns the valid, unique bare addresses of list that are neither in exclude nor the
// owner's.
func (ids Identities) clean(list []mail.Address, exclude []*mail.Address) []*mail.Address {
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
		if a.Address == "" || hasControl(a.Address) {
			continue
		}
		p, err := mail.ParseAddress(a.Address)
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
