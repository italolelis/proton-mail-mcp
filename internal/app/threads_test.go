package app_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"

	"github.com/italolelis/proton-mail-mcp/internal/testkit"
)

type threadSummary struct {
	ThreadID     string    `json:"thread_id"`
	Subject      string    `json:"subject"`
	MessageCount int       `json:"message_count"`
	Unread       bool      `json:"unread"`
	LastDate     time.Time `json:"last_date"`
}

type listThreadsOut struct {
	Threads []threadSummary `json:"threads"`
}

type attachmentOut struct {
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Size        int    `json:"size"`
}

type threadMessage struct {
	MessageID     string          `json:"message_id"`
	Direction     string          `json:"direction"`
	From          string          `json:"from"`
	To            []string        `json:"to"`
	Subject       string          `json:"subject"`
	Date          time.Time       `json:"date"`
	Unread        bool            `json:"unread"`
	Body          string          `json:"body"`
	BodyTruncated bool            `json:"body_truncated"`
	Attachments   []attachmentOut `json:"attachments"`
	// AttachmentsTruncated is a pointer so a missing field fails the tests that read it.
	AttachmentsTruncated *bool `json:"attachments_truncated"`
}

type readThreadOut struct {
	ThreadID string          `json:"thread_id"`
	Subject  string          `json:"subject"`
	Messages []threadMessage `json:"messages"`
	Note     string          `json:"note"`
}

// msg is a test message; raw renders it as RFC 5322 with CRLF line endings.
type msg struct {
	id, from, to, cc, subject, date string
	inReplyTo, references           string
	internalID                      string
	contentType                     string
	body                            string
	replyTo                         string
}

var base = time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)

func (m msg) raw() string {
	var b strings.Builder
	w := func(k, v string) {
		if v != "" {
			fmt.Fprintf(&b, "%s: %s\r\n", k, v)
		}
	}
	w("Message-ID", m.id)
	w("From", m.from)
	w("To", m.to)
	w("Cc", m.cc)
	w("Reply-To", m.replyTo)
	w("Subject", m.subject)
	w("Date", m.date)
	w("In-Reply-To", m.inReplyTo)
	w("References", m.references)
	w("X-Pm-Internal-Id", m.internalID)
	w("MIME-Version", "1.0")
	ct := m.contentType
	if ct == "" {
		ct = "text/plain; charset=utf-8"
	}
	w("Content-Type", ct)
	b.WriteString("\r\n")
	b.WriteString(strings.ReplaceAll(m.body, "\n", "\r\n"))
	return b.String()
}

func day(n int) time.Time { return base.Add(time.Duration(n) * 24 * time.Hour) }

func rfcDate(n int) string { return day(n).Format(time.RFC1123Z) }

func seen() []imap.Flag { return []imap.Flag{imap.FlagSeen} }

func listThreads(t *testing.T, h *testkit.Harness, args map[string]any) listThreadsOut {
	t.Helper()
	res := h.Call(t, h.Connect(t), "list_threads", args)
	if res.IsError {
		t.Fatalf("list_threads returned a tool error: %s", testkit.Text(res))
	}
	var out listThreadsOut
	testkit.Structured(t, res, &out)
	return out
}

func readThread(t *testing.T, h *testkit.Harness, id string) readThreadOut {
	t.Helper()
	res := h.Call(t, h.Connect(t), "read_thread", map[string]any{"thread_id": id})
	if res.IsError {
		t.Fatalf("read_thread returned a tool error: %s", testkit.Text(res))
	}
	var out readThreadOut
	testkit.Structured(t, res, &out)
	return out
}

func TestListedThreadCanBeReadInAnotherSession(t *testing.T) {
	onEachBackend(t, func(t *testing.T, _ backend, h *testkit.Harness) {
		deliver(t, h, msg{
			id: "<hello-1@sender.test>", from: "Ann <ann@sender.test>", to: testkit.PrimaryAddress,
			subject: "Hello", date: rfcDate(0), body: "Hi there.\n",
		}, delivery{at: day(0)})

		list := listThreads(t, h, map[string]any{"limit": 10})
		if len(list.Threads) != 1 {
			t.Fatalf("%d threads, want 1: %+v", len(list.Threads), list.Threads)
		}
		th := list.Threads[0]
		if th.Subject != "Hello" || th.MessageCount != 1 || th.ThreadID == "" {
			t.Errorf("thread summary = %+v", th)
		}

		// readThread opens a new MCP session.
		got := readThread(t, h, th.ThreadID)
		if got.ThreadID != th.ThreadID || len(got.Messages) != 1 {
			t.Fatalf("read_thread = %+v", got)
		}
		m := got.Messages[0]
		if m.From != "ann@sender.test" || m.Direction != "received" || !strings.Contains(m.Body, "Hi there.") {
			t.Errorf("message = %+v", m)
		}
		if got.Note == "" {
			t.Error("read_thread does not mark message content as untrusted data")
		}
	})
}

// seedExchange stores a three-message exchange: a received original (also labeled "Triage:
// Reply", and on Bridge copied to a folder, as Bridge shows one message in several mailboxes),
// the owner's reply in Sent, and a received answer. It also stores an unrelated message. It
// returns the unread answer.
func seedExchange(t *testing.T, h *testkit.Harness) delivered {
	t.Helper()
	addLabel(t, h, "Triage: Reply")
	if h.IMAP != nil {
		h.IMAP.CreateMailbox("Folders/Work")
	}
	deliver(t, h, msg{
		id: "<plan-1@sender.test>", from: "Ann <ann@sender.test>", to: testkit.PrimaryAddress,
		subject: "Project plan", date: rfcDate(1), internalID: "pm-original",
		references: "<pm-original@protonmail.internalid>", body: "Can you review the plan?\n",
	}, delivery{at: day(1), labels: []string{"Triage: Reply"}, folders: []string{"Work"}})
	deliver(t, h, msg{
		id: "<reply-2@example.test>", from: testkit.PrimaryAddress, to: "ann@sender.test",
		subject: "Re: Project plan", date: rfcDate(2), internalID: "pm-reply",
		inReplyTo: "<plan-1@sender.test>", references: "<plan-1@sender.test> <pm-reply@protonmail.internalid>",
		body: "Looks good, one question.\n",
	}, delivery{sent: true, at: day(2)})
	answer := deliver(t, h, msg{
		id: "<answer-3@sender.test>", from: "Ann <ann@sender.test>", to: testkit.PrimaryAddress,
		subject: "Re: Project plan", date: rfcDate(3), internalID: "pm-answer",
		inReplyTo: "<reply-2@example.test>", references: "<plan-1@sender.test> <reply-2@example.test>",
		body: "Answered inline.\n",
	}, delivery{unread: true, at: day(3)})
	deliver(t, h, msg{
		id: "<other-1@elsewhere.test>", from: "bob@elsewhere.test", to: testkit.PrimaryAddress,
		subject: "Unrelated", date: rfcDate(0), body: "Something else.\n",
	}, delivery{at: day(0)})
	return answer
}

func TestThreadSpansReceivedAndSentWithoutDuplicateCopies(t *testing.T) {
	onEachBackend(t, func(t *testing.T, b backend, h *testkit.Harness) {
		seedExchange(t, h)

		list := listThreads(t, h, map[string]any{"limit": 10})
		if len(list.Threads) != 2 {
			t.Fatalf("%d threads, want 2: %+v", len(list.Threads), list.Threads)
		}
		plan := list.Threads[0]
		if plan.Subject != "Project plan" || plan.MessageCount != 3 || !plan.LastDate.Equal(day(3)) {
			t.Errorf("newest thread = %+v, want Project plan with 3 messages", plan)
		}
		if list.Threads[1].Subject != "Unrelated" || list.Threads[1].MessageCount != 1 {
			t.Errorf("second thread = %+v", list.Threads[1])
		}

		if !b.reads {
			return
		}
		got := readThread(t, h, plan.ThreadID)
		var dirs, ids []string
		for _, m := range got.Messages {
			dirs = append(dirs, m.Direction)
			ids = append(ids, m.MessageID)
		}
		if want := "plan-1@sender.test reply-2@example.test answer-3@sender.test"; strings.Join(ids, " ") != want {
			t.Errorf("message ids = %v, want %s (oldest first, each once)", ids, want)
		}
		if want := "received sent received"; strings.Join(dirs, " ") != want {
			t.Errorf("directions = %v, want %s", dirs, want)
		}
		if got.Subject != "Project plan" {
			t.Errorf("subject = %q", got.Subject)
		}
	})
}

func TestThreadWhoseRootIsMissingIsStillFound(t *testing.T) {
	h := testkit.Start(t)
	// Only replies are in the mailbox; both name the same absent original.
	h.IMAP.Append("INBOX", msg{
		id: "<r1@sender.test>", from: "ann@sender.test", to: testkit.PrimaryAddress, subject: "Re: Lost",
		date: rfcDate(1), references: "<lost-root@sender.test>", body: "one\n",
	}.raw(), seen(), day(1))
	h.IMAP.Append("Sent", msg{
		id: "<r2@example.test>", from: testkit.PrimaryAddress, to: "ann@sender.test", subject: "Re: Lost",
		date: rfcDate(2), references: "<lost-root@sender.test> <r1@sender.test>", body: "two\n",
	}.raw(), seen(), day(2))

	list := listThreads(t, h, nil)
	if len(list.Threads) != 1 || list.Threads[0].MessageCount != 2 {
		t.Fatalf("threads = %+v, want one with 2 messages", list.Threads)
	}
	if got := readThread(t, h, list.Threads[0].ThreadID); len(got.Messages) != 2 {
		t.Errorf("read %d messages, want 2", len(got.Messages))
	}
}

func TestReadingAThreadKeepsUnreadMailUnread(t *testing.T) {
	onEachBackend(t, func(t *testing.T, _ backend, h *testkit.Harness) {
		answer := seedExchange(t, h)

		list := listThreads(t, h, nil)
		if !list.Threads[0].Unread {
			t.Errorf("thread with an unread message listed as read: %+v", list.Threads[0])
		}
		got := readThread(t, h, list.Threads[0].ThreadID)

		last := got.Messages[len(got.Messages)-1]
		if !last.Unread || got.Messages[0].Unread {
			t.Errorf("unread flags = %v/%v, want only the last message unread", got.Messages[0].Unread, last.Unread)
		}
		if !stillUnread(t, h, answer) {
			t.Error("read_thread marked the unread message as read")
		}
		if again := readThread(t, h, list.Threads[0].ThreadID); !again.Messages[len(again.Messages)-1].Unread {
			t.Error("a second read_thread shows the unread message as read")
		}
	})
}

// readOnly delivers m, received and read, as the mailbox's only message and reads it back.
func readOnly(t *testing.T, h *testkit.Harness, m msg) threadMessage {
	t.Helper()
	deliver(t, h, m, delivery{at: day(1)})
	list := listThreads(t, h, nil)
	if len(list.Threads) != 1 {
		t.Fatalf("%d threads, want 1", len(list.Threads))
	}
	got := readThread(t, h, list.Threads[0].ThreadID)
	if len(got.Messages) != 1 {
		t.Fatalf("%d messages, want 1", len(got.Messages))
	}
	return got.Messages[0]
}

func TestHTMLBodyBecomesPlainTextWithLinkTextAndDomainOnly(t *testing.T) {
	onEachBackend(t, func(t *testing.T, _ backend, h *testkit.Harness) {
		m := readOnly(t, h, msg{
			id: "<html-1@sender.test>", from: "ann@sender.test", to: testkit.PrimaryAddress, subject: "Reset",
			date: rfcDate(1), contentType: "text/html; charset=utf-8",
			body: `<html><head><title>T</title><style>p{color:red}</style></head><body>` +
				`<p>Hi &amp; welcome</p><p>Click <a href="https://Evil.example.com/reset?token=SECRET123">here to reset</a> now.</p>` +
				`<p>Or open <a href="https://evil.example.com/x">https://evil.example.com/raw?token=TEXT456</a>.</p>` +
				`<img src="https://tracker.example.net/pixel.gif" alt="ALT-TEXT"><script>alert("SCRIPT")</script><div>Bye</div></body></html>`,
		})

		for _, want := range []string{
			"Hi & welcome", "Click here to reset [link: evil.example.com] now.", "Or open [link: evil.example.com]", "Bye",
		} {
			if !strings.Contains(m.Body, want) {
				t.Errorf("body %q does not contain %q", m.Body, want)
			}
		}
		for _, leak := range []string{"SECRET123", "TEXT456", "/reset", "/raw", "tracker.example.net", "ALT-TEXT", "SCRIPT", "color:red", "<p>"} {
			if strings.Contains(m.Body, leak) {
				t.Errorf("body %q leaks %q", m.Body, leak)
			}
		}
	})
}

func TestPlainTextURLsAreReducedToTheirDomain(t *testing.T) {
	onEachBackend(t, func(t *testing.T, _ backend, h *testkit.Harness) {
		m := readOnly(t, h, msg{
			id: "<plain-1@sender.test>", from: "ann@sender.test", to: testkit.PrimaryAddress, subject: "Link",
			date: rfcDate(1), body: "Open https://login.example.org/session?key=TOKEN42 today.\n",
		})
		if !strings.Contains(m.Body, "Open [link: login.example.org] today.") || strings.Contains(m.Body, "TOKEN42") {
			t.Errorf("body = %q", m.Body)
		}
	})
}

func TestLongBodiesAreCapped(t *testing.T) {
	onEachBackend(t, func(t *testing.T, _ backend, h *testkit.Harness) {
		m := readOnly(t, h, msg{
			id: "<long-1@sender.test>", from: "ann@sender.test", to: testkit.PrimaryAddress, subject: "Long",
			date: rfcDate(1), body: strings.Repeat("abcdefghi\n", 5000),
		})
		if !m.BodyTruncated {
			t.Error("a 50,000 character body is not marked truncated")
		}
		if n := len([]rune(m.Body)); n < 19000 || n > 20100 {
			t.Errorf("rendered body has %d characters, want about 20,000", n)
		}
	})
}

func TestAttachmentsAreMetadataAndInlineImagesAreOmitted(t *testing.T) {
	h := testkit.Start(t)
	body := strings.Join([]string{
		"--outer",
		"Content-Type: multipart/related; boundary=rel",
		"",
		"--rel",
		"Content-Type: text/html; charset=utf-8",
		"",
		`<p>See the logo <img src="cid:logo"> and the report.</p>`,
		"--rel",
		"Content-Type: image/png",
		"Content-Disposition: inline",
		"Content-ID: <logo>",
		"Content-Transfer-Encoding: base64",
		"",
		"SU5MSU5FLUlNQUdFLUJZVEVT",
		"--rel--",
		"--outer",
		`Content-Type: application/pdf; name="report.pdf"`,
		`Content-Disposition: attachment; filename="report.pdf"`,
		"Content-Transfer-Encoding: base64",
		"",
		"QVRUQUNITUVOVC1DT05URU5ULUNBTkFSWQ==",
		"--outer--",
		"",
	}, "\n")
	m := readOnly(t, h, msg{
		id: "<att-1@sender.test>", from: "ann@sender.test", to: testkit.PrimaryAddress, subject: "Report",
		date: rfcDate(1), contentType: `multipart/mixed; boundary=outer`, body: body,
	})

	if !strings.Contains(m.Body, "See the logo and the report.") {
		t.Errorf("body = %q", m.Body)
	}
	if len(m.Attachments) != 1 {
		t.Fatalf("attachments = %+v, want only the PDF", m.Attachments)
	}
	if m.AttachmentsTruncated == nil || *m.AttachmentsTruncated {
		t.Errorf("attachments_truncated = %v, want false for a message read whole", m.AttachmentsTruncated)
	}
	a := m.Attachments[0]
	if a.Filename != "report.pdf" || a.ContentType != "application/pdf" || a.Size != len("ATTACHMENT-CONTENT-CANARY") {
		t.Errorf("attachment = %+v", a)
	}
	for _, leak := range []string{"ATTACHMENT-CONTENT-CANARY", "QVRUQUNITUVOVC1DT05URU5ULUNBTkFSWQ", "INLINE-IMAGE-BYTES", "SU5MSU5F"} {
		if strings.Contains(m.Body, leak) {
			t.Errorf("body leaks %q", leak)
		}
	}
}

func TestAttachmentsPastTheReadCapAreSignalled(t *testing.T) {
	h := testkit.Start(t)
	big := strings.Repeat(strings.Repeat("A", 76)+"\n", 6<<20/77)
	body := strings.Join([]string{
		"--outer",
		"Content-Type: text/plain; charset=utf-8",
		"",
		"Two files attached.",
		"--outer",
		`Content-Type: application/octet-stream; name="big.bin"`,
		`Content-Disposition: attachment; filename="big.bin"`,
		"Content-Transfer-Encoding: base64",
		"",
		big,
		"--outer",
		`Content-Type: application/pdf; name="late.pdf"`,
		`Content-Disposition: attachment; filename="late.pdf"`,
		"Content-Transfer-Encoding: base64",
		"",
		"QVRUQUNITUVOVC1DT05URU5ULUNBTkFSWQ==",
		"--outer--",
		"",
	}, "\n")
	m := readOnly(t, h, msg{
		id: "<att-big@sender.test>", from: "ann@sender.test", to: testkit.PrimaryAddress, subject: "Files",
		date: rfcDate(1), contentType: `multipart/mixed; boundary=outer`, body: body,
	})

	if m.AttachmentsTruncated == nil || !*m.AttachmentsTruncated {
		t.Errorf("attachments_truncated = %v, want true when the message is larger than the read cap", m.AttachmentsTruncated)
	}
	for _, a := range m.Attachments {
		if a.Filename == "late.pdf" {
			t.Errorf("attachment %q past the read cap was listed; the test needs it out of reach", a.Filename)
		}
	}
}

func TestListThreadsHonoursTheLimit(t *testing.T) {
	onEachBackend(t, func(t *testing.T, _ backend, h *testkit.Harness) {
		for i, subj := range []string{"First", "Second", "Third"} {
			deliver(t, h, msg{
				id: fmt.Sprintf("<lim-%d@sender.test>", i), from: "ann@sender.test", to: testkit.PrimaryAddress,
				subject: subj, date: rfcDate(i), body: "x\n",
			}, delivery{at: day(i)})
		}

		list := listThreads(t, h, map[string]any{"limit": 2})
		if len(list.Threads) != 2 || list.Threads[0].Subject != "Third" || list.Threads[1].Subject != "Second" {
			t.Errorf("threads = %+v, want the 2 most recent", list.Threads)
		}

		cs := h.Connect(t)
		for _, bad := range []int{-1, 101} {
			if res := h.Call(t, cs, "list_threads", map[string]any{"limit": bad}); !res.IsError {
				t.Errorf("limit %d accepted", bad)
			}
		}
	})
}

func TestReadThreadRejectsUnknownAndMalformedIDs(t *testing.T) {
	h := testkit.Start(t)
	seedExchange(t, h)
	cs := h.Connect(t)

	cases := []struct{ id, outcome string }{
		{"not-a-thread-id-canary", "invalid_input"},
		{"t1.!!!", "invalid_input"},
		{"t1.bW5vYm9keUBub3doZXJlLnRlc3Q", "not_found"}, // a well-formed ID of an absent Thread
	}
	for _, c := range cases {
		res := h.Call(t, cs, "read_thread", map[string]any{"thread_id": c.id})
		if !res.IsError {
			t.Errorf("read_thread(%q) succeeded", c.id)
		}
		if strings.Contains(testkit.Text(res), c.id) {
			t.Errorf("error for %q echoes the ID: %s", c.id, testkit.Text(res))
		}
	}
	recs := toolCalls(t, h)
	if len(recs) != len(cases) {
		t.Fatalf("%d tool_call records, want %d", len(recs), len(cases))
	}
	for i, c := range cases {
		if recs[i]["outcome"] != c.outcome {
			t.Errorf("read_thread(%q) audited as %v, want %s", c.id, recs[i], c.outcome)
		}
		if _, ok := recs[i]["thread_id"]; ok {
			t.Errorf("audit record for an unresolved ID carries a thread_id: %v", recs[i])
		}
	}
}

func TestThreadToolsReportAnUnavailableMailbox(t *testing.T) {
	h := testkit.Start(t)
	h.IMAP.Down()
	cs := h.Connect(t)

	for _, call := range []struct {
		tool string
		args map[string]any
	}{
		{"list_threads", nil},
		{"read_thread", map[string]any{"thread_id": "t1.bW5vYm9keUBub3doZXJlLnRlc3Q"}},
	} {
		if res := h.Call(t, cs, call.tool, call.args); !res.IsError {
			t.Errorf("%s succeeded while Bridge is down", call.tool)
		}
	}
	for _, r := range toolCalls(t, h) {
		if r["outcome"] != "backend_unavailable" {
			t.Errorf("record %v, want backend_unavailable", r)
		}
	}
}

func TestThreadAuditRecordsCarryTheThreadIDButNoMailContent(t *testing.T) {
	onEachBackend(t, func(t *testing.T, _ backend, h *testkit.Harness) {
		seedExchange(t, h)

		list := listThreads(t, h, nil)
		id := list.Threads[0].ThreadID
		readThread(t, h, id)

		recs := toolCalls(t, h)
		if len(recs) != 2 {
			t.Fatalf("%d tool_call records, want 2", len(recs))
		}
		if recs[0]["tool"] != "list_threads" || recs[0]["outcome"] != "ok" {
			t.Errorf("list record = %v", recs[0])
		}
		if ref, _ := recs[1]["thread_id"].(string); recs[1]["tool"] != "read_thread" || recs[1]["outcome"] != "ok" || ref == "" || ref == id {
			t.Errorf("read record = %v, want ok with a thread_id reference other than the raw ID", recs[1])
		}
		log := h.AuditLog()
		for _, leak := range []string{
			"Project plan", "review the plan", "Answered inline", "ann@sender.test", testkit.PrimaryAddress,
			"plan-1@sender.test", "Triage: Reply", "Folders/Work",
		} {
			if strings.Contains(log, leak) {
				t.Errorf("audit log contains %q", leak)
			}
		}
		for _, rec := range h.AuditRecords(t) {
			for k := range rec {
				if !allowedAuditKeys[k] {
					t.Errorf("audit record has unexpected key %q", k)
				}
			}
		}
	})
}
