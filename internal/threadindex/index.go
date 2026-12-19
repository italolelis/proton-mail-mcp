// Package threadindex keeps the Proton account's message metadata in memory, grouped by
// conversation, so the Proton backend answers list and filter calls without asking Proton.
//
// For now it only performs the first build, which the Proton backend reports as
// "index_building" until it completes. Grouping, catching up on events and answering
// queries arrive with list_threads (#19).
package threadindex

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/italolelis/proton-mail-mcp/internal/proton"
)

// PageSize is how many messages one metadata page asks for: Proton's maximum.
const PageSize = 150

// Index is the in-memory metadata of one Proton account.
type Index struct {
	account proton.Account
	built   atomic.Bool

	mu       sync.Mutex
	messages map[string]proton.Message
	// eventID is where catching up on changes starts.
	eventID string
}

// New returns an empty Index over account.
func New(account proton.Account) *Index { return &Index{account: account} }

// Built reports whether the first build has completed.
func (x *Index) Built() bool { return x.built.Load() }

// Build reads every message's metadata from the account. It notes the latest event first, so
// changes made while it pages are caught up on afterwards rather than lost. A failed build
// leaves the index as it was; calling Build again starts over.
func (x *Index) Build(ctx context.Context) error {
	eventID, err := x.account.LatestEventID(ctx)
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
	x.mu.Lock()
	x.messages, x.eventID = messages, eventID
	x.mu.Unlock()
	x.built.Store(true)
	return nil
}
