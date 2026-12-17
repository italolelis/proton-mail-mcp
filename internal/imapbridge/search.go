package imapbridge

import (
	"github.com/emersion/go-imap/v2"

	"github.com/italolelis/proton-mail-mcp/internal/mailbox"
)

// addHeaderCriteria adds the metadata filters of c (ticket #4) to crit.
func addHeaderCriteria(crit *imap.SearchCriteria, c mailbox.Criteria) {
	header := func(key, value string) imap.SearchCriteria {
		return imap.SearchCriteria{Header: []imap.SearchCriteriaHeaderField{{Key: key, Value: value}}}
	}
	if c.Subject != "" {
		crit.And(ptr(header("Subject", c.Subject)))
	}
	if c.From != "" {
		crit.And(ptr(header("From", c.From)))
	}
	if c.Unseen {
		crit.And(&imap.SearchCriteria{NotFlag: []imap.Flag{imap.FlagSeen}})
	}
	if !c.SentSince.IsZero() {
		crit.And(&imap.SearchCriteria{SentSince: c.SentSince})
	}
	if !c.SentBefore.IsZero() {
		crit.And(&imap.SearchCriteria{SentBefore: c.SentBefore})
	}
	if c.To != "" {
		crit.And(orAll([]imap.SearchCriteria{header("To", c.To), header("Cc", c.To)}))
	}
}

func ptr[T any](v T) *T { return &v }
