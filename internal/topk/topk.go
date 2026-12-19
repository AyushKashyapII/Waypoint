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

type Item struct {
	ID   uint32
	Dist float32
}

func Less(a, b Item) bool {
	return a.Dist < b.Dist || (a.Dist == b.Dist && a.ID < b.ID)
}

type Collector struct {
	k int
	h []Item
}

func NewCollector(k int) *Collector {
	return &Collector{k: k, h: make([]Item, 0, k)}
}

func (c *Collector) Reset(k int) {
	c.k = k
	c.h = c.h[:0]
}

func (c *Collector) Len() int { return len(c.h) }

func (c *Collector) Full() bool { return len(c.h) >= c.k }

func (c *Collector) Worst() float32 {
	if len(c.h) < c.k {
		return float32(math.Inf(1))
	}
	return c.h[0].Dist
}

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

func (c *Collector) Items() []Item { return c.h }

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

type MinQueue struct {
	h []Item
}

func (q *MinQueue) Reset() { q.h = q.h[:0] }

func (q *MinQueue) Len() int { return len(q.h) }

func (q *MinQueue) Peek() Item { return q.h[0] }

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
