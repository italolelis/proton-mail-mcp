// Package threadindex owns the mailbox's Threads. It keeps the Proton account's message metadata in memory, grouped by Proton conversation, so list, filter and
// find calls answer without asking Proton for more than its pending changes.
//
// The index is built once from paged metadata (Build), then kept current from Proton's event
// stream: every CatchUp, List, Find and Drafts first pulls the pending events once, and Poll keeps it warm
// between calls. Pulling runs in the background, shared by the calls waiting for it, and each
// call waits for it only up to its own deadline. Until the first build completes, List and
// Find wait for it up to their deadline. Nothing here changes the mailbox: unread state, labels and locations stay as
// they are.
//
// Interface for the tools: New, Build, Built, Poll, CatchUp, List, Find, Drafts, FetchMessage,
// Thread and Message.
package threadindex

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/italolelis/proton-mail-mcp/internal/proton"
)

// PageSize is how many messages one metadata page asks for: Proton's maximum.
const PageSize = 150

// PollInterval is how often Poll catches up on events between tool calls.
const PollInterval = 30 * time.Second

// PollTimeout bounds one background poll's wait for a catch-up.
const PollTimeout = 20 * time.Second

// CatchUpTimeout bounds one catch-up run, a rebuild on Proton's refresh request included. A
// run is shared by the calls waiting for it, so it outlives any one call's deadline.
const CatchUpTimeout = 2 * time.Minute

// MaxBuildWait bounds how long List and Find wait for the first build when their context has
// no deadline of its own.
const MaxBuildWait = 20 * time.Second

// Errors List and Find return besides the account's own (proton.ErrSignInNeeded,
// proton.ErrUnavailable). Their text is safe to show an agent.
var (
	// ErrBuilding means the first build did not complete within the call's deadline.
	ErrBuilding = errors.New("the mailbox index is still being built")
	// ErrNotFound means no message of the Thread is in the index.
	ErrNotFound = errors.New("thread not found")
)

// Index is the in-memory metadata of one Proton account. It is safe for concurrent use.
type Index struct {
	account proton.Account
	built   atomic.Bool
	ready   chan struct{}
	once    sync.Once

	// sync serialises Build and catch-up runs, so events apply in order. Only Build and the
	// background catch-up runs take it, never a tool call.
	sync sync.Mutex

	// flightMu guards flight, the catch-up run in progress, if any. tickets numbers the
	// catch-up requests; a run serves every request numbered up to its covers.
	flightMu sync.Mutex
	flight   *catchUpRun
	tickets  atomic.Uint64

	mu       sync.RWMutex
	messages map[string]proton.Message
	labels   map[string]proton.Label
	owner    map[string]bool
	// eventID is where catching up on changes starts.
	eventID string
}

// New returns an empty Index over account.
func New(account proton.Account) *Index {
	return &Index{account: account, ready: make(chan struct{})}
}

// Built reports whether the first build has completed.
func (x *Index) Built() bool { return x.built.Load() }

// Build reads every message's metadata, the labels and the owner's addresses from the
// account. It notes the latest event first, so changes made while it pages are caught up on
// afterwards rather than lost. A failed build leaves the index as it was; calling Build again
// starts over.
func (x *Index) Build(ctx context.Context) error {
	x.sync.Lock()
	defer x.sync.Unlock()
	return x.build(ctx)
}

// build is Build with x.sync held.
func (x *Index) build(ctx context.Context) error {
	eventID, err := x.account.LatestEventID(ctx)
	if err != nil {
		return err
	}
	addrs, err := x.account.Addresses(ctx)
	if err != nil {
		return err
	}
	ls, err := x.account.Labels(ctx)
	if err != nil {
		return err
	}
	messages := map[string]proton.Message{}
	for page := 0; ; page++ {
		ms, err := x.account.MessagePage(ctx, page, PageSize)
		if err != nil {
			return err
		}
		for _, m := range ms {
			messages[m.ID] = m
		}
		if len(ms) < PageSize {
			break
		}
	}
	owner := map[string]bool{}
	for _, a := range addrs {
		owner[strings.ToLower(a.Email)] = true
	}
	labels := map[string]proton.Label{}
	for _, l := range ls {
		labels[l.ID] = l
	}
	x.mu.Lock()
	x.messages, x.labels, x.owner, x.eventID = messages, labels, owner, eventID
	x.mu.Unlock()
	x.built.Store(true)
	x.once.Do(func() { close(x.ready) })
	return nil
}

// Poll catches up on events every interval until ctx ends. Errors are left for the next
// call to meet: a tool call catches up again before it answers.
func (x *Index) Poll(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if x.Built() {
				pctx, cancel := context.WithTimeout(ctx, PollTimeout)
				_ = x.catchUp(pctx)
				cancel()
			}
		}
	}
}

// CatchUp makes the index ready to answer a tool call: it waits for the first build up to
// ctx's deadline (MaxBuildWait without one), then pulls the pending events once. List, Find
// and Drafts call it themselves; a tool that uses none of them calls it before it answers.
func (x *Index) CatchUp(ctx context.Context) error {
	if !x.Built() {
		// While the first build runs, a broken session or an unreachable Proton is the
		// answer, not a wait that cannot end well.
		if _, err := x.account.LatestEventID(ctx); err != nil {
			return err
		}
		wctx, cancel := ctx, context.CancelFunc(func() {})
		if _, ok := ctx.Deadline(); !ok {
			wctx, cancel = context.WithTimeout(ctx, MaxBuildWait)
		}
		defer cancel()
		select {
		case <-x.ready:
		case <-wctx.Done():
			return ErrBuilding
		}
	}
	return x.catchUp(ctx)
}

// catchUpRun is one catch-up in progress, shared by the calls that wait for it.
type catchUpRun struct {
	done chan struct{}
	err  error
	// covers is the last catch-up request issued when the run started: the run sees every
	// change made before those requests.
	covers uint64
}

// catchUp brings the index up to every change made before it was called. It waits for a run
// that started after the call, or starts one, but never past ctx: the run continues in the
// background, bounded by CatchUpTimeout, and the call ends with proton.ErrUnavailable.
func (x *Index) catchUp(ctx context.Context) error {
	ticket := x.tickets.Add(1)
	for {
		x.flightMu.Lock()
		r := x.flight
		if r == nil {
			r = &catchUpRun{done: make(chan struct{}), covers: x.tickets.Load()}
			x.flight = r
			go x.run(r)
		}
		x.flightMu.Unlock()
		select {
		case <-r.done:
		case <-ctx.Done():
			return fmt.Errorf("%w: %w", proton.ErrUnavailable, ctx.Err())
		}
		if r.covers >= ticket {
			return r.err
		}
	}
}

// run performs one catch-up run and releases those waiting for it.
func (x *Index) run(r *catchUpRun) {
	ctx, cancel := context.WithTimeout(context.Background(), CatchUpTimeout)
	defer cancel()
	r.err = x.pull(ctx)
	x.flightMu.Lock()
	x.flight = nil
	x.flightMu.Unlock()
	close(r.done)
}

// pull applies every pending event; on Proton's refresh request it builds again.
func (x *Index) pull(ctx context.Context) error {
	x.sync.Lock()
	defer x.sync.Unlock()
	x.mu.RLock()
	since := x.eventID
	x.mu.RUnlock()
	for {
		ev, err := x.account.EventsSince(ctx, since)
		if err != nil {
			return err
		}
		if ev.Refresh {
			return x.build(ctx)
		}
		x.mu.Lock()
		x.apply(ev)
		x.mu.Unlock()
		since = ev.Next
		if !ev.More || ev.Next == "" {
			return nil
		}
	}
}

// apply folds one batch of events into the index. x.mu is held.
func (x *Index) apply(ev proton.Events) {
	for _, c := range ev.Labels {
		switch c.Kind {
		case proton.Deleted:
			delete(x.labels, c.ID)
		default:
			x.labels[c.ID] = c.Label
		}
	}
	for _, c := range ev.Messages {
		switch c.Kind {
		case proton.Deleted:
			delete(x.messages, c.ID)
		default:
			x.messages[c.ID] = c.Message
		}
	}
	if ev.Next != "" {
		x.eventID = ev.Next
	}
}

// Message is one message of a Thread: its metadata, and whether the owner wrote it.
type Message struct {
	proton.Message
	// FromOwner is set when the owner wrote the message: Proton marks it sent, it carries the
	// Sent label, or it is from one of the account's addresses.
	FromOwner bool
}

// Thread is one Proton conversation: the messages Proton Mail shows in it, received and sent,
// drafts, Trash and Spam left out.
type Thread struct {
	// ID is Proton's ConversationID, the thread_id agents pass back.
	ID string
	// Messages are oldest first.
	Messages []Message
}

// Subject is the subject of the Thread's earliest message.
func (t Thread) Subject() string { return t.Messages[0].Subject }

// Unread reports whether any message of the Thread is unread.
func (t Thread) Unread() bool {
	return slices.ContainsFunc(t.Messages, func(m Message) bool { return m.Unread })
}

// Last is the Thread's newest message.
func (t Thread) Last() Message { return t.Messages[len(t.Messages)-1] }

// Filter narrows a listing. A Thread matches when at least one of its messages satisfies every
// set field. The zero value matches everything.
type Filter struct {
	// Subject, From and To match case-insensitive substrings of the subject, the sender, and
	// the To or Cc recipients (address or display name).
	Subject, From, To string
	// Since and Until, when not zero, bound the message time: Since inclusive, Until
	// exclusive.
	Since, Until time.Time
	// Label, when set, matches messages carrying the label of this name. A label that does
	// not exist matches nothing.
	Label string
	// UnreadOnly matches only unread messages.
	UnreadOnly bool
}

// List returns up to limit Threads with a message matching f, most recently active first.
// Each Thread holds all its messages, not only the matching ones.
func (x *Index) List(ctx context.Context, f Filter, limit int) ([]Thread, error) {
	if err := x.CatchUp(ctx); err != nil {
		return nil, err
	}
	x.mu.RLock()
	defer x.mu.RUnlock()
	labelIDs := x.labelIDs(f.Label)
	if f.Label != "" && len(labelIDs) == 0 {
		return []Thread{}, nil
	}
	matching := map[string]bool{}
	for _, m := range x.messages {
		if listed(m) && f.matches(m, labelIDs) {
			matching[m.ConversationID] = true
		}
	}
	all := x.threads(func(conv string) bool { return matching[conv] })
	slices.SortFunc(all, func(a, b Thread) int {
		if c := b.Last().Time.Compare(a.Last().Time); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return all[:min(limit, len(all))], nil
}

// Find returns the Thread id; ErrNotFound when the index holds none of its messages.
func (x *Index) Find(ctx context.Context, id string) (Thread, error) {
	if err := x.CatchUp(ctx); err != nil {
		return Thread{}, err
	}
	x.mu.RLock()
	defer x.mu.RUnlock()
	ts := x.threads(func(conv string) bool { return conv == id })
	if len(ts) == 0 {
		return Thread{}, ErrNotFound
	}
	return ts[0], nil
}

// Drafts returns the account's drafts whose ExternalID match accepts, Trash left out, after
// catching up on pending changes.
func (x *Index) Drafts(ctx context.Context, match func(externalID string) bool) ([]proton.Message, error) {
	if err := x.CatchUp(ctx); err != nil {
		return nil, err
	}
	x.mu.RLock()
	defer x.mu.RUnlock()
	var out []proton.Message
	for _, m := range x.messages {
		if m.Draft && !slices.Contains(m.LabelIDs, proton.TrashLabel) && match(m.ExternalID) {
			out = append(out, m)
		}
	}
	return out, nil
}

// FetchMessage fetches and decrypts one message's body from the account, leaving its unread
// state as it is; proton.ErrNotFound when the account no longer has it.
func (x *Index) FetchMessage(ctx context.Context, id string) (proton.FullMessage, error) {
	return x.account.FetchMessage(ctx, id)
}

// threads groups the listed messages of the conversations keep accepts. x.mu is held.
func (x *Index) threads(keep func(conv string) bool) []Thread {
	byConv := map[string][]Message{}
	for _, m := range x.messages {
		if listed(m) && keep(m.ConversationID) {
			byConv[m.ConversationID] = append(byConv[m.ConversationID], x.message(m))
		}
	}
	out := make([]Thread, 0, len(byConv))
	for conv, ms := range byConv {
		slices.SortFunc(ms, func(a, b Message) int {
			if c := a.Time.Compare(b.Time); c != 0 {
				return c
			}
			return strings.Compare(a.ID, b.ID)
		})
		out = append(out, Thread{ID: conv, Messages: ms})
	}
	return out
}

func (x *Index) message(m proton.Message) Message {
	fromOwner := m.Sent || slices.Contains(m.LabelIDs, proton.SentLabel) ||
		slices.Contains(m.LabelIDs, proton.AllSentLabel) || x.owner[strings.ToLower(m.From.Address)]
	return Message{Message: m, FromOwner: fromOwner}
}

// labelIDs are the IDs of the labels called name. x.mu is held.
func (x *Index) labelIDs(name string) []string {
	if name == "" {
		return nil
	}
	var out []string
	for _, l := range x.labels {
		if l.IsLabelNamed(name) {
			out = append(out, l.ID)
		}
	}
	return out
}

// listed reports whether m belongs to a Thread: drafts, Trash and Spam do not.
func listed(m proton.Message) bool {
	if m.Draft || m.ConversationID == "" {
		return false
	}
	return !slices.ContainsFunc(m.LabelIDs, func(id string) bool {
		return id == proton.TrashLabel || id == proton.SpamLabel || id == proton.AllDraftsLabel || id == proton.DraftsLabel
	})
}

func (f Filter) matches(m proton.Message, labelIDs []string) bool {
	if f.UnreadOnly && !m.Unread {
		return false
	}
	if f.Subject != "" && !containsFold(m.Subject, f.Subject) {
		return false
	}
	if f.From != "" && !addressMatches(m.From.Name, m.From.Address, f.From) {
		return false
	}
	if !f.Since.IsZero() && m.Time.Before(f.Since) {
		return false
	}
	if !f.Until.IsZero() && !m.Time.Before(f.Until) {
		return false
	}
	if f.Label != "" && !slices.ContainsFunc(labelIDs, func(id string) bool { return slices.Contains(m.LabelIDs, id) }) {
		return false
	}
	if f.To != "" && !slices.ContainsFunc(slices.Concat(m.To, m.CC), func(a mail.Address) bool {
		return addressMatches(a.Name, a.Address, f.To)
	}) {
		return false
	}
	return true
}

func addressMatches(name, addr, q string) bool { return containsFold(name, q) || containsFold(addr, q) }

func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}
