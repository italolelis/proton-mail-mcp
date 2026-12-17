package app_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/italolelis/proton-mail-mcp/internal/testkit"
)

func subjects(out listThreadsOut) []string {
	s := []string{}
	for _, t := range out.Threads {
		s = append(s, t.Subject)
	}
	return s
}

func wantSubjects(t *testing.T, out listThreadsOut, want ...string) {
	t.Helper()
	got := subjects(out)
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("threads = %q, want %q", got, want)
	}
}

func TestListThreadsFiltersBySubject(t *testing.T) {
	h := testkit.Start(t)
	seedExchange(t, h)

	wantSubjects(t, listThreads(t, h, map[string]any{"subject": "PROJECT"}), "Project plan")
	wantSubjects(t, listThreads(t, h, map[string]any{"subject": "nothing like this"}))
}

func TestListThreadsFiltersBySender(t *testing.T) {
	h := testkit.Start(t)
	seedExchange(t, h)

	wantSubjects(t, listThreads(t, h, map[string]any{"from": "BOB@elsewhere"}), "Unrelated")
	// The display name matches too.
	wantSubjects(t, listThreads(t, h, map[string]any{"from": "ann"}), "Project plan")
}

func TestListThreadsFiltersByRecipientInToOrCc(t *testing.T) {
	h := testkit.Start(t)
	h.IMAP.Append("INBOX", msg{
		id: "<to-1@sender.test>", from: "ann@sender.test", to: "carol@team.test",
		subject: "To Carol", date: rfcDate(1), body: "x\n",
	}.raw(), seen(), day(1))
	h.IMAP.Append("INBOX", "Message-ID: <cc-1@sender.test>\r\nFrom: ann@sender.test\r\n"+
		"To: dave@team.test\r\nCc: Carol <carol@team.test>\r\nSubject: Cc Carol\r\nDate: "+rfcDate(2)+
		"\r\n\r\nx\r\n", seen(), day(2))
	h.IMAP.Append("INBOX", msg{
		id: "<to-2@sender.test>", from: "ann@sender.test", to: "dave@team.test",
		subject: "To Dave", date: rfcDate(3), body: "x\n",
	}.raw(), seen(), day(3))

	wantSubjects(t, listThreads(t, h, map[string]any{"to": "carol@"}), "Cc Carol", "To Carol")
}

// seedDays stores one single-message Thread per day n, subject "Day n", dated at base + n days.
func seedDays(t *testing.T, h *testkit.Harness, days ...int) {
	t.Helper()
	for _, n := range days {
		h.IMAP.Append("INBOX", msg{
			id: fmt.Sprintf("<day-%d@sender.test>", n), from: "ann@sender.test", to: testkit.PrimaryAddress,
			subject: fmt.Sprintf("Day %d", n), date: rfcDate(n), body: "x\n",
		}.raw(), seen(), day(n))
	}
}

func TestListThreadsFiltersByTimeRangeSinceInclusiveUntilExclusive(t *testing.T) {
	h := testkit.Start(t)
	seedDays(t, h, 1, 2, 3, 4)
	ts := func(n int) string { return day(n).Format(time.RFC3339) }

	wantSubjects(t, listThreads(t, h, map[string]any{"since": ts(2), "until": ts(4)}), "Day 3", "Day 2")
	wantSubjects(t, listThreads(t, h, map[string]any{"since": ts(3)}), "Day 4", "Day 3")
	wantSubjects(t, listThreads(t, h, map[string]any{"until": ts(2)}), "Day 1")
	// One second either side of a message moves it in or out of the range.
	wantSubjects(t, listThreads(t, h, map[string]any{
		"since": day(2).Add(time.Second).Format(time.RFC3339),
		"until": day(3).Add(time.Second).Format(time.RFC3339),
	}), "Day 3")
	// Offsets other than UTC name the same instant.
	wantSubjects(t, listThreads(t, h, map[string]any{
		"since": day(4).In(time.FixedZone("", -10*3600)).Format(time.RFC3339),
	}), "Day 4")
	// A bare date is midnight UTC.
	wantSubjects(t, listThreads(t, h, map[string]any{"until": day(2).Format(time.DateOnly)}), "Day 1")
}

func TestListThreadsRejectsInvalidTimeRanges(t *testing.T) {
	h := testkit.Start(t)
	cs := h.Connect(t)
	for _, args := range []map[string]any{
		{"since": "yesterday"},
		{"until": "2026-13-01"},
		{"since": day(3).Format(time.RFC3339), "until": day(2).Format(time.RFC3339)},
		{"since": day(3).Format(time.RFC3339), "until": day(3).Format(time.RFC3339)},
	} {
		if res := h.Call(t, cs, "list_threads", args); !res.IsError {
			t.Errorf("list_threads(%v) accepted", args)
		}
	}
}

func TestListThreadsFiltersUnreadOnlyAndKeepsMailUnread(t *testing.T) {
	h := testkit.Start(t)
	answer := seedExchange(t, h)

	out := listThreads(t, h, map[string]any{"unread_only": true})
	wantSubjects(t, out, "Project plan")
	if len(out.Threads) == 1 && (!out.Threads[0].Unread || out.Threads[0].MessageCount != 3) {
		t.Errorf("unread thread listed as read: %+v", out.Threads[0])
	}
	if h.IMAP.Seen("INBOX", answer) {
		t.Error("listing marked the unread answer as read")
	}
	wantSubjects(t, listThreads(t, h, map[string]any{"unread_only": false}), "Project plan", "Unrelated")
}

func TestListThreadsFiltersByTriageLabelAndTheThreadReadsWhole(t *testing.T) {
	h := testkit.Start(t)
	seedExchange(t, h) // labels only the original message "Triage: Reply"
	h.IMAP.CreateMailbox("Labels/Triage: FYI")

	out := listThreads(t, h, map[string]any{"label": "Triage: Reply"})
	wantSubjects(t, out, "Project plan")
	if len(out.Threads) != 1 {
		return
	}
	got := readThread(t, h, out.Threads[0].ThreadID)
	if len(got.Messages) != 3 {
		t.Errorf("read_thread of a labelled Thread returned %d messages, want 3", len(got.Messages))
	}

	wantSubjects(t, listThreads(t, h, map[string]any{"label": "Triage: FYI"}))
	// A Triage label that does not exist yet labels nothing.
	wantSubjects(t, listThreads(t, h, map[string]any{"label": "Triage: Waiting"}))

	cs := h.Connect(t)
	for _, bad := range []string{"Work", "Folders/Work", "../INBOX"} {
		if res := h.Call(t, cs, "list_threads", map[string]any{"label": bad}); !res.IsError {
			t.Errorf("label %q accepted", bad)
		}
	}
}

func TestCombinedFiltersMustAllHoldForOneMessage(t *testing.T) {
	h := testkit.Start(t)
	seedExchange(t, h)
	ts := func(n int) string { return day(n).Format(time.RFC3339) }

	for _, c := range []struct {
		args map[string]any
		want []string
	}{
		{map[string]any{"from": "ann", "unread_only": true, "since": ts(3)}, []string{"Project plan"}},
		{map[string]any{"from": "bob", "unread_only": true}, nil},
		{map[string]any{"label": "Triage: Reply", "subject": "plan", "until": ts(2)}, []string{"Project plan"}},
		// The labelled message is not a reply; the reply is not labelled.
		{map[string]any{"label": "Triage: Reply", "subject": "Re:"}, nil},
		// The owner's reply is the only message to Ann, but it is read.
		{map[string]any{"to": "ann@sender.test", "unread_only": true}, nil},
		{map[string]any{"to": "ann@sender.test", "from": "owner@", "subject": "plan"}, []string{"Project plan"}},
	} {
		got := subjects(listThreads(t, h, c.args))
		if fmt.Sprint(got) != fmt.Sprint(append([]string{}, c.want...)) {
			t.Errorf("list_threads(%v) = %q, want %q", c.args, got, c.want)
		}
	}
}

// seedLongThread stores an older single-message Thread "Older" and then a Thread "Busy" of n
// messages, all from Ann and newer than "Older", so the newest pages of any folder listing hold
// only "Busy".
func seedLongThread(t *testing.T, h *testkit.Harness, n int) {
	t.Helper()
	h.IMAP.Append("INBOX", msg{
		id: "<older-1@sender.test>", from: "Ann <ann@sender.test>", to: testkit.PrimaryAddress,
		subject: "Older", date: rfcDate(0), body: "x\n",
	}.raw(), seen(), day(0))
	for i := range n {
		m := msg{
			id: fmt.Sprintf("<busy-%d@sender.test>", i), from: "Ann <ann@sender.test>", to: testkit.PrimaryAddress,
			subject: "Busy", date: day(1).Add(time.Duration(i) * time.Minute).Format(time.RFC1123Z), body: "x\n",
		}
		if i > 0 {
			m.subject, m.inReplyTo, m.references = "Re: Busy", "<busy-0@sender.test>", "<busy-0@sender.test>"
		}
		h.IMAP.Append("INBOX", m.raw(), seen(), day(1).Add(time.Duration(i)*time.Minute))
	}
}

func TestListThreadsFindsMatchesBeyondTheFirstPage(t *testing.T) {
	h := testkit.Start(t)
	seedLongThread(t, h, 650)

	for _, args := range []map[string]any{
		{"limit": 2},
		{"limit": 2, "from": "ann@sender.test"},
		{"limit": 5, "since": day(0).Format(time.RFC3339)},
	} {
		out := listThreads(t, h, args)
		got := subjects(out)
		if fmt.Sprint(got) != fmt.Sprint([]string{"Busy", "Older"}) {
			t.Errorf("list_threads(%v) = %q, want [Busy Older]", args, got)
			continue
		}
		if out.Threads[0].MessageCount != 650 || out.Threads[0].ThreadID == out.Threads[1].ThreadID {
			t.Errorf("list_threads(%v): Busy summary = %+v, want one Thread of 650", args, out.Threads[0])
		}
	}
}

func TestListThreadsLimitCountsDistinctMatchingThreads(t *testing.T) {
	h := testkit.Start(t)
	seedLongThread(t, h, 250)

	wantSubjects(t, listThreads(t, h, map[string]any{"limit": 1, "from": "ann"}), "Busy")
	wantSubjects(t, listThreads(t, h, map[string]any{"limit": 2, "from": "ann"}), "Busy", "Older")
	wantSubjects(t, listThreads(t, h, map[string]any{"limit": 3, "from": "ann"}), "Busy", "Older")
	wantSubjects(t, listThreads(t, h, map[string]any{"limit": 1, "subject": "Older"}), "Older")
}

func TestListingFetchesNoMessageBodies(t *testing.T) {
	h := testkit.Start(t)
	seedExchange(t, h)

	before := h.IMAP.BodyFetches()
	for _, args := range []map[string]any{
		{},
		{"subject": "plan", "from": "ann", "to": "owner", "unread_only": true},
		{"label": "Triage: Reply", "since": day(0).Format(time.RFC3339), "until": day(9).Format(time.RFC3339)},
	} {
		listThreads(t, h, args)
	}
	if n := h.IMAP.BodyFetches() - before; n != 0 {
		t.Errorf("list_threads fetched %d message bodies, want none", n)
	}

	// The probe does see body fetches.
	out := listThreads(t, h, map[string]any{"subject": "Unrelated"})
	readThread(t, h, out.Threads[0].ThreadID)
	if h.IMAP.BodyFetches() == before {
		t.Error("read_thread fetched no body: the probe is blind")
	}
}
