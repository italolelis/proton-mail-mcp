package mailbox

import (
	"context"
	"errors"
	"strings"
)

// LabelsPrefix is the IMAP namespace under which Bridge exposes Proton labels. Copying a message
// into a mailbox under it adds the label; anything else under Folders/ or a system mailbox is a
// location, and copying there moves the message.
const LabelsPrefix = "Labels/"

// TriageLabels are the only labels the Mail server may add, in canonical order.
var TriageLabels = []string{"Triage: Reply", "Triage: Waiting", "Triage: FYI", "Triage: Seen"}

// LabelMailbox is the IMAP mailbox name of a label.
func LabelMailbox(label string) string { return LabelsPrefix + label }

// ExistingTriageLabels returns the Triage labels present among folders, in canonical order.
func ExistingTriageLabels(folders []Folder) []string {
	present := map[string]bool{}
	for _, f := range folders {
		if name, ok := strings.CutPrefix(f.Name, LabelsPrefix); ok {
			present[name] = true
		}
	}
	out := []string{}
	for _, l := range TriageLabels {
		if present[l] {
			out = append(out, l)
		}
	}
	return out
}

// IsTriageLabel reports whether name is exactly one of TriageLabels.
func IsTriageLabel(name string) bool {
	for _, l := range TriageLabels {
		if l == name {
			return true
		}
	}
	return false
}

// ErrNoLabel means a label's mailbox does not exist yet.
var ErrNoLabel = errors.New("label does not exist")

// LabelWriter adds labels to messages. Errors wrap ErrUnavailable or ErrAuth when the mailbox
// cannot be used at all.
type LabelWriter interface {
	// AddLabel copies the message at loc into LabelMailbox(label), which adds the label and
	// leaves the message's folder and other labels as they are. On the connection that copies,
	// it re-checks loc: the folder's UIDVALIDITY must still be loc.UIDValidity and, when
	// messageID is not empty, the message at loc.UID must still carry it. ErrMessageGone means
	// the message is no longer at loc; ErrNoLabel that the label mailbox does not exist.
	AddLabel(ctx context.Context, loc Location, messageID, label string) error
	// CreateLabel creates LabelMailbox(label). A label that already exists is not an error.
	CreateLabel(ctx context.Context, label string) error
}
