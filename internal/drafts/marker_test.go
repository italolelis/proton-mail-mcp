package drafts_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/italolelis/proton-mail-mcp/internal/drafts"
)

const secret = "test-draft-secret-0123456789abcdef"

func TestOwnershipNeedsTheServerSecretNotJustTheMarkerShape(t *testing.T) {
	codec := drafts.NewCodec(secret)
	genuine := codec.Mint(drafts.New)
	parts := strings.Split(genuine.ID, ".")
	forged := strings.Join([]string{parts[0], "n", "aaaaaaaaaaaaaaaaaaaaaaaaaa", parts[3]}, ".")
	kindSwapped := strings.Join([]string{parts[0], "r", parts[2], parts[3]}, ".")

	for _, id := range []string{forged, kindSwapped, forged + "@example.test", "user-draft-1@example.test", "user-draft-1", ""} {
		if _, err := codec.Verify(id); !errors.Is(err, drafts.ErrNotServerDraft) {
			t.Errorf("Verify(%q) = %v, want ErrNotServerDraft", id, err)
		}
	}
	if _, err := drafts.NewCodec("another-secret-0123456789abcdefgh").Verify(genuine.ID); !errors.Is(err, drafts.ErrNotServerDraft) {
		t.Errorf("a server with another secret claimed the draft: %v", err)
	}
}

func TestAMarkerVerifiesWithOrWithoutItsDomainAndAngleBrackets(t *testing.T) {
	codec := drafts.NewCodec(secret)
	m := codec.Mint(drafts.Reply)
	for _, id := range []string{m.ID, m.MessageID("example.test"), "<" + m.MessageID("example.test") + ">"} {
		got, err := codec.Verify(id)
		if err != nil || got.ID != m.ID || got.Kind != drafts.Reply {
			t.Errorf("Verify(%q) = %+v, %v; want the reply marker %q", id, got, err, m.ID)
		}
	}
}
