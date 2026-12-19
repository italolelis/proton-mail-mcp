package mcpserver

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/italolelis/proton-mail-mcp/internal/labels"
	"github.com/italolelis/proton-mail-mcp/internal/sanitize"
	"github.com/italolelis/proton-mail-mcp/internal/threadindex"
)

// maxFilterText bounds a text filter of list_threads.
const maxFilterText = 256

// filter validates the filters of a list_threads call. Its error text is safe to show an agent.
func (in listThreadsIn) filter() (threadindex.Filter, error) {
	f := threadindex.Filter{Subject: in.Subject, From: in.From, To: in.To, UnreadOnly: in.UnreadOnly}
	for name, v := range map[string]string{"subject": f.Subject, "from": f.From, "to": f.To} {
		if err := checkFilterText(name, v); err != nil {
			return threadindex.Filter{}, err
		}
	}
	if in.Label != "" {
		i := slices.IndexFunc(labels.Triage, func(l string) bool { return strings.EqualFold(l, in.Label) })
		if i < 0 {
			return threadindex.Filter{}, errors.New("label must be one of: " + strings.Join(labels.Triage, ", "))
		}
		f.Label = labels.Triage[i]
	}
	var err error
	if f.Since, err = parseFilterTime("since", in.Since); err != nil {
		return threadindex.Filter{}, err
	}
	if f.Until, err = parseFilterTime("until", in.Until); err != nil {
		return threadindex.Filter{}, err
	}
	if !f.Since.IsZero() && !f.Until.IsZero() && !f.Since.Before(f.Until) {
		return threadindex.Filter{}, errors.New("since must be before until")
	}
	return f, nil
}

// parseFilterTime parses an RFC 3339 time or a bare date (midnight UTC); empty is the zero time.
func parseFilterTime(name, v string) (time.Time, error) {
	if v == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, nil
	}
	if t, err := time.Parse(time.DateOnly, v); err == nil {
		return t, nil
	}
	return time.Time{}, errors.New(name + " must be an RFC 3339 time or a YYYY-MM-DD date")
}

func checkFilterText(name, v string) error {
	if len(v) > maxFilterText {
		return errors.New(name + " must be at most 256 bytes")
	}
	if strings.ContainsFunc(v, sanitize.IsControl) {
		return errors.New(name + " must not contain control characters")
	}
	return nil
}
