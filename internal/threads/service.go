// Package threads finds and reconstructs Threads from mailbox headers.
//
// A Thread groups every message linked by Message-ID, In-Reply-To and References across the
// mailbox's folders (received and Sent mail alike), with the copies Bridge shows in several
// folders and labels merged into one message. Thread IDs are opaque, stateless and resolvable
// from headers alone, so they survive MCP sessions and restarts.
//
// Stable API for other tickets: EncodeID / DecodeID, Service.List, Service.Find, Thread and
// Message. Reads never change flags.
package threads

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/italolelis/proton-mail-mcp/internal/mailbox"
)

// ErrNotFound means no message in the mailbox belongs to the Thread. Its text is safe to show
// an agent.
var ErrNotFound = errors.New("thread not found")

// Bounds on how much of the mailbox one call looks at.
const (
	// MaxThreadCopies bounds the folder copies Find collects for one Thread.
	MaxThreadCopies = 1000
	// maxExpandRounds bounds Find's search-and-expand rounds.
	maxExpandRounds = 8
)

// Source is the part of the mailbox the service reads.
type Source interface {
	mailbox.FolderLister
	mailbox.MessageReader
}

// Service finds Threads in one mailbox.
type Service struct {
	src   Source
	owner map[string]bool
}

// New returns a Service. ownerAddresses are the mailbox owner's addresses; mail from them
// counts as sent.
func New(src Source, ownerAddresses []string) *Service {
	owner := map[string]bool{}
	for _, a := range ownerAddresses {
		owner[strings.ToLower(a)] = true
	}
	return &Service{src: src, owner: owner}
}

// List returns up to limit Threads, most recent activity first. It is Search with no filter.
func (s *Service) List(ctx context.Context, limit int) ([]Thread, error) {
	return s.Search(ctx, Filter{}, limit)
}

// Find resolves a Thread ID to its whole Thread. It returns ErrInvalidID for a malformed ID
// and ErrNotFound when no message of the Thread is left.
func (s *Service) Find(ctx context.Context, id string) (Thread, error) {
	ref, err := DecodeID(id)
	if err != nil {
		return Thread{}, err
	}
	folders, sent, err := s.folders(ctx)
	if err != nil {
		return Thread{}, err
	}

	known := map[string]bool{}
	frontier := []mailbox.HeaderMatch{}
	switch ref.Kind {
	case ProtonInternalID:
		frontier = append(frontier, mailbox.HeaderMatch{Key: "X-Pm-Internal-Id", Value: ref.Value})
	default:
		known[ref.Value] = true
		frontier = append(frontier, idMatches(ref.Value)...)
	}
	copies, err := s.expand(ctx, folders, sent, frontier, known, maxExpandRounds)
	if err != nil {
		return Thread{}, err
	}

	// SEARCH HEADER matches substrings, so keep only the component that holds ref.
	target := "m:" + ref.Value
	if ref.Kind == ProtonInternalID {
		target = "p:" + ref.Value
	}
	for _, t := range group(copies) {
		if slices.ContainsFunc(t.Messages, func(m Message) bool { return slices.Contains(m.links(), target) }) {
			t.ID, t.Ref = id, ref
			return t, nil
		}
	}
	return Thread{}, ErrNotFound
}

// maxMatchesPerSearch bounds the header alternatives of one SEARCH command.
const maxMatchesPerSearch = 60

// expand collects every message reachable from frontier through Message-ID, In-Reply-To and
// References, in at most rounds rounds and about MaxThreadCopies copies. known holds the IDs
// already searched for; expand adds to it.
func (s *Service) expand(ctx context.Context, folders []string, sent map[string]bool,
	frontier []mailbox.HeaderMatch, known map[string]bool, rounds int) ([]Message, error) {
	seen := map[mailbox.Location]bool{}
	var copies []Message
	for round := 0; round < rounds && len(frontier) > 0 && len(copies) < MaxThreadCopies; round++ {
		var next []mailbox.HeaderMatch
		for _, f := range folders {
			for chunk := range slices.Chunk(frontier, maxMatchesPerSearch) {
				uids, err := s.src.Search(ctx, f, mailbox.Criteria{AnyHeader: chunk})
				if err != nil {
					return nil, err
				}
				uids = slices.DeleteFunc(uids, func(u uint32) bool { return seen[mailbox.Location{Folder: f, UID: u}] })
				if len(uids) == 0 {
					continue
				}
				metas, err := s.src.FetchMeta(ctx, f, uids, HeaderFields)
				if err != nil {
					return nil, err
				}
				for _, meta := range metas {
					seen[mailbox.Location{Folder: f, UID: meta.Location.UID}] = true
					m := parseMeta(meta, s.owner, sent)
					copies = append(copies, m)
					for _, id := range idsOf(m) {
						if !known[id] {
							known[id] = true
							next = append(next, idMatches(id)...)
						}
					}
				}
			}
		}
		frontier = next
	}
	return copies, nil
}

// idMatches are the searches that find messages naming id.
func idMatches(id string) []mailbox.HeaderMatch {
	return []mailbox.HeaderMatch{
		{Key: "Message-ID", Value: id},
		{Key: "In-Reply-To", Value: id},
		{Key: "References", Value: id},
	}
}

func idsOf(m Message) []string {
	ids := slices.Concat(m.InReplyTo, m.References)
	if m.MessageID != "" {
		ids = append(ids, m.MessageID)
	}
	return ids
}

// folders returns the folders that hold Thread mail and the subset that holds Sent mail.
// Drafts, Trash, Spam and Bridge's virtual All Mail and Starred views are left out.
func (s *Service) folders(ctx context.Context) ([]string, map[string]bool, error) {
	all, err := s.src.Folders(ctx)
	if err != nil {
		return nil, nil, err
	}
	skipAttrs := []string{`\Noselect`, `\NonExistent`, `\Drafts`, `\Trash`, `\Junk`, `\All`, `\Flagged`}
	skipNames := []string{"All Mail", "Starred", "Scheduled", "Folders", "Labels"}
	var out []string
	sent := map[string]bool{}
	for _, f := range all {
		if slices.Contains(skipNames, f.Name) || slices.ContainsFunc(f.Attrs, func(a string) bool {
			return slices.ContainsFunc(skipAttrs, func(s string) bool { return strings.EqualFold(a, s) })
		}) {
			continue
		}
		out = append(out, f.Name)
		if slices.ContainsFunc(f.Attrs, func(a string) bool { return strings.EqualFold(a, `\Sent`) }) {
			sent[f.Name] = true
		}
	}
	return out, sent, nil
}
