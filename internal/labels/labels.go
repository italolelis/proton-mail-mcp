// Package labels adds the owner's fixed Triage labels to Threads.
//
// Service adds the Proton label to the messages of the Thread that lack it, in one request,
// and leaves their locations and other labels alone. Messages that already carry it are
// skipped, so a repeated call changes nothing and uses no budget.
package labels

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/italolelis/proton-mail-mcp/internal/mailbox"
	"github.com/italolelis/proton-mail-mcp/internal/proton"
	"github.com/italolelis/proton-mail-mcp/internal/quota"
	"github.com/italolelis/proton-mail-mcp/internal/threadindex"
)

// ErrNotTriageLabel means the label is not one of mailbox.TriageLabels. Its text is safe to
// show an agent.
var ErrNotTriageLabel = errors.New("label must be one of: " + strings.Join(mailbox.TriageLabels, ", "))

// ErrLimit means the mailbox's hourly label application budget is spent. Its text is safe to
// show an agent.
var ErrLimit = errors.New("hourly Thread label limit reached; try again later")

// Result is what one label call did.
type Result struct {
	ThreadID       string
	Label          string
	Messages       int
	NewlyLabeled   int
	AlreadyLabeled int
}

// ThreadFinder resolves a Thread ID to its Thread; *threadindex.Index is one.
type ThreadFinder interface {
	Find(ctx context.Context, id string) (threadindex.Thread, error)
}

// Service labels Threads in one Proton account. It adds the Proton label to every message of
// the Thread that lacks it in one request; the messages' locations and other labels stay as
// they are.
type Service struct {
	threads ThreadFinder
	account proton.Account
	budget  quota.Budget
}

// New returns a Service.
func New(f ThreadFinder, a proton.Account, b quota.Budget) *Service {
	return &Service{threads: f, account: a, budget: b}
}

// Apply adds label to every message of the Thread threadID: Triage labels only, and a call
// with messages left to label uses one unit of the budget. Errors from finding the Thread (threadindex.ErrNotFound) and from the account
// are returned as they are. A label the account lacks, as when the owner deleted it, is
// created first.
func (s *Service) Apply(ctx context.Context, threadID, label string) (Result, error) {
	if !mailbox.IsTriageLabel(label) {
		return Result{}, ErrNotTriageLabel
	}
	t, err := s.threads.Find(ctx, threadID)
	if err != nil {
		return Result{}, err
	}
	labelID, err := s.labelID(ctx, label)
	if err != nil {
		return Result{}, err
	}
	r := Result{ThreadID: t.ID, Label: label, Messages: len(t.Messages)}
	var missing []string
	for _, m := range t.Messages {
		if labelID != "" && slices.Contains(m.LabelIDs, labelID) {
			r.AlreadyLabeled++
		} else {
			missing = append(missing, m.ID)
		}
	}
	if len(missing) == 0 {
		return r, nil
	}
	if !s.budget.Take() {
		return r, ErrLimit
	}
	if labelID == "" {
		l, err := s.account.CreateLabel(ctx, label)
		if err != nil {
			return r, err
		}
		labelID = l.ID
	}
	if err := s.account.LabelMessages(ctx, labelID, missing); err != nil {
		return r, err
	}
	r.NewlyLabeled = len(missing)
	return r, nil
}

// labelID is the ID of the account's label called name; "" if it has none.
func (s *Service) labelID(ctx context.Context, name string) (string, error) {
	ls, err := s.account.Labels(ctx)
	if err != nil {
		return "", err
	}
	for _, l := range ls {
		if l.Kind == proton.KindLabel && l.Name == name {
			return l.ID, nil
		}
	}
	return "", nil
}
