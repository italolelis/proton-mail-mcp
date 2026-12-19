package protonapi

import (
	"context"

	gpa "github.com/ProtonMail/go-proton-api"

	"github.com/italolelis/proton-mail-mcp/internal/proton"
)

// LatestEventID implements proton.Account.
func (a *Account) LatestEventID(ctx context.Context) (string, error) {
	var id string
	err := a.do(ctx, func(ctx context.Context, l *live) (err error) {
		id, err = l.client.GetLatestEventID(ctx)
		return err
	})
	return id, err
}

// EventsSince implements proton.Account. One batch holds up to 50 of Proton's events.
func (a *Account) EventsSince(ctx context.Context, since string) (proton.Events, error) {
	ctx, conv := withConversations(ctx)
	out := proton.Events{Next: since}
	err := a.do(ctx, func(ctx context.Context, l *live) error {
		events, more, err := l.client.GetEvent(ctx, since)
		if err != nil {
			return err
		}
		out.More = more
		for _, e := range events {
			out.Next = e.EventID
			out.Refresh = out.Refresh || e.Refresh&gpa.RefreshMail != 0
			for _, m := range e.Messages {
				c := proton.MessageChange{Kind: change(m.Action), ID: m.ID}
				if c.Kind != proton.Deleted {
					m.Message.ID = m.ID
					c.Message = toMessage(m.Message, conv)
				}
				out.Messages = append(out.Messages, c)
			}
			for _, lb := range e.Labels {
				c := proton.LabelChange{Kind: change(lb.Action), ID: lb.ID}
				if c.Kind != proton.Deleted {
					c.Label = label(lb.Label)
				}
				out.Labels = append(out.Labels, c)
			}
		}
		return nil
	})
	return out, err
}

func change(a gpa.EventAction) proton.ChangeKind {
	switch a {
	case gpa.EventDelete:
		return proton.Deleted
	case gpa.EventCreate:
		return proton.Created
	}
	return proton.Updated
}
