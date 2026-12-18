package filter

import "github.com/RoaringBitmap/roaring/v2"

// Source answers leaf predicates with bitmaps. The collection's metadata
// implements it using its indexes (or a column scan for unindexed columns).
type Source interface {
	// Compare returns the live rows where field op value holds. shared means
	// the bitmap belongs to an index and must not be modified.
	Compare(field string, op Op, value Literal) (bm *roaring.Bitmap, shared bool, err error)
	// In returns the live rows where field equals any of values.
	In(field string, values []Literal) (bm *roaring.Bitmap, shared bool, err error)
	// Universe returns all live rows (shared). NOT x is Universe minus x.
	Universe() *roaring.Bitmap
}

// Eval evaluates n against src. AND is intersection, OR is union, NOT is
// the difference from the live rows. The result may be shared with an index
// (if the expression is a single leaf); callers must not modify it.
func Eval(n Node, src Source) (*roaring.Bitmap, error) {
	bm, _, err := eval(n, src)
	return bm, err
}

func eval(n Node, src Source) (*roaring.Bitmap, bool, error) {
	switch n := n.(type) {
	case *Cmp:
		return src.Compare(n.Field, n.Op, n.Value)
	case *In:
		return src.In(n.Field, n.Values)
	case *Not:
		x, _, err := eval(n.X, src)
		if err != nil {
			return nil, false, err
		}
		return roaring.AndNot(src.Universe(), x), false, nil
	case *And:
		l, _, err := eval(n.L, src)
		if err != nil {
			return nil, false, err
		}
		if l.IsEmpty() {
			return l, false, nil // short-circuit: nothing can match
		}
		r, _, err := eval(n.R, src)
		if err != nil {
			return nil, false, err
		}
		return roaring.And(l, r), false, nil
	case *Or:
		l, _, err := eval(n.L, src)
		if err != nil {
			return nil, false, err
		}
		r, _, err := eval(n.R, src)
		if err != nil {
			return nil, false, err
		}
		return roaring.Or(l, r), false, nil
	}
	panic("filter: unknown node type")
}

// Value is one attribute value for row-by-row matching.
type Value struct {
	Kind Kind
	I    int64
	F    float64
	S    string
}

// Match evaluates n for a single row, getting attribute values from get.
// It is the reference implementation the bitmap evaluator is tested
// against, and has the same semantics (numeric literals compare by value
// with int and float columns; strings only support = and !=).
func Match(n Node, get func(field string) Value) bool {
	switch n := n.(type) {
	case *Cmp:
		return compare(get(n.Field), n.Op, n.Value)
	case *In:
		v := get(n.Field)
		for _, lit := range n.Values {
			if compare(v, Eq, lit) {
				return true
			}
		}
		return false
	case *Not:
		return !Match(n.X, get)
	case *And:
		return Match(n.L, get) && Match(n.R, get)
	case *Or:
		return Match(n.L, get) || Match(n.R, get)
	}
	panic("filter: unknown node type")
}

func compare(v Value, op Op, lit Literal) bool {
	if v.Kind == String {
		eq := v.S == lit.S
		if op == Ne {
			return !eq
		}
		return op == Eq && eq
	}
	var x, y float64
	if v.Kind == Int && lit.Kind == Int {
		return cmpOrdered(v.I, lit.I, op)
	}
	x, y = v.F, lit.F
	if v.Kind == Int {
		x = float64(v.I)
	}
	return cmpOrdered(x, y, op)
}

func cmpOrdered[T int64 | float64](x, y T, op Op) bool {
	switch op {
	case Eq:
		return x == y
	case Ne:
		return x != y
	case Lt:
		return x < y
	case Le:
		return x <= y
	case Gt:
		return x > y
	}
	return x >= y
}
