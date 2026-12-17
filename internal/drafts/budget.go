package drafts

import (
	"time"

	"github.com/italolelis/proton-mail-mcp/internal/quota"
)

// BudgetWindow is the window of the draft write budget.
const BudgetWindow = time.Hour

// Budget is a mailbox's hourly draft write budget. Every Server draft write (New draft, Reply
// draft, replacement) takes one unit from it. All Budgets built on the same Limiter for the
// same mailbox share one count, across MCP sessions and tools.
type Budget struct {
	limiter *quota.Limiter
	key     string
	perHour int
}

// NewBudget returns the draft write budget of mailboxKey (the Bridge account) allowing perHour
// writes per sliding hour.
func NewBudget(l *quota.Limiter, mailboxKey string, perHour int) Budget {
	return Budget{limiter: l, key: "draft_writes\x00" + mailboxKey, perHour: perHour}
}

// Take uses one write and reports false, using nothing, when the budget is spent.
func (b Budget) Take() bool { return b.limiter.Allow(b.key, b.perHour, BudgetWindow) }
