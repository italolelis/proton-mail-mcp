// Package labels adds the owner's fixed Triage labels to Threads.
//
// A label is added by copying each message of the Thread into the label's mailbox under
// Bridge's Labels/ namespace, which adds the Proton label and leaves the message's folder and
// other labels alone. Messages already in the label mailbox are skipped, so a repeated or
// retried call only does the work that is still missing.
//
// On the Proton backend, ProtonService adds the Proton label to the messages of the Thread
// that lack it in one request, with the same rules and budget.
package labels

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/italolelis/proton-mail-mcp/internal/mailbox"
	"github.com/italolelis/proton-mail-mcp/internal/quota"
	"github.com/italolelis/proton-mail-mcp/internal/threads"
)

// ErrNotTriageLabel means the label is not one of mailbox.TriageLabels. Its text is safe to
// show an agent.
var ErrNotTriageLabel = errors.New("label must be one of: " + strings.Join(mailbox.TriageLabels, ", "))

// ErrLimit means the mailbox's hourly label application budget is spent. Its text is safe to
// show an agent.
var ErrLimit = errors.New("hourly Thread label limit reached; try again later")

// PartialError means some of the Thread's messages carry the label and the rest could not be
// labeled. Calling Apply again finishes the job. Its text is safe to show an agent.
type PartialError struct {
	// Labeled is how many messages carry the label, Total how many the Thread has.
	Labeled, Total int
	// Err is the failure that stopped the call.
	Err error
}

func (e *PartialError) Error() string {
	return fmt.Sprintf("labeled %d of %d messages before the mailbox refused a change; retry label_thread to finish",
		e.Labeled, e.Total)
}

func (e *PartialError) Unwrap() error { return e.Err }

// Finder resolves a Thread ID to its Thread; *threads.Service is one.
type Finder interface {
	Find(ctx context.Context, id string) (threads.Thread, error)
}

// Service labels Threads in one mailbox.
type Service struct {
	threads Finder
	writer  mailbox.LabelWriter
	budget  quota.Budget
}

// New returns a Service.
func New(f Finder, w mailbox.LabelWriter, b quota.Budget) *Service {
	return &Service{threads: f, writer: w, budget: b}
}

// Result is what one label call did.
type Result struct {
	ThreadID       string
	Label          string
	Messages       int
	NewlyLabeled   int
	AlreadyLabeled int
}

// Apply adds label to every message of the Thread threadID. Errors from finding the Thread
// (threads.ErrInvalidID, threads.ErrNotFound) are returned as they are.
func (s *Service) Apply(ctx context.Context, threadID, label string) (Result, error) {
	if !mailbox.IsTriageLabel(label) {
		return Result{}, ErrNotTriageLabel
	}
	t, err := s.threads.Find(ctx, threadID)
	if err != nil {
		return Result{}, err
	}
	r := Result{ThreadID: t.ID, Label: label, Messages: len(t.Messages)}
	var missing []threads.Message
	for _, m := range t.Messages {
		if hasLabel(m, label) {
			r.AlreadyLabeled++
		} else {
			missing = append(missing, m)
		}
	}
	if len(missing) > 0 && !s.budget.Take() {
		return r, ErrLimit
	}
	for _, m := range missing {
		if err := s.add(ctx, m, label); err != nil {
			if done := r.AlreadyLabeled + r.NewlyLabeled; done > 0 {
				return r, &PartialError{Labeled: done, Total: r.Messages, Err: err}
			}
			return r, err
		}
		r.NewlyLabeled++
	}
	return r, nil
}

// add labels m from its first copy that is still in the mailbox, preferring folder copies.
func (s *Service) add(ctx context.Context, m threads.Message, label string) error {
	for _, loc := range sources(m) {
		err := s.writer.AddLabel(ctx, loc, m.MessageID, label)
		if errors.Is(err, mailbox.ErrNoLabel) {
			// Startup could not ensure the label; create it and try once more.
			if err := s.writer.CreateLabel(ctx, label); err != nil {
				return err
			}
			err = s.writer.AddLabel(ctx, loc, m.MessageID, label)
		}
		if errors.Is(err, mailbox.ErrMessageGone) {
			continue
		}
		return err
	}
	return mailbox.ErrMessageGone
}

func hasLabel(m threads.Message, label string) bool {
	for _, l := range m.Locations {
		if l.Folder == mailbox.LabelMailbox(label) {
			return true
		}
	}
	return false
}

// sources orders m's copies with folder copies before label copies.
func sources(m threads.Message) []mailbox.Location {
	var folders, labeled []mailbox.Location
	for _, l := range m.Locations {
		if strings.HasPrefix(l.Folder, mailbox.LabelsPrefix) {
			labeled = append(labeled, l)
		} else {
			folders = append(folders, l)
		}
	}
	return append(folders, labeled...)
}
