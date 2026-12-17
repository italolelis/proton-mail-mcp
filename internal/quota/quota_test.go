package quota_test

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/italolelis/proton-mail-mcp/internal/quota"
)

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func TestBudgetRefillsAsTheWindowSlides(t *testing.T) {
	c := &clock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	l := quota.New(c.Now)

	for i := range 3 {
		if !l.Allow("drafts", 3, time.Hour) {
			t.Fatalf("write %d refused within budget", i+1)
		}
		c.Advance(10 * time.Minute)
	}
	if l.Allow("drafts", 3, time.Hour) {
		t.Fatal("fourth write within the hour allowed")
	}
	if !l.Allow("labels", 3, time.Hour) {
		t.Fatal("another key shares the drafts budget")
	}

	// The first write was 30 minutes ago; it leaves the window after 30 more.
	c.Advance(30 * time.Minute)
	if !l.Allow("drafts", 3, time.Hour) {
		t.Fatal("budget did not refill after the oldest write left the window")
	}
	if l.Allow("drafts", 3, time.Hour) {
		t.Fatal("refilled more than one slot")
	}
}

func TestConcurrentCallersShareOneBudget(t *testing.T) {
	l := quota.New(time.Now)
	var allowed atomic.Int32
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			if l.Allow("drafts", 10, time.Hour) {
				allowed.Add(1)
			}
		})
	}
	wg.Wait()
	if got := allowed.Load(); got != 10 {
		t.Fatalf("%d of 50 concurrent writes allowed, want 10", got)
	}
}
