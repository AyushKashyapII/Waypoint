package metadata

import (
	"fmt"
	"math"

	"github.com/AyushKashyapII/Waypoint/internal/filter"
	"github.com/RoaringBitmap/roaring/v2"
)

var _ filter.Source = (*Store)(nil)

// Universe returns the live rows.
func (s *Store) Universe() *roaring.Bitmap { return s.live }

func (s *Store) column(name string) (*column, error) {
	c, ok := s.byName[name]
	if !ok {
		return nil, fmt.Errorf("filter: unknown column %q", name)
	}
	return c, nil
}

// Compare implements filter.Source.
func (s *Store) Compare(field string, op filter.Op, lit filter.Literal) (*roaring.Bitmap, bool, error) {
	c, err := s.column(field)
	if err != nil {
		return nil, false, err
	}
	if err := checkLiteral(c, lit, op); err != nil {
		return nil, false, err
	}
	if op == filter.Ne {
		eq, _, err := s.Compare(field, filter.Eq, lit)
		if err != nil {
			return nil, false, err
		}
		return roaring.AndNot(s.live, eq), false, nil
	}
	switch c.def.Type {
	case String:
		code, ok := c.codeOf[lit.S]
		if !ok {
			return roaring.New(), false, nil
		}
		if c.eq != nil {
			return orEmpty(c.eq.Get(int64(code)))
		}
		return s.scan(func(r uint32) bool { return c.codes[r] == code }), false, nil

	case Int:
		lo, hi, ok := intBounds(op, lit.F)
		if !ok {
			return roaring.New(), false, nil
		}
		if c.eq != nil {
			if lo == hi {
				return orEmpty(c.eq.Get(lo))
			}
			return c.eq.Range(lo, hi), false, nil
		}
		return s.scan(func(r uint32) bool { return c.ints[r] >= lo && c.ints[r] <= hi }), false, nil

	default: // Float
		lo, hi := math.Inf(-1), math.Inf(1)
		loInc, hiInc := false, false
		switch op {
		case filter.Eq:
			lo, hi, loInc, hiInc = lit.F, lit.F, true, true
		case filter.Lt:
			hi = lit.F
		case filter.Le:
			hi, hiInc = lit.F, true
		case filter.Gt:
			lo = lit.F
		case filter.Ge:
			lo, loInc = lit.F, true
		}
		if c.rng != nil {
			return c.rng.Query(lo, hi, loInc, hiInc, c.floats), false, nil
		}
		return s.scan(func(r uint32) bool {
			v := c.floats[r]
			return (v > lo || (loInc && v == lo)) && (v < hi || (hiInc && v == hi))
		}), false, nil
	}
}

// In implements filter.Source.
func (s *Store) In(field string, lits []filter.Literal) (*roaring.Bitmap, bool, error) {
	c, err := s.column(field)
	if err != nil {
		return nil, false, err
	}
	for _, lit := range lits {
		if err := checkLiteral(c, lit, filter.Eq); err != nil {
			return nil, false, err
		}
	}
	switch {
	case c.eq != nil && c.def.Type == String:
		var keys []int64
		for _, lit := range lits {
			if code, ok := c.codeOf[lit.S]; ok {
				keys = append(keys, int64(code))
			}
		}
		return c.eq.Union(keys), false, nil
	case c.eq != nil && c.def.Type == Int:
		var keys []int64
		for _, lit := range lits {
			if lit.F == math.Trunc(lit.F) {
				keys = append(keys, int64(lit.F))
			}
		}
		return c.eq.Union(keys), false, nil
	}
	// Floats or unindexed columns: union of equality results.
	bms := make([]*roaring.Bitmap, 0, len(lits))
	for _, lit := range lits {
		bm, _, err := s.Compare(field, filter.Eq, lit)
		if err != nil {
			return nil, false, err
		}
		bms = append(bms, bm)
	}
	return roaring.FastOr(bms...), false, nil
}

// scan returns the live rows satisfying pred.
func (s *Store) scan(pred func(uint32) bool) *roaring.Bitmap {
	out := roaring.New()
	buf := make([]uint32, 256)
	it := s.live.ManyIterator()
	for n := it.NextMany(buf); n > 0; n = it.NextMany(buf) {
		for _, r := range buf[:n] {
			if pred(r) {
				out.Add(r)
			}
		}
	}
	return out
}

func checkLiteral(c *column, lit filter.Literal, op filter.Op) error {
	switch c.def.Type {
	case String:
		if lit.Kind != filter.String {
			return fmt.Errorf("filter: column %q is a string, got %s", c.def.Name, lit)
		}
		if op != filter.Eq && op != filter.Ne {
			return fmt.Errorf("filter: operator %s is not supported on string column %q", op, c.def.Name)
		}
	default:
		if lit.Kind == filter.String {
			return fmt.Errorf("filter: column %q is numeric, got %s", c.def.Name, lit)
		}
	}
	return nil
}

// intBounds converts "x op f" over integers x to the inclusive range
// [lo, hi]. ok is false if no integer satisfies it.
func intBounds(op filter.Op, f float64) (lo, hi int64, ok bool) {
	lo, hi = math.MinInt64, math.MaxInt64
	switch op {
	case filter.Eq:
		if f != math.Trunc(f) {
			return 0, 0, false
		}
		lo, hi = int64(f), int64(f)
	case filter.Lt:
		hi = int64(math.Ceil(f)) - 1
	case filter.Le:
		hi = int64(math.Floor(f))
	case filter.Gt:
		lo = int64(math.Floor(f)) + 1
	case filter.Ge:
		lo = int64(math.Ceil(f))
	}
	return lo, hi, lo <= hi
}

func orEmpty(bm *roaring.Bitmap) (*roaring.Bitmap, bool, error) {
	if bm == nil {
		return roaring.New(), false, nil
	}
	return bm, true, nil
}
