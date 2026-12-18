// Package metadata stores int, string and float attribute columns by
// internal row number and answers filter predicates (it implements
// filter.Source) using the column's index if it has one, or a scan of the
// live rows if not.
//
// Index choice per column type:
//
//	int, indexed    -> bitmapindex.Equality (=, IN, and ranges as a union of keys)
//	string, indexed -> bitmapindex.Equality over dictionary codes (=, !=, IN)
//	float, indexed  -> bitmapindex.Range (binned; = is the range [v, v])
//
// Every bitmap returned contains live rows only: indexes drop rows on
// delete, and scans check the live bitmap.
package metadata

import (
	"encoding/json"
	"fmt"
	"math"

	"github.com/AyushKashyapII/Waypoint/internal/bitmapindex"
	"github.com/AyushKashyapII/Waypoint/internal/filter"
	"github.com/RoaringBitmap/roaring/v2"
)

// Type is a column type.
type Type uint8

const (
	Int Type = iota
	Float
	String
)

// ParseType converts "int", "float" or "string" to a Type.
func ParseType(s string) (Type, error) {
	switch s {
	case "int":
		return Int, nil
	case "float":
		return Float, nil
	case "string":
		return String, nil
	}
	return 0, fmt.Errorf("unknown column type %q (want int, float or string)", s)
}

func (t Type) String() string { return [...]string{"int", "float", "string"}[t] }

// ColumnDef describes one column.
type ColumnDef struct {
	Name    string
	Type    Type
	Indexed bool
}

type column struct {
	def ColumnDef

	ints   []int64
	floats []float64
	codes  []uint32 // string columns: dictionary code per row
	dict   []string
	codeOf map[string]uint32

	eq  *bitmapindex.Equality
	rng *bitmapindex.Range
}

// Store holds all metadata columns of a collection.
type Store struct {
	cols   []*column
	byName map[string]*column
	live   *roaring.Bitmap // shared with the vector store
	n      int
}

// New returns an empty store with the given columns. live is the collection's
// live-row bitmap (owned by the vector store).
func New(defs []ColumnDef, live *roaring.Bitmap) (*Store, error) {
	s := &Store{byName: map[string]*column{}, live: live}
	for _, d := range defs {
		if d.Name == "" {
			return nil, fmt.Errorf("column with empty name")
		}
		if _, dup := s.byName[d.Name]; dup {
			return nil, fmt.Errorf("duplicate column %q", d.Name)
		}
		c := &column{def: d}
		if d.Type == String {
			c.codeOf = map[string]uint32{}
		}
		if d.Indexed {
			if d.Type == Float {
				c.rng = bitmapindex.NewRange()
			} else {
				c.eq = bitmapindex.NewEquality()
			}
		}
		s.cols = append(s.cols, c)
		s.byName[d.Name] = c
	}
	return s, nil
}

// Columns returns the column definitions.
func (s *Store) Columns() []ColumnDef {
	out := make([]ColumnDef, len(s.cols))
	for i, c := range s.cols {
		out[i] = c.def
	}
	return out
}

// Validate checks attrs against the schema without changing anything.
func (s *Store) Validate(attrs map[string]any) error {
	for name, v := range attrs {
		c, ok := s.byName[name]
		if !ok {
			return fmt.Errorf("unknown column %q", name)
		}
		if _, err := convert(c.def.Type, v); err != nil {
			return fmt.Errorf("column %q: %w", name, err)
		}
	}
	return nil
}

// Append stores attrs for row, which must be the next row number. Missing
// columns get the zero value (0, 0.0 or ""). Call Validate first: Append
// assumes the values convert.
func (s *Store) Append(row uint32, attrs map[string]any) error {
	if int(row) != s.n {
		return fmt.Errorf("metadata: row %d appended, expected %d", row, s.n)
	}
	for _, c := range s.cols {
		v, _ := convert(c.def.Type, attrs[c.def.Name])
		switch c.def.Type {
		case Int:
			c.ints = append(c.ints, v.I)
			if c.eq != nil {
				c.eq.Add(v.I, row)
			}
		case Float:
			c.floats = append(c.floats, v.F)
			if c.rng != nil {
				c.rng.Add(row, c.floats, s.live)
			}
		case String:
			code, ok := c.codeOf[v.S]
			if !ok {
				code = uint32(len(c.dict))
				c.dict = append(c.dict, v.S)
				c.codeOf[v.S] = code
			}
			c.codes = append(c.codes, code)
			if c.eq != nil {
				c.eq.Add(int64(code), row)
			}
		}
	}
	s.n++
	return nil
}

// Delete removes row from every index. (The caller removes it from the live
// bitmap.)
func (s *Store) Delete(row uint32) {
	for _, c := range s.cols {
		switch {
		case c.eq != nil && c.def.Type == Int:
			c.eq.Remove(c.ints[row], row)
		case c.eq != nil && c.def.Type == String:
			c.eq.Remove(int64(c.codes[row]), row)
		case c.rng != nil:
			c.rng.Remove(row, c.floats[row])
		}
	}
}

// Value returns row's value in column name.
func (s *Store) Value(row uint32, name string) filter.Value {
	c := s.byName[name]
	if c == nil {
		return filter.Value{}
	}
	return c.value(row)
}

func (c *column) value(row uint32) filter.Value {
	switch c.def.Type {
	case Int:
		return filter.Value{Kind: filter.Int, I: c.ints[row], F: float64(c.ints[row])}
	case Float:
		return filter.Value{Kind: filter.Float, F: c.floats[row]}
	}
	return filter.Value{Kind: filter.String, S: c.dict[c.codes[row]]}
}

// Attributes returns row's attributes as a map.
func (s *Store) Attributes(row uint32) map[string]any {
	m := make(map[string]any, len(s.cols))
	for _, c := range s.cols {
		switch c.def.Type {
		case Int:
			m[c.def.Name] = c.ints[row]
		case Float:
			m[c.def.Name] = c.floats[row]
		case String:
			m[c.def.Name] = c.dict[c.codes[row]]
		}
	}
	return m
}

// SizeBytes estimates memory used by columns and indexes.
func (s *Store) SizeBytes() uint64 {
	var b uint64
	for _, c := range s.cols {
		b += uint64(cap(c.ints))*8 + uint64(cap(c.floats))*8 + uint64(cap(c.codes))*4
		for _, d := range c.dict {
			b += uint64(len(d)) + 16
		}
		if c.eq != nil {
			b += c.eq.SizeBytes()
		}
		if c.rng != nil {
			b += c.rng.SizeBytes()
		}
	}
	return b
}

// convert checks that v fits a column of type t. JSON decoding produces
// float64 for every number, so a float64 with an integral value is accepted
// for int columns.
func convert(t Type, v any) (filter.Value, error) {
	if v == nil {
		return filter.Value{Kind: filter.Kind(t)}, nil
	}
	if n, ok := v.(json.Number); ok {
		if t == String {
			return filter.Value{}, fmt.Errorf("expected a string, got %v", v)
		}
		if i, err := n.Int64(); err == nil {
			v = i
		} else if f, err := n.Float64(); err == nil {
			v = f
		}
	}
	switch t {
	case Int:
		var i int64
		switch x := v.(type) {
		case int:
			i = int64(x)
		case int32:
			i = int64(x)
		case int64:
			i = x
		case uint32:
			i = int64(x)
		case float64:
			if x != math.Trunc(x) || math.Abs(x) > 1<<53 {
				return filter.Value{}, fmt.Errorf("expected an integer, got %v", x)
			}
			i = int64(x)
		default:
			return filter.Value{}, fmt.Errorf("expected an integer, got %T", v)
		}
		return filter.Value{Kind: filter.Int, I: i, F: float64(i)}, nil
	case Float:
		switch x := v.(type) {
		case float64:
			return filter.Value{Kind: filter.Float, F: x}, nil
		case float32:
			return filter.Value{Kind: filter.Float, F: float64(x)}, nil
		case int:
			return filter.Value{Kind: filter.Float, F: float64(x)}, nil
		case int64:
			return filter.Value{Kind: filter.Float, F: float64(x)}, nil
		}
		return filter.Value{}, fmt.Errorf("expected a number, got %T", v)
	}
	s, ok := v.(string)
	if !ok {
		return filter.Value{}, fmt.Errorf("expected a string, got %T", v)
	}
	return filter.Value{Kind: filter.String, S: s}, nil
}
