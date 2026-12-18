// Package topk provides the heaps used by every search: a bounded collector
// that keeps the k closest items seen, and an unbounded min-queue for graph
// traversal candidates. Both are specialised for (id, distance) pairs; the
// generic container/heap would box every element in an interface.
//
// Ordering is by distance, then by smaller ID, so results are deterministic
// when distances tie.
package topk

import (
	"math"
	"slices"
)

// Item is a row ID and its distance to the query.
type Item struct {
	ID   uint32
	Dist float32
}

// Less reports whether a ranks before (is closer than) b.
func Less(a, b Item) bool {
	return a.Dist < b.Dist || (a.Dist == b.Dist && a.ID < b.ID)
}

// Collector keeps the k closest items pushed so far. Internally it is a
// max-heap, so the current worst item is at the root and can be replaced in
// O(log k).
type Collector struct {
	k int
	h []Item
}

// NewCollector returns a collector for the k closest items.
func NewCollector(k int) *Collector {
	return &Collector{k: k, h: make([]Item, 0, k)}
}

// Reset empties the collector and sets a new k, keeping its memory.
func (c *Collector) Reset(k int) {
	c.k = k
	c.h = c.h[:0]
}

// Len returns the number of items held (at most k).
func (c *Collector) Len() int { return len(c.h) }

// Full reports whether the collector holds k items.
func (c *Collector) Full() bool { return len(c.h) >= c.k }

// Worst returns the distance of the worst item held, or +Inf if not full.
// A new item can only enter if its distance is <= Worst().
func (c *Collector) Worst() float32 {
	if len(c.h) < c.k {
		return float32(math.Inf(1))
	}
	return c.h[0].Dist
}

// Push offers an item. It returns true if the item was kept.
func (c *Collector) Push(id uint32, dist float32) bool {
	it := Item{id, dist}
	if len(c.h) < c.k {
		c.h = append(c.h, it)
		c.up(len(c.h) - 1)
		return true
	}
	if c.k == 0 || !Less(it, c.h[0]) {
		return false
	}
	c.h[0] = it
	c.down(0)
	return true
}

// Items returns the held items in no particular order. The slice is owned by
// the collector.
func (c *Collector) Items() []Item { return c.h }

// Sorted returns a new slice of the held items, closest first.
func (c *Collector) Sorted() []Item {
	out := slices.Clone(c.h)
	slices.SortFunc(out, func(a, b Item) int {
		if Less(a, b) {
			return -1
		}
		if Less(b, a) {
			return 1
		}
		return 0
	})
	return out
}

// max-heap: parent ranks after (is worse than) its children.
func (c *Collector) up(i int) {
	for i > 0 {
		p := (i - 1) / 2
		if !Less(c.h[p], c.h[i]) {
			break
		}
		c.h[p], c.h[i] = c.h[i], c.h[p]
		i = p
	}
}

func (c *Collector) down(i int) {
	n := len(c.h)
	for {
		l, worst := 2*i+1, i
		if l < n && Less(c.h[worst], c.h[l]) {
			worst = l
		}
		if r := l + 1; r < n && Less(c.h[worst], c.h[r]) {
			worst = r
		}
		if worst == i {
			return
		}
		c.h[i], c.h[worst] = c.h[worst], c.h[i]
		i = worst
	}
}

// MinQueue is an unbounded min-heap: Pop returns the closest item.
type MinQueue struct {
	h []Item
}

// Reset empties the queue, keeping its memory.
func (q *MinQueue) Reset() { q.h = q.h[:0] }

// Len returns the number of queued items.
func (q *MinQueue) Len() int { return len(q.h) }

// Peek returns the closest item without removing it. The queue must not be empty.
func (q *MinQueue) Peek() Item { return q.h[0] }

// Push adds an item.
func (q *MinQueue) Push(id uint32, dist float32) {
	q.h = append(q.h, Item{id, dist})
	i := len(q.h) - 1
	for i > 0 {
		p := (i - 1) / 2
		if !Less(q.h[i], q.h[p]) {
			break
		}
		q.h[p], q.h[i] = q.h[i], q.h[p]
		i = p
	}
}

// Pop removes and returns the closest item. The queue must not be empty.
func (q *MinQueue) Pop() Item {
	top := q.h[0]
	n := len(q.h) - 1
	q.h[0] = q.h[n]
	q.h = q.h[:n]
	i := 0
	for {
		l, best := 2*i+1, i
		if l < n && Less(q.h[l], q.h[best]) {
			best = l
		}
		if r := l + 1; r < n && Less(q.h[r], q.h[best]) {
			best = r
		}
		if best == i {
			return top
		}
		q.h[i], q.h[best] = q.h[best], q.h[i]
		i = best
	}
}
