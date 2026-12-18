package planner

import "testing"

func TestChoose(t *testing.T) {
	th := Thresholds{PreFilterMaxRows: 1000, PostFilterMinSelectivity: 0.3}
	cases := []struct {
		matching, live int
		graph          bool
		want           Strategy
	}{
		{10, 1_000_000, true, PreFilter},
		{1000, 1_000_000, true, PreFilter},
		{1001, 1_000_000, true, InTraversal},
		{299_999, 1_000_000, true, InTraversal},
		{300_000, 1_000_000, true, PostFilter},
		{900_000, 1_000_000, false, PreFilter},
		{500, 600, true, PreFilter},
	}
	for _, c := range cases {
		if got := th.Choose(c.matching, c.live, c.graph); got != c.want {
			t.Errorf("Choose(%d, %d, %v) = %v, want %v", c.matching, c.live, c.graph, got, c.want)
		}
	}
}

func TestDefaultNeverInTraversal(t *testing.T) {
	for _, m := range []int{1, 30_000, 30_001, 100_000, 999_999} {
		if got := DefaultThresholds.Choose(m, 1_000_000, true); got == InTraversal {
			t.Errorf("default thresholds chose in-traversal for %d rows", m)
		}
	}
	if DefaultThresholds.Choose(30_000, 1_000_000, true) != PreFilter || DefaultThresholds.Choose(30_001, 1_000_000, true) != PostFilter {
		t.Error("crossover not at 30,000 rows")
	}
}
