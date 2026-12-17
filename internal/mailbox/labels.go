package mailbox

import "strings"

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
