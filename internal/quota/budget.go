package quota

import "time"

// BudgetWindow is the window of every hourly budget.
const BudgetWindow = time.Hour

// Budget kinds.
const (
	// DraftWrites counts Server draft writes: New drafts, Reply drafts and updates.
	DraftWrites = "draft_writes"
	// LabelApplications counts label_thread calls that have messages left to label.
	LabelApplications = "label_applications"
)

// Budget is one kind of a mailbox's hourly write budget, such as its draft writes or its Thread
// label applications. All Budgets built on the same Limiter for the same kind and mailbox share
// one count, across MCP sessions and tools.
type Budget struct {
	limiter *Limiter
	key     string
	perHour int
}

// NewBudget returns the budget of kind for mailboxKey (the owner's primary address) allowing
// perHour units per sliding hour.
func NewBudget(l *Limiter, kind, mailboxKey string, perHour int) Budget {
	return Budget{limiter: l, key: kind + "\x00" + mailboxKey, perHour: perHour}
}

// Take uses one unit and reports false, using nothing, when the budget is spent.
func (b Budget) Take() bool { return b.limiter.Allow(b.key, b.perHour, BudgetWindow) }
