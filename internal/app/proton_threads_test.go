package app_test

import (
	"strings"
	"testing"
	"time"

	"github.com/italolelis/proton-mail-mcp/internal/proton"
	"github.com/italolelis/proton-mail-mcp/internal/testkit"
	"github.com/italolelis/proton-mail-mcp/internal/testkit/protonserver"
)

// summaries maps each listed Thread's subject to its summary.
func summaries(out listThreadsOut) map[string]threadSummary {
	m := map[string]threadSummary{}
	for _, t := range out.Threads {
		m[t.Subject] = t
	}
	return m
}

func TestProtonListingReflectsMailChangedBetweenCalls(t *testing.T) {
	h := startProtonReady(t)
	answer := seedExchange(t, h)
	other := deliver(t, h, msg{
		id: "<news-1@news.test>", from: "news@news.test", to: testkit.PrimaryAddress,
		subject: "Newsletter", date: rfcDate(4), body: "x\n",
	}, delivery{at: day(4)})
	wantSubjects(t, listThreads(t, h, nil), "Newsletter", "Project plan", "Unrelated")
	wantSubjects(t, listThreads(t, h, map[string]any{"unread_only": true}), "Project plan")

	unrelated := summaries(listThreads(t, h, map[string]any{"subject": "Unrelated"}))["Unrelated"]

	// Between two calls the owner reads the answer, files the newsletter in Trash, labels and
	// then deletes the unrelated message, and new mail arrives.
	h.Proton.MarkRead(answer.protonID)
	h.Proton.Move(other.protonID, proton.TrashLabel)
	deliver(t, h, msg{
		id: "<fresh-1@sender.test>", from: "ann@sender.test", to: testkit.PrimaryAddress,
		subject: "Fresh", date: rfcDate(5), body: "x\n",
	}, delivery{at: day(5), unread: true})

	wantSubjects(t, listThreads(t, h, nil), "Fresh", "Project plan", "Unrelated")
	wantSubjects(t, listThreads(t, h, map[string]any{"unread_only": true}), "Fresh")
	if plan := summaries(listThreads(t, h, nil))["Project plan"]; plan.Unread || plan.MessageCount != 3 {
		t.Errorf("after the owner read it: Project plan = %+v, want read with 3 messages", plan)
	}

	ids := protonIDs(t, h, unrelated.ThreadID)
	if len(ids) != 1 {
		t.Fatalf("Unrelated holds messages %v, want one", ids)
	}
	h.Proton.Label(ids[0], protonLabel(t, h, "Triage: FYI").ID)
	wantSubjects(t, listThreads(t, h, map[string]any{"label": "Triage: FYI"}), "Unrelated")

	h.Proton.Delete(ids[0])
	wantSubjects(t, listThreads(t, h, nil), "Fresh", "Project plan")
	wantSubjects(t, listThreads(t, h, map[string]any{"label": "Triage: FYI"}))
}

// protonIDs returns the IDs of the account's messages in conversation conv.
func protonIDs(t *testing.T, h *testkit.Harness, conv string) []string {
	t.Helper()
	var out []string
	for page := 0; ; page++ {
		ms, err := h.Proton.MessagePage(t.Context(), page, 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range ms {
			if m.ConversationID == conv {
				out = append(out, m.ID)
			}
		}
		if len(ms) < 100 {
			return out
		}
	}
}

func TestProtonListingMovedMailStaysInItsThread(t *testing.T) {
	h := startProtonReady(t)
	seedExchange(t, h)
	plan := summaries(listThreads(t, h, nil))["Project plan"]
	work := h.Proton.AddLabel("Work", proton.KindFolder)
	for _, id := range protonIDs(t, h, plan.ThreadID) {
		h.Proton.Move(id, proton.ArchiveLabel)
	}
	ids := protonIDs(t, h, plan.ThreadID)
	if len(ids) != 3 {
		t.Fatalf("Project plan holds messages %v, want three", ids)
	}
	h.Proton.Move(ids[0], work.ID)

	got := summaries(listThreads(t, h, nil))["Project plan"]
	if got.ThreadID != plan.ThreadID || got.MessageCount != 3 {
		t.Errorf("after moving its mail: Project plan = %+v, want %s with 3 messages", got, plan.ThreadID)
	}
}

func TestProtonListingCatchesUpWhenProtonAsksForARefresh(t *testing.T) {
	h := startProtonReady(t)
	seedExchange(t, h)
	wantSubjects(t, listThreads(t, h, nil), "Project plan", "Unrelated")

	h.Proton.RequireRefresh()
	deliver(t, h, msg{
		id: "<fresh-1@sender.test>", from: "ann@sender.test", to: testkit.PrimaryAddress,
		subject: "Fresh", date: rfcDate(5), body: "x\n",
	}, delivery{at: day(5)})

	wantSubjects(t, listThreads(t, h, nil), "Fresh", "Project plan", "Unrelated")
}

func TestProtonListingSeesMailPresentBeforeStartup(t *testing.T) {
	account := testkit.NewProtonAccount()
	for i := range 3 {
		account.AddMessage(proton.FullMessage{Message: proton.Message{
			ConversationID: "conversation-busy", Subject: "Busy", From: address(t, "ann@sender.test"),
			LabelIDs: []string{proton.InboxLabel, proton.AllMailLabel}, Time: day(1).Add(time.Duration(i) * time.Minute),
		}})
	}
	h := testkit.StartProtonOn(t, account)
	if err := h.WaitStartup(t); err != nil {
		t.Fatalf("startup: %v", err)
	}

	out := listThreads(t, h, nil)
	if len(out.Threads) != 1 || out.Threads[0].ThreadID != "conversation-busy" || out.Threads[0].MessageCount != 3 {
		t.Errorf("threads = %+v, want conversation-busy with 3 messages", out.Threads)
	}
}

func TestProtonListingWaitsForTheFirstIndexBuild(t *testing.T) {
	account := testkit.NewProtonAccount()
	account.AddMessage(proton.FullMessage{Message: proton.Message{
		Subject: "Hello", From: address(t, "ann@sender.test"),
		LabelIDs: []string{proton.InboxLabel, proton.AllMailLabel}, Time: day(1),
	}})
	account.HoldMetadata()
	h := testkit.StartProtonOn(t, account)

	done := make(chan listThreadsOut, 1)
	go func() { done <- listThreads(t, h, nil) }()
	select {
	case out := <-done:
		t.Fatalf("list_threads answered %+v before the first build completed", out)
	case <-time.After(100 * time.Millisecond):
	}
	account.ReleaseMetadata()
	select {
	case out := <-done:
		wantSubjects(t, out, "Hello")
	case <-time.After(testkit.StartupWait):
		t.Fatal("list_threads did not answer after the first build completed")
	}
}

func TestProtonListingReportsALostSessionAndAnUnreachableProton(t *testing.T) {
	h := startProtonReady(t)
	cs := h.Connect(t)

	h.Proton.SignOut()
	res := h.Call(t, cs, "list_threads", nil)
	if !res.IsError || !strings.Contains(testkit.Text(res), "sign-in needed") {
		t.Errorf("signed out: list_threads = %v %q, want a sign-in needed error", res.IsError, testkit.Text(res))
	}
	h.Proton.SignIn()
	h.Proton.Down()
	res = h.Call(t, cs, "list_threads", nil)
	if !res.IsError || !strings.Contains(testkit.Text(res), "mailbox unavailable") {
		t.Errorf("Proton down: list_threads = %v %q, want mailbox unavailable", res.IsError, testkit.Text(res))
	}
	for _, r := range toolCalls(t, h) {
		if r["outcome"] != "backend_unavailable" {
			t.Errorf("record %v, want backend_unavailable", r)
		}
	}
}

func TestProtonListingGroupsByTheConversationTheRealAdapterReads(t *testing.T) {
	s := protonserver.Start(t)
	s.SignIn()
	h := testkit.StartProtonAPI(t, s)
	if err := h.WaitStartup(t); err != nil {
		t.Fatalf("startup: %v", err)
	}
	owner := s.Owner()
	first := owner.Import(protonserver.Literal("ann@sender.test", s.Email, "Plans", "one"), true, proton.InboxLabel)
	reply := owner.Import(protonserver.Literal("ann@sender.test", s.Email, "Re: Plans", "two"), false, proton.InboxLabel)
	alone := owner.Import(protonserver.Literal("bob@sender.test", s.Email, "Other", "three"), false, proton.InboxLabel)
	s.SetConversation("conversation-plans", first, reply)

	out := listThreads(t, h, nil)
	byID := map[string]threadSummary{}
	for _, th := range out.Threads {
		byID[th.ThreadID] = th
	}
	if plans := byID["conversation-plans"]; len(out.Threads) != 2 || plans.MessageCount != 2 || !plans.Unread {
		t.Errorf("threads = %+v, want conversation-plans with 2 messages, one unread, and %s alone", out.Threads, alone)
	}
	if got := byID[alone]; got.MessageCount != 1 {
		t.Errorf("a message without a conversation lists as %+v, want a Thread of its own", got)
	}
}
