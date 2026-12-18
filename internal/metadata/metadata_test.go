package metadata

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/AyushKashyapII/Waypoint/internal/filter"
	"github.com/RoaringBitmap/roaring/v2"
)

var testCols = []ColumnDef{
	{"a", Int, true}, {"b", Int, false},
	{"c", Float, true}, {"d", Float, false},
	{"s", String, true}, {"t", String, false},
}

var words = []string{"red", "green", "blue", "x", ""}

func randomStore(t *testing.T, rng *rand.Rand, n int) (*Store, *roaring.Bitmap) {
	t.Helper()
	live := roaring.New()
	s, err := New(testCols, live)
	if err != nil {
		t.Fatal(err)
	}
	for r := range n {
		live.Add(uint32(r))
		attrs := map[string]any{
			"a": int64(rng.IntN(20)), "b": rng.IntN(20) - 10,
			"c": float64(rng.IntN(1000)) / 10, "d": float64(rng.IntN(50)),
			"s": words[rng.IntN(len(words))], "t": words[rng.IntN(len(words))],
		}
		if r%17 == 0 {
			delete(attrs, "s") // missing -> zero value
		}
		if err := s.Validate(attrs); err != nil {
			t.Fatal(err)
		}
		if err := s.Append(uint32(r), attrs); err != nil {
			t.Fatal(err)
		}
	}
	for r := 0; r < n; r += 9 { // delete some rows
		live.Remove(uint32(r))
		s.Delete(uint32(r))
	}
	return s, live
}

func randomLiteral(rng *rand.Rand, col string) string {
	switch col {
	case "a", "b":
		if rng.IntN(5) == 0 {
			return fmt.Sprintf("%.1f", rng.Float64()*25-5) // float literal on int column
		}
		return fmt.Sprint(rng.IntN(25) - 5)
	case "c", "d":
		return fmt.Sprintf("%.1f", float64(rng.IntN(1100))/10)
	}
	return fmt.Sprintf("%q", words[rng.IntN(len(words))])
}

func randomExpr(rng *rand.Rand, depth int) string {
	if depth == 0 || rng.IntN(3) == 0 {
		col := testCols[rng.IntN(len(testCols))].Name
		if rng.IntN(4) == 0 {
			return fmt.Sprintf("%s IN (%s, %s)", col, randomLiteral(rng, col), randomLiteral(rng, col))
		}
		ops := []string{"=", "!=", "<", "<=", ">", ">="}
		if col == "s" || col == "t" {
			ops = ops[:2]
		}
		return fmt.Sprintf("%s %s %s", col, ops[rng.IntN(len(ops))], randomLiteral(rng, col))
	}
	switch rng.IntN(3) {
	case 0:
		return "(" + randomExpr(rng, depth-1) + " AND " + randomExpr(rng, depth-1) + ")"
	case 1:
		return "(" + randomExpr(rng, depth-1) + " OR " + randomExpr(rng, depth-1) + ")"
	}
	return "NOT " + randomExpr(rng, depth-1)
}

func TestEvalMatchesRowByRow(t *testing.T) {
	rng := rand.New(rand.NewPCG(4, 4))
	s, live := randomStore(t, rng, 5000)
	for range 2000 {
		expr := randomExpr(rng, 3)
		n, err := filter.Parse(expr)
		if err != nil {
			t.Fatalf("Parse(%q): %v", expr, err)
		}
		got, err := filter.Eval(n, s)
		if err != nil {
			t.Fatalf("Eval(%q): %v", expr, err)
		}
		want := roaring.New()
		live.Iterate(func(r uint32) bool {
			if filter.Match(n, func(f string) filter.Value { return s.Value(r, f) }) {
				want.Add(r)
			}
			return true
		})
		if !got.Equals(want) {
			t.Fatalf("%s: bitmap has %d rows, row-by-row has %d", expr, got.GetCardinality(), want.GetCardinality())
		}
	}
}

func TestTypeErrors(t *testing.T) {
	rng := rand.New(rand.NewPCG(4, 4))
	s, _ := randomStore(t, rng, 10)
	for _, expr := range []string{`nope = 1`, `a = "x"`, `s = 1`, `s < "b"`, `c IN ("x")`} {
		n, err := filter.Parse(expr)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := filter.Eval(n, s); err == nil {
			t.Errorf("Eval(%q): expected a type error", expr)
		}
	}
	if err := s.Validate(map[string]any{"a": 1.5}); err == nil {
		t.Error("Validate accepted 1.5 for an int column")
	}
	if err := s.Validate(map[string]any{"zzz": 1}); err == nil {
		t.Error("Validate accepted an unknown column")
	}
}
