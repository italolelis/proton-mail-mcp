package protonapi

import (
	"context"
	"errors"
	"fmt"
	"net/mail"

	"github.com/ProtonMail/gluon/rfc822"
	gpa "github.com/ProtonMail/go-proton-api"
	"github.com/ProtonMail/gopenpgp/v2/crypto"

	"github.com/italolelis/proton-mail-mcp/internal/proton"
)

// CreateDraft implements proton.Account.
func (a *Account) CreateDraft(ctx context.Context, d proton.Draft) (proton.Message, error) {
	ctx, conv := withConversations(ctx)
	var out proton.Message
	err := a.do(ctx, func(ctx context.Context, l *live) error {
		kr, err := l.keyRing(d.AddressID)
		if err != nil {
			return err
		}
		req := gpa.CreateDraftReq{Message: template(d)}
		if d.ParentID != "" {
			req.ParentID = d.ParentID
			if req.Action, err = action(d.Action); err != nil {
				return err
			}
		}
		m, err := l.client.CreateDraft(ctx, kr, req)
		out = toMessage(m.MessageMetadata, conv)
		return err
	})
	return out, err
}

// UpdateDraft implements proton.Account.
func (a *Account) UpdateDraft(ctx context.Context, id string, d proton.Draft) (proton.Message, error) {
	ctx, conv := withConversations(ctx)
	var out proton.Message
	err := a.do(ctx, func(ctx context.Context, l *live) error {
		kr, err := l.keyRing(d.AddressID)
		if err != nil {
			return err
		}
		m, err := l.client.UpdateDraft(ctx, id, kr, gpa.UpdateDraftReq{Message: template(d)})
		out = toMessage(m.MessageMetadata, conv)
		return missing(err)
	})
	return out, err
}

func (l *live) keyRing(addressID string) (*crypto.KeyRing, error) {
	kr, ok := l.addrKRs[addressID]
	if !ok {
		return nil, fmt.Errorf("no unlocked key for address %s", addressID)
	}
	return kr, nil
}

func template(d proton.Draft) gpa.DraftTemplate {
	from := d.From
	return gpa.DraftTemplate{
		Subject:    d.Subject,
		Sender:     &from,
		ToList:     pointers(d.To),
		CCList:     pointers(d.CC),
		BCCList:    pointers(d.BCC),
		Body:       d.Body,
		MIMEType:   rfc822.TextPlain,
		ExternalID: d.ExternalID,
	}
}

func action(a proton.DraftAction) (gpa.CreateDraftAction, error) {
	switch a {
	case proton.Reply:
		return gpa.ReplyAction, nil
	case proton.ReplyAll:
		return gpa.ReplyAllAction, nil
	case proton.Forward:
		return gpa.ForwardAction, nil
	}
	return 0, errors.New("a draft with a parent needs a reply or forward action")
}

func pointers(as []mail.Address) []*mail.Address {
	out := make([]*mail.Address, len(as))
	for i := range as {
		out[i] = &as[i]
	}
	return out
}
