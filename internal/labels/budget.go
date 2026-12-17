package labels

import (
	"time"

	"github.com/italolelis/proton-mail-mcp/internal/quota"
)

// BudgetWindow is the window of the label application budget.
const BudgetWindow = time.Hour

// Budget is a mailbox's hourly Thread label application budget. Each label_thread call that
// has messages left to label takes one unit; a call with nothing left to change takes none.
// All Budgets built on the same Limiter for the same mailbox share one count, across MCP
// sessions.
type Budget struct {
	limiter *quota.Limiter
	key     string
	perHour int
}

// NewBudget returns the label application budget of mailboxKey (the Bridge account) allowing
// perHour applications per sliding hour.
func NewBudget(l *quota.Limiter, mailboxKey string, perHour int) Budget {
	return Budget{limiter: l, key: "label_applications\x00" + mailboxKey, perHour: perHour}
}

// Take uses one application and reports false, using nothing, when the budget is spent.
func (b Budget) Take() bool { return b.limiter.Allow(b.key, b.perHour, BudgetWindow) }
