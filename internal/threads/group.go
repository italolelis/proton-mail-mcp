package threads

import (
	"slices"
	"strings"
)

// Thread is an original message and every reply to it: every message linked through Message-ID, In-Reply-To and
// References, across received and Sent mail, with folder copies merged.
type Thread struct {
	// ID is the opaque Thread ID agents pass back.
	ID string
	// Ref is what ID encodes.
	Ref Ref
	// Messages are oldest first.
	Messages []Message
}

// Subject is the subject of the Thread's earliest message.
func (t Thread) Subject() string { return t.Messages[0].Subject }

// Unread reports whether any message of the Thread is unread.
func (t Thread) Unread() bool {
	return slices.ContainsFunc(t.Messages, func(m Message) bool { return m.Unread })
}

// Last is the Thread's newest message.
func (t Thread) Last() Message { return t.Messages[len(t.Messages)-1] }

// group merges copies of the same message, then joins messages that share any ID into Threads.
// Threads come back newest activity first.
func group(copies []Message) []Thread {
	byKey := map[string]int{}
	var msgs []Message
	for _, c := range copies {
		k := c.key()
		if i, ok := byKey[k]; ok {
			msgs[i].merge(c)
			continue
		}
		byKey[k] = len(msgs)
		msgs = append(msgs, c)
	}

	uf := unionFind{}
	for i := range msgs {
		links := msgs[i].links()
		node := "k:" + msgs[i].key()
		for _, l := range links {
			uf.union(node, l)
		}
		uf.find(node)
	}

	comps := map[string][]Message{}
	var order []string
	for i := range msgs {
		r := uf.find("k:" + msgs[i].key())
		if _, ok := comps[r]; !ok {
			order = append(order, r)
		}
		comps[r] = append(comps[r], msgs[i])
	}

	var out []Thread
	for _, r := range order {
		ms := comps[r]
		slices.SortStableFunc(ms, func(a, b Message) int {
			if c := a.Date.Compare(b.Date); c != 0 {
				return c
			}
			return strings.Compare(a.key(), b.key())
		})
		ref, ok := ms[0].root()
		if !ok {
			continue // no header identifies it: it cannot be found again
		}
		out = append(out, Thread{ID: EncodeID(ref), Ref: ref, Messages: ms})
	}
	slices.SortStableFunc(out, func(a, b Thread) int {
		if c := b.Last().Date.Compare(a.Last().Date); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

type unionFind map[string]string

func (u unionFind) find(x string) string {
	p, ok := u[x]
	if !ok {
		u[x] = x
		return x
	}
	if p == x {
		return x
	}
	r := u.find(p)
	u[x] = r
	return r
}

func (u unionFind) union(a, b string) {
	ra, rb := u.find(a), u.find(b)
	if ra != rb {
		u[ra] = rb
	}
}
