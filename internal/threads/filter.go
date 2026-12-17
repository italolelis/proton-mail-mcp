package threads

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/emersion/go-message/mail"

	"github.com/italolelis/proton-mail-mcp/internal/mailbox"
)

// Bounds on how much of the mailbox one Search looks at.
const (
	// pageSize is how many matching messages per folder one listing round fetches.
	pageSize = 200
	// MaxScan bounds the messages one Search fetches metadata for.
	MaxScan = 20000
)

// Filter narrows a listing. A Thread matches when at least one of its messages satisfies every
// set field. The zero value matches everything.
type Filter struct {
	// Subject, From and To match case-insensitive substrings of the subject, the sender, and
	// the To or Cc recipients (address or display name).
	Subject, From, To string
	// Since and Until, when not zero, bound the message date: Since inclusive, Until exclusive.
	Since, Until time.Time
	// Label, when set, matches messages carrying this label, read from Bridge's Labels
	// namespace. A label that does not exist matches nothing.
	Label string
	// UnreadOnly matches only unread messages.
	UnreadOnly bool
}

func (f Filter) criteria() mailbox.Criteria {
	c := mailbox.Criteria{Subject: f.Subject, From: f.From, To: f.To, Unseen: f.UnreadOnly}
	// IMAP compares dates by day in the message's own zone, so widen by a day on each side and
	// let matches apply the exact bounds.
	if !f.Since.IsZero() {
		c.SentSince = f.Since.UTC().AddDate(0, 0, -1)
	}
	if !f.Until.IsZero() {
		c.SentBefore = f.Until.UTC().AddDate(0, 0, 2)
	}
	return c
}

// matches re-checks a fetched message, since IMAP SEARCH semantics vary between servers.
func (f Filter) matches(m Message) bool {
	if f.UnreadOnly && !m.Unread {
		return false
	}
	if f.Subject != "" && !containsFold(m.Subject, f.Subject) {
		return false
	}
	if f.From != "" && (m.From == nil || !addressMatches(m.From.Name, m.From.Address, f.From)) {
		return false
	}
	if !f.Since.IsZero() && m.Date.Before(f.Since) {
		return false
	}
	if !f.Until.IsZero() && !m.Date.Before(f.Until) {
		return false
	}
	if f.To != "" {
		found := false
		for _, a := range append(append([]*mail.Address{}, m.To...), m.Cc...) {
			if addressMatches(a.Name, a.Address, f.To) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func addressMatches(name, addr, q string) bool { return containsFold(name, q) || containsFold(addr, q) }

func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}

// cursor pages one folder's matching UIDs from newest to oldest.
type cursor struct {
	folder  string
	uids    []uint32 // ascending; uids[:end] are not fetched yet
	end     int
	started bool
	oldest  time.Time // oldest arrival time fetched so far
}

// Search returns up to limit Threads with a message matching f, most recent activity first.
// It pages through each folder's matches newest first until limit distinct Threads are known
// and no unfetched message could belong to a more recent one. Only headers and flags are
// fetched. A listed Thread may hold more messages than it shows; Find returns all of them.
func (s *Service) Search(ctx context.Context, f Filter, limit int) ([]Thread, error) {
	folders, sent, err := s.folders(ctx)
	if err != nil {
		return nil, err
	}
	scan := folders
	if f.Label != "" {
		if scan, err = s.labelMailbox(ctx, f.Label); err != nil || len(scan) == 0 {
			return []Thread{}, err
		}
	}
	var cursors []*cursor
	for _, name := range scan {
		uids, err := s.src.Search(ctx, name, f.criteria())
		if err != nil {
			return nil, err
		}
		cursors = append(cursors, &cursor{folder: name, uids: uids, end: len(uids)})
	}

	var copies []Message
	var ts []Thread
	scanned := 0
	for {
		ts = group(copies)
		fetchedAny := false
		for _, c := range cursors {
			if c.end == 0 || scanned >= MaxScan {
				continue
			}
			if len(ts) >= limit && c.started && c.oldest.Before(ts[limit-1].Last().Date) {
				continue // everything left in this folder is older than the listing
			}
			page := c.uids[max(0, c.end-pageSize):c.end]
			c.end -= len(page)
			c.started = true
			scanned += len(page)
			fetchedAny = true
			metas, err := s.src.FetchMeta(ctx, c.folder, page, HeaderFields)
			if err != nil {
				return nil, err
			}
			for _, meta := range metas {
				if c.oldest.IsZero() || meta.InternalDate.Before(c.oldest) {
					c.oldest = meta.InternalDate
				}
				if m := parseMeta(meta, s.owner, sent); f.matches(m) {
					copies = append(copies, m)
				}
			}
		}
		if !fetchedAny {
			break
		}
	}
	if len(ts) > limit {
		ts = ts[:limit]
	}
	if f == (Filter{}) {
		return ts, nil
	}
	return s.complete(ctx, folders, sent, ts)
}

// complete adds to each Thread found through matching messages the messages that name its
// root, so a summary describes the whole Thread, not only the matching messages. It runs one
// search round seeded by the roots alone, so its cost grows with the limit, not with Thread
// sizes. Order is kept; Threads that turn out to be one are listed once.
func (s *Service) complete(ctx context.Context, folders []string, sent map[string]bool, ts []Thread) ([]Thread, error) {
	known := map[string]bool{}
	var frontier []mailbox.HeaderMatch
	var copies []Message
	for _, t := range ts {
		copies = append(copies, t.Messages...)
		switch {
		case t.Ref.Kind == ProtonInternalID:
			frontier = append(frontier, mailbox.HeaderMatch{Key: "X-Pm-Internal-Id", Value: t.Ref.Value})
		case !known[t.Ref.Value]:
			known[t.Ref.Value] = true
			frontier = append(frontier, idMatches(t.Ref.Value)...)
		}
	}
	more, err := s.expand(ctx, folders, sent, frontier, known, 1)
	if err != nil {
		return nil, err
	}
	full := group(append(copies, more...))
	out := make([]Thread, 0, len(ts))
	listed := map[string]bool{}
	for _, t := range ts {
		key := t.Messages[0].key()
		i := slices.IndexFunc(full, func(ft Thread) bool {
			return slices.ContainsFunc(ft.Messages, func(m Message) bool { return m.key() == key })
		})
		if i >= 0 {
			t = full[i]
		}
		if !listed[t.ID] {
			listed[t.ID] = true
			out = append(out, t)
		}
	}
	return out, nil
}

// labelMailbox returns the mailbox of label as a one-element list, or none if it does not exist.
func (s *Service) labelMailbox(ctx context.Context, label string) ([]string, error) {
	all, err := s.src.Folders(ctx)
	if err != nil {
		return nil, err
	}
	name := mailbox.LabelMailbox(label)
	if slices.ContainsFunc(all, func(f mailbox.Folder) bool { return f.Name == name }) {
		return []string{name}, nil
	}
	return nil, nil
}
