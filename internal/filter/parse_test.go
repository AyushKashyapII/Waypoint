package filter

import "testing"

func TestParse(t *testing.T) {
	cases := map[string]string{
		`tenant_id = 42`: `tenant_id = 42`,
		`tenant_id = 42 AND language IN ("en", "hi")`: `(tenant_id = 42 AND language IN ("en", "hi"))`,
		`price < 50 AND NOT category = "archived"`:    `(price < 50 AND NOT category = "archived")`,
		`(a = 1 OR b = 2) AND c >= 3.5`:               `((a = 1 OR b = 2) AND c >= 3.5)`,
		`a = 1 OR b = 2 AND c = 3`:                    `(a = 1 OR (b = 2 AND c = 3))`, // AND binds tighter
		`x not in ('a','b')`:                          `NOT x IN ("a", "b")`,
		`p <= -1.5e2`:                                 `p <= -150`,
		`NOT NOT a != 0`:                              `NOT NOT a != 0`,
	}
	for in, want := range cases {
		n, err := Parse(in)
		if err != nil {
			t.Errorf("Parse(%q): %v", in, err)
			continue
		}
		if got := n.String(); got != want {
			t.Errorf("Parse(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestParseErrors(t *testing.T) {
	for _, in := range []string{
		``, `a`, `a =`, `a = 1 AND`, `(a = 1`, `a = 1)`, `a IN ()`, `a IN (1,`,
		`a == 1`, `a ! 1`, `"x" = 1`, `a = "unterminated`, `a = 1 b = 2`, `a NOT = 1`,
	} {
		if _, err := Parse(in); err == nil {
			t.Errorf("Parse(%q): expected an error", in)
		}
	}
}
