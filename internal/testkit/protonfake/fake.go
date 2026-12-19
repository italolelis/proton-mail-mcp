// Package protonfake is an in-memory Proton account for tests: it implements proton.Account
// and models what the Mail server relies on: addresses, labels and folders, messages grouped
// by conversation with their unread state, an event stream of every change, and drafts with
// their parent and action. Tests set it up and inspect it with the methods outside the
// proton.Account interface, and break it with Down and SignOut.
package protonfake

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/italolelis/proton-mail-mcp/internal/proton"
)

// eventBatch is how many events EventsSince returns at most.
const eventBatch = 50

// Fake is an in-memory Proton account. It is safe for concurrent use.
type Fake struct {
	mu        sync.Mutex
	down      bool
	signedOut bool
	// hold, when not nil, blocks MessagePage until it is closed.
	hold chan struct{}
	// holdEvents, when not nil, blocks EventsSince until it is closed; heldEvents counts
	// the calls it blocks now.
	holdEvents chan struct{}
	heldEvents int
	addresses  []proton.Address
	labels     []proton.Label
	messages   []*message
	events     []event
	nextID     int
	// bodyFetches counts FetchMessage calls.
	bodyFetches int
	// labelRequests counts LabelMessages calls.
	labelRequests int
	// refresh makes the next EventsSince ask the client to reload everything.
	refresh bool
	// refuseLabels makes CreateLabel fail as Proton refusing the request would.
	refuseLabels bool
}

type message struct {
	proton.FullMessage
	// parentID and action are what the draft was created with.
	parentID string
	action   proton.DraftAction
}

type event struct {
	id      string
	message *proton.MessageChange
	label   *proton.LabelChange
}

var _ proton.Account = (*Fake)(nil)

// New returns an account with the given addresses and Proton's system locations.
func New(addresses ...string) *Fake {
	f := &Fake{}
	for _, a := range addresses {
		f.AddAddress(a)
	}
	for id, name := range map[string]string{
		proton.InboxLabel: "Inbox", proton.AllDraftsLabel: "All Drafts", proton.AllSentLabel: "All Sent",
		proton.TrashLabel: "Trash", proton.SpamLabel: "Spam", proton.AllMailLabel: "All Mail",
		proton.ArchiveLabel: "Archive", proton.SentLabel: "Sent", proton.DraftsLabel: "Drafts",
	} {
		f.labels = append(f.labels, proton.Label{ID: id, Name: name, Kind: proton.KindSystem})
	}
	slices.SortFunc(f.labels, func(a, b proton.Label) int { return strings.Compare(a.ID, b.ID) })
	return f
}

// Down makes every call fail as if Proton were unreachable, until Up.
func (f *Fake) Down() { f.set(func() { f.down = true }) }

// Up ends Down.
func (f *Fake) Up() { f.set(func() { f.down = false }) }

// SignOut makes every call fail as if the session were revoked, until SignIn.
func (f *Fake) SignOut() { f.set(func() { f.signedOut = true }) }

// SignIn ends SignOut.
func (f *Fake) SignIn() { f.set(func() { f.signedOut = false }) }

// HoldMetadata blocks every MessagePage call until ReleaseMetadata, so a test can observe the
// Mail server while it reads the account's metadata.
func (f *Fake) HoldMetadata() { f.set(func() { f.hold = make(chan struct{}) }) }

// ReleaseMetadata lets held and later MessagePage calls through.
func (f *Fake) ReleaseMetadata() {
	f.set(func() {
		if f.hold != nil {
			close(f.hold)
			f.hold = nil
		}
	})
}

// HoldEvents blocks every EventsSince call until ReleaseEvents or the call's context ends, so
// a test can observe the Mail server while Proton does not answer.
func (f *Fake) HoldEvents() { f.set(func() { f.holdEvents = make(chan struct{}) }) }

// ReleaseEvents lets held and later EventsSince calls through.
func (f *Fake) ReleaseEvents() {
	f.set(func() {
		if f.holdEvents != nil {
			close(f.holdEvents)
			f.holdEvents = nil
		}
	})
}

// HeldEvents is how many EventsSince calls HoldEvents blocks now.
func (f *Fake) HeldEvents() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.heldEvents
}

// RefuseLabels makes every CreateLabel fail as a request Proton refuses would, such as one
// over the account's label limit, until AllowLabels.
func (f *Fake) RefuseLabels() { f.set(func() { f.refuseLabels = true }) }

// AllowLabels ends RefuseLabels.
func (f *Fake) AllowLabels() { f.set(func() { f.refuseLabels = false }) }

// AddAddress adds an address to the account.
func (f *Fake) AddAddress(email string) proton.Address {
	f.mu.Lock()
	defer f.mu.Unlock()
	a := proton.Address{ID: f.id("address"), Email: strings.ToLower(email)}
	f.addresses = append(f.addresses, a)
	return a
}

// AddLabel adds a label, folder or system location as the owner would, and records the event.
func (f *Fake) AddLabel(name string, kind proton.LabelKind) proton.Label {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.addLabel(name, kind)
}

// DeleteLabel deletes label or folder id as the owner would: its messages lose it. It records
// the events.
func (f *Fake) DeleteLabel(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.labels = slices.DeleteFunc(f.labels, func(l proton.Label) bool { return l.ID == id })
	f.events = append(f.events, event{
		id:    strconv.Itoa(len(f.events) + 1),
		label: &proton.LabelChange{Kind: proton.Deleted, ID: id},
	})
	for _, m := range f.messages {
		if slices.Contains(m.LabelIDs, id) {
			m.LabelIDs = slices.DeleteFunc(m.LabelIDs, func(l string) bool { return l == id })
			f.messageEvent(proton.Updated, m.Message)
		}
	}
}

// LabelsNamed returns every label, folder or system location called name, in creation order.
func (f *Fake) LabelsNamed(name string) []proton.Label {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []proton.Label
	for _, l := range f.labels {
		if l.Name == name {
			out = append(out, l)
		}
	}
	return out
}

// AddMessage stores a message as Proton would after receiving or sending it, and records the
// event. An empty ID or ConversationID gets a fresh one; it returns the stored metadata.
func (f *Fake) AddMessage(m proton.FullMessage) proton.Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	if m.ID == "" {
		m.ID = f.id("message")
	}
	if m.ConversationID == "" {
		m.ConversationID = f.id("conversation")
	}
	f.messages = append(f.messages, &message{FullMessage: m})
	f.messageEvent(proton.Created, m.Message)
	return m.Message
}

// MarkRead marks message id read, as the owner reading it in Proton Mail would, and records
// the event.
func (f *Fake) MarkRead(id string) {
	f.change(id, func(m *message) { m.Unread = false })
}

// Move moves message id to the location labelID (Inbox, Archive, Trash, Spam or a folder),
// as the owner would, and records the event. Its labels stay.
func (f *Fake) Move(id, labelID string) {
	f.change(id, func(m *message) {
		locations := []string{proton.InboxLabel, proton.ArchiveLabel, proton.TrashLabel, proton.SpamLabel}
		m.LabelIDs = slices.DeleteFunc(m.LabelIDs, func(l string) bool {
			return slices.Contains(locations, l) || f.kind(l) == proton.KindFolder
		})
		m.LabelIDs = append(m.LabelIDs, labelID)
	})
}

// Label adds the label labelID to message id, as the owner would, and records the event.
func (f *Fake) Label(id, labelID string) {
	f.change(id, func(m *message) {
		if !slices.Contains(m.LabelIDs, labelID) {
			m.LabelIDs = append(m.LabelIDs, labelID)
		}
	})
}

// Delete deletes message id for good, as the owner emptying Trash would, and records the
// event.
func (f *Fake) Delete(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.messages = slices.DeleteFunc(f.messages, func(m *message) bool { return m.ID == id })
	f.events = append(f.events, event{
		id:      strconv.Itoa(len(f.events) + 1),
		message: &proton.MessageChange{Kind: proton.Deleted, ID: id},
	})
}

// RequireRefresh makes the next EventsSince skip every pending event and ask the client to
// reload everything instead, as Proton does when a client is too far behind.
func (f *Fake) RequireRefresh() { f.set(func() { f.refresh = true }) }

// DraftParent returns the parent message and action draft id was created with.
func (f *Fake) DraftParent(id string) (string, proton.DraftAction, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := f.find(id)
	if m == nil || !m.Draft {
		return "", proton.NoAction, false
	}
	return m.parentID, m.action, true
}

// Drafts returns every draft with its body, oldest first.
func (f *Fake) Drafts() []proton.FullMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []proton.FullMessage
	for _, m := range f.messages {
		if m.Draft {
			out = append(out, m.FullMessage)
		}
	}
	return out
}

// Addresses implements proton.Account.
func (f *Fake) Addresses(ctx context.Context) ([]proton.Address, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(ctx); err != nil {
		return nil, err
	}
	return slices.Clone(f.addresses), nil
}

// Labels implements proton.Account.
func (f *Fake) Labels(ctx context.Context) ([]proton.Label, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(ctx); err != nil {
		return nil, err
	}
	return slices.Clone(f.labels), nil
}

// CreateLabel implements proton.Account. Like Proton, it refuses a second label of one name.
func (f *Fake) CreateLabel(ctx context.Context, name string) (proton.Label, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(ctx); err != nil {
		return proton.Label{}, err
	}
	if f.refuseLabels {
		return proton.Label{}, errors.New("protonfake: Proton refused to create the label")
	}
	for _, l := range f.labels {
		if l.Kind == proton.KindLabel && l.Name == name {
			return proton.Label{}, fmt.Errorf("protonfake: a label named %q already exists", name)
		}
	}
	return f.addLabel(name, proton.KindLabel), nil
}

// MessagePage implements proton.Account.
func (f *Fake) MessagePage(ctx context.Context, page, size int) ([]proton.Message, error) {
	f.mu.Lock()
	hold := f.hold
	f.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return nil, fmt.Errorf("%w: %w", proton.ErrUnavailable, ctx.Err())
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(ctx); err != nil {
		return nil, err
	}
	all := make([]proton.Message, 0, len(f.messages))
	for _, m := range f.messages {
		all = append(all, m.Message)
	}
	slices.SortStableFunc(all, func(a, b proton.Message) int { return b.Time.Compare(a.Time) })
	start := min(page*size, len(all))
	return all[start:min(start+size, len(all))], nil
}

// Message implements proton.Account.
func (f *Fake) Message(ctx context.Context, id string) (proton.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, err := f.get(ctx, id)
	return m.Message, err
}

// FetchMessage implements proton.Account.
func (f *Fake) FetchMessage(ctx context.Context, id string) (proton.FullMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bodyFetches++
	return f.get(ctx, id)
}

// BodyFetches is how many times a message body was fetched.
func (f *Fake) BodyFetches() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.bodyFetches
}

func (f *Fake) get(ctx context.Context, id string) (proton.FullMessage, error) {
	if err := f.check(ctx); err != nil {
		return proton.FullMessage{}, err
	}
	m := f.find(id)
	if m == nil {
		return proton.FullMessage{}, proton.ErrNotFound
	}
	out := m.FullMessage
	out.Attachments = slices.Clone(out.Attachments)
	return out, nil
}

// LatestEventID implements proton.Account.
func (f *Fake) LatestEventID(ctx context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(ctx); err != nil {
		return "", err
	}
	return strconv.Itoa(len(f.events)), nil
}

// EventsSince implements proton.Account.
func (f *Fake) EventsSince(ctx context.Context, since string) (proton.Events, error) {
	f.mu.Lock()
	if hold := f.holdEvents; hold != nil {
		f.heldEvents++
		f.mu.Unlock()
		select {
		case <-hold:
		case <-ctx.Done():
		}
		f.mu.Lock()
		f.heldEvents--
	}
	defer f.mu.Unlock()
	if err := f.check(ctx); err != nil {
		return proton.Events{}, err
	}
	from, err := strconv.Atoi(since)
	if err != nil || from < 0 || from > len(f.events) {
		return proton.Events{}, fmt.Errorf("protonfake: unknown event ID %q", since)
	}
	if f.refresh {
		f.refresh = false
		return proton.Events{Next: strconv.Itoa(len(f.events)), Refresh: true}, nil
	}
	to := min(from+eventBatch, len(f.events))
	out := proton.Events{Next: strconv.Itoa(to), More: to < len(f.events)}
	for _, e := range f.events[from:to] {
		if e.message != nil {
			out.Messages = append(out.Messages, *e.message)
		}
		if e.label != nil {
			out.Labels = append(out.Labels, *e.label)
		}
	}
	return out, nil
}

// CreateDraft implements proton.Account.
func (f *Fake) CreateDraft(ctx context.Context, d proton.Draft) (proton.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(ctx); err != nil {
		return proton.Message{}, err
	}
	conversation := f.id("conversation")
	if d.ParentID != "" {
		parent := f.find(d.ParentID)
		if parent == nil {
			return proton.Message{}, proton.ErrNotFound
		}
		if d.Action != proton.NoAction {
			conversation = parent.ConversationID
		}
	}
	m := &message{parentID: d.ParentID, action: d.Action}
	m.ID = f.id("message")
	m.ConversationID = conversation
	m.LabelIDs = []string{proton.AllDraftsLabel, proton.DraftsLabel, proton.AllMailLabel}
	m.Draft = true
	applyDraft(&m.FullMessage, d)
	f.messages = append(f.messages, m)
	f.messageEvent(proton.Created, m.Message)
	return m.Message, nil
}

// UpdateDraft implements proton.Account.
func (f *Fake) UpdateDraft(ctx context.Context, id string, d proton.Draft) (proton.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.check(ctx); err != nil {
		return proton.Message{}, err
	}
	m := f.find(id)
	if m == nil || !m.Draft {
		return proton.Message{}, proton.ErrNotFound
	}
	applyDraft(&m.FullMessage, d)
	f.messageEvent(proton.Updated, m.Message)
	return m.Message, nil
}

func applyDraft(m *proton.FullMessage, d proton.Draft) {
	m.AddressID = d.AddressID
	m.From = d.From
	m.To = slices.Clone(d.To)
	m.CC = slices.Clone(d.CC)
	m.BCC = slices.Clone(d.BCC)
	m.Subject = d.Subject
	m.ExternalID = d.ExternalID
	m.MIMEType = "text/plain"
	m.Body = d.Body
}

// LabelRequests is how many times LabelMessages was called.
func (f *Fake) LabelRequests() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.labelRequests
}

// LabelMessages implements proton.Account.
func (f *Fake) LabelMessages(ctx context.Context, labelID string, messageIDs []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.labelRequests++
	if err := f.check(ctx); err != nil {
		return err
	}
	if !slices.ContainsFunc(f.labels, func(l proton.Label) bool { return l.ID == labelID }) {
		return proton.ErrNotFound
	}
	for _, id := range messageIDs {
		m := f.find(id)
		if m == nil {
			return proton.ErrNotFound
		}
		if !slices.Contains(m.LabelIDs, labelID) {
			m.LabelIDs = append(m.LabelIDs, labelID)
			f.messageEvent(proton.Updated, m.Message)
		}
	}
	return nil
}

// check fails the way the real account would while Down or SignOut is in effect. f.mu is held.
func (f *Fake) check(ctx context.Context) error {
	switch {
	case ctx.Err() != nil:
		return fmt.Errorf("%w: %w", proton.ErrUnavailable, ctx.Err())
	case f.signedOut:
		return proton.ErrSignInNeeded
	case f.down:
		return proton.ErrUnavailable
	}
	return nil
}

func (f *Fake) addLabel(name string, kind proton.LabelKind) proton.Label {
	l := proton.Label{ID: f.id("label"), Name: name, Kind: kind}
	f.labels = append(f.labels, l)
	f.events = append(f.events, event{
		id:    strconv.Itoa(len(f.events) + 1),
		label: &proton.LabelChange{Kind: proton.Created, ID: l.ID, Label: l},
	})
	return l
}

func (f *Fake) messageEvent(kind proton.ChangeKind, m proton.Message) {
	m.LabelIDs = slices.Clone(m.LabelIDs)
	f.events = append(f.events, event{
		id:      strconv.Itoa(len(f.events) + 1),
		message: &proton.MessageChange{Kind: kind, ID: m.ID, Message: m},
	})
}

// change applies do to message id and records the event. It panics on an unknown message:
// that is a broken test.
func (f *Fake) change(id string, do func(*message)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := f.find(id)
	if m == nil {
		panic("protonfake: no message " + id)
	}
	do(m)
	f.messageEvent(proton.Updated, m.Message)
}

// kind is the kind of label id; 0 if there is none. f.mu is held.
func (f *Fake) kind(id string) proton.LabelKind {
	for _, l := range f.labels {
		if l.ID == id {
			return l.Kind
		}
	}
	return 0
}

func (f *Fake) find(id string) *message {
	for _, m := range f.messages {
		if m.ID == id {
			return m
		}
	}
	return nil
}

func (f *Fake) id(kind string) string {
	f.nextID++
	return fmt.Sprintf("%s-%d", kind, f.nextID)
}

func (f *Fake) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}
