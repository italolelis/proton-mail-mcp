//go:build integration

package integration

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-message/mail"

	"github.com/italolelis/proton-mail-mcp/internal/drafts"
)

func bodyText(t *testing.T, raw []byte) (subject, body string) {
	t.Helper()
	mr, err := mail.CreateReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	subject, _ = mr.Header.Subject()
	p, err := mr.NextPart()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(p.Body)
	return subject, string(b)
}

// TestBridgeReplacesAServerDraftAndTrashesTheOldVersion is the check ticket #8 asks for: create a
// disposable New draft, replace it twice through Update, and check that Drafts holds exactly the
// newest version under the same draft ID while the older versions sit in Trash. It touches only
// the draft it creates.
func TestBridgeReplacesAServerDraftAndTrashesTheOldVersion(t *testing.T) {
	cfg := liveConfig(t)
	ctx := context.Background()
	svc := service(t, cfg)
	stamp := time.Now().Format(time.RFC3339)

	d, err := svc.CreateNew(ctx, drafts.NewDraft{
		To: []string{cfg.PrimaryAddress}, Subject: "mail-mcp replace draft v1 " + stamp, Body: "Version one.",
	})
	if err != nil {
		t.Fatalf("CreateNew: %v", err)
	}
	c := raw(t, cfg)
	t.Cleanup(func() {
		for _, m := range fetchByMessageID(t, c, "Drafts", d.ID) {
			trash(t, c, m.UID)
		}
	})

	for i, v := range []struct{ subject, body string }{
		{"mail-mcp replace draft v2 " + stamp, "Version two."},
		{"", "Version three."},
	} {
		got, err := svc.Update(ctx, drafts.Update{ID: d.ID, Subject: v.subject, Body: v.body})
		if err != nil {
			t.Fatalf("Update %d: %v", i+2, err)
		}
		if got.ID != d.ID || got.Kind != drafts.New || !got.Unsent {
			t.Errorf("Update %d returned %+v", i+2, got)
		}
	}

	current := fetchByMessageID(t, c, "Drafts", d.ID)
	if len(current) != 1 {
		t.Fatalf("%d Drafts items carry the marker, want 1", len(current))
	}
	section := &imap.FetchItemBodySection{Peek: true}
	subject, body := bodyText(t, current[0].FindBodySection(section))
	t.Logf("observed current draft: subject=%q body=%q flags=%v", subject, body, current[0].Flags)
	if subject != "mail-mcp replace draft v2 "+stamp || !strings.Contains(body, "Version three.") {
		t.Errorf("current draft = %q / %q, want the v2 subject and the third body", subject, body)
	}

	trashed := fetchByMessageID(t, c, "Trash", d.ID)
	t.Logf("observed %d versions in Trash", len(trashed))
	if len(trashed) != 2 {
		t.Errorf("%d versions in Trash, want the two older ones", len(trashed))
	}
	if again, err := service(t, cfg).Resolve(ctx, d.ID); err != nil || again.Kind != drafts.New {
		t.Errorf("Resolve from a fresh process after replacement: %+v %v", again, err)
	}
}
