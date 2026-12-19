package protonapi

import (
	"context"

	gpa "github.com/ProtonMail/go-proton-api"

	"github.com/italolelis/proton-mail-mcp/internal/proton"
)

// Labels implements proton.Account.
func (a *Account) Labels(ctx context.Context) ([]proton.Label, error) {
	var out []proton.Label
	err := a.do(ctx, func(ctx context.Context, l *live) error {
		ls, err := l.client.GetLabels(ctx, gpa.LabelTypeLabel, gpa.LabelTypeFolder, gpa.LabelTypeSystem)
		for _, lb := range ls {
			out = append(out, label(lb))
		}
		return err
	})
	return out, err
}

func label(l gpa.Label) proton.Label {
	kind := proton.KindSystem
	switch l.Type {
	case gpa.LabelTypeLabel:
		kind = proton.KindLabel
	case gpa.LabelTypeFolder:
		kind = proton.KindFolder
	}
	return proton.Label{ID: l.ID, Name: l.Name, Kind: kind}
}

// CreateLabel implements proton.Account.
func (a *Account) CreateLabel(ctx context.Context, name string) (proton.Label, error) {
	var out proton.Label
	err := a.do(ctx, func(ctx context.Context, l *live) error {
		lb, err := l.client.CreateLabel(ctx, gpa.CreateLabelReq{Name: name, Type: gpa.LabelTypeLabel, Color: labelColor})
		out = label(lb)
		return err
	})
	return out, err
}

// labelColor is the colour of labels the Mail server creates: Proton requires one.
const labelColor = "#8080FF"

// LabelMessages implements proton.Account.
func (a *Account) LabelMessages(ctx context.Context, labelID string, messageIDs []string) error {
	return a.do(ctx, func(ctx context.Context, l *live) error {
		return missing(l.client.LabelMessages(ctx, messageIDs, labelID))
	})
}
