// Package filter parses filter expressions into an AST and evaluates them to
// bitmaps of matching rows.
//
// Grammar (keywords are case-insensitive):
//
//	expr    = or
//	or      = and { "OR" and }
//	and     = unary { "AND" unary }
//	unary   = "NOT" unary | primary
//	primary = "(" expr ")"
//	        | ident op literal
//	        | ident [ "NOT" ] "IN" "(" literal { "," literal } ")"
//	op      = "=" | "!=" | "<" | "<=" | ">" | ">="
//	literal = integer | float | "string" | 'string'
//
// Examples:
//
//	tenant_id = 42
//	tenant_id = 42 AND language IN ("en", "hi")
//	price < 50 AND NOT category = "archived"
//	(a = 1 OR b = 2) AND c >= 3.5
package filter

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// Op is a comparison operator.
type Op uint8

const (
	Eq Op = iota
	Ne
	Lt
	Le
	Gt
	Ge
)

func (o Op) String() string { return [...]string{"=", "!=", "<", "<=", ">", ">="}[o] }

// Kind is a literal's type.
type Kind uint8

const (
	Int Kind = iota
	Float
	String
)

// Literal is a constant in an expression.
type Literal struct {
	Kind Kind
	I    int64
	F    float64 // set for Int too, so numeric comparisons can use it
	S    string
}

func (l Literal) String() string {
	switch l.Kind {
	case Int:
		return strconv.FormatInt(l.I, 10)
	case Float:
		return strconv.FormatFloat(l.F, 'g', -1, 64)
	}
	return strconv.Quote(l.S)
}

// Node is an expression tree node: *And, *Or, *Not, *Cmp or *In.
type Node interface{ String() string }

type (
	And struct{ L, R Node }
	Or  struct{ L, R Node }
	Not struct{ X Node }
	Cmp struct {
		Field string
		Op    Op
		Value Literal
	}
	In struct {
		Field  string
		Values []Literal
	}
)

func (n *And) String() string { return "(" + n.L.String() + " AND " + n.R.String() + ")" }
func (n *Or) String() string  { return "(" + n.L.String() + " OR " + n.R.String() + ")" }
func (n *Not) String() string { return "NOT " + n.X.String() }
func (n *Cmp) String() string { return n.Field + " " + n.Op.String() + " " + n.Value.String() }
func (n *In) String() string {
	parts := make([]string, len(n.Values))
	for i, v := range n.Values {
		parts[i] = v.String()
	}
	return n.Field + " IN (" + strings.Join(parts, ", ") + ")"
}

// Parse parses a filter expression. An empty or all-space string is an
// error; callers treat "" as "no filter" before calling Parse.
func Parse(s string) (Node, error) {
	toks, err := lex(s)
	if err != nil {
		return nil, err
	}
	p := &parser{toks: toks}
	n, err := p.or()
	if err != nil {
		return nil, err
	}
	if t := p.peek(); t.kind != tEOF {
		return nil, fmt.Errorf("filter: unexpected %q at position %d", t.text, t.pos)
	}
	return n, nil
}

type tokKind uint8

const (
	tEOF tokKind = iota
	tIdent
	tInt
	tFloat
	tString
	tOp
	tLParen
	tRParen
	tComma
	tAnd
	tOr
	tNot
	tIn
)

type token struct {
	kind tokKind
	text string
	pos  int
}

func lex(s string) ([]token, error) {
	var toks []token
	i := 0
	for i < len(s) {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '(':
			toks = append(toks, token{tLParen, "(", i})
			i++
		case c == ')':
			toks = append(toks, token{tRParen, ")", i})
			i++
		case c == ',':
			toks = append(toks, token{tComma, ",", i})
			i++
		case c == '=':
			toks = append(toks, token{tOp, "=", i})
			i++
		case c == '!' || c == '<' || c == '>':
			if i+1 < len(s) && s[i+1] == '=' {
				toks = append(toks, token{tOp, s[i : i+2], i})
				i += 2
			} else if c == '!' {
				return nil, fmt.Errorf("filter: expected '=' after '!' at position %d", i)
			} else {
				toks = append(toks, token{tOp, string(c), i})
				i++
			}
		case c == '"' || c == '\'':
			var sb strings.Builder
			j := i + 1
			for ; j < len(s) && s[j] != c; j++ {
				if s[j] == '\\' && j+1 < len(s) {
					j++
				}
				sb.WriteByte(s[j])
			}
			if j >= len(s) {
				return nil, fmt.Errorf("filter: unterminated string at position %d", i)
			}
			toks = append(toks, token{tString, sb.String(), i})
			i = j + 1
		case c == '-' || c == '.' || (c >= '0' && c <= '9'):
			j := i + 1
			isFloat := c == '.'
			for j < len(s) && (s[j] >= '0' && s[j] <= '9' || s[j] == '.' || s[j] == 'e' || s[j] == 'E' ||
				((s[j] == '-' || s[j] == '+') && (s[j-1] == 'e' || s[j-1] == 'E'))) {
				if s[j] == '.' || s[j] == 'e' || s[j] == 'E' {
					isFloat = true
				}
				j++
			}
			kind := tInt
			if isFloat {
				kind = tFloat
			}
			toks = append(toks, token{kind, s[i:j], i})
			i = j
		case c == '_' || unicode.IsLetter(rune(c)):
			j := i + 1
			for j < len(s) && (s[j] == '_' || unicode.IsLetter(rune(s[j])) || unicode.IsDigit(rune(s[j]))) {
				j++
			}
			word := s[i:j]
			kind := tIdent
			switch strings.ToUpper(word) {
			case "AND":
				kind = tAnd
			case "OR":
				kind = tOr
			case "NOT":
				kind = tNot
			case "IN":
				kind = tIn
			}
			toks = append(toks, token{kind, word, i})
			i = j
		default:
			return nil, fmt.Errorf("filter: unexpected character %q at position %d", c, i)
		}
	}
	return append(toks, token{tEOF, "end of input", len(s)}), nil
}

type parser struct {
	toks []token
	i    int
}

func (p *parser) peek() token { return p.toks[p.i] }
func (p *parser) next() token {
	t := p.toks[p.i]
	if t.kind != tEOF {
		p.i++
	}
	return t
}

func (p *parser) expect(k tokKind, what string) (token, error) {
	t := p.next()
	if t.kind != k {
		return t, fmt.Errorf("filter: expected %s, got %q at position %d", what, t.text, t.pos)
	}
	return t, nil
}

func (p *parser) or() (Node, error) {
	l, err := p.and()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tOr {
		p.next()
		r, err := p.and()
		if err != nil {
			return nil, err
		}
		l = &Or{l, r}
	}
	return l, nil
}

func (p *parser) and() (Node, error) {
	l, err := p.unary()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tAnd {
		p.next()
		r, err := p.unary()
		if err != nil {
			return nil, err
		}
		l = &And{l, r}
	}
	return l, nil
}

func (p *parser) unary() (Node, error) {
	if p.peek().kind == tNot {
		p.next()
		x, err := p.unary()
		if err != nil {
			return nil, err
		}
		return &Not{x}, nil
	}
	return p.primary()
}

func (p *parser) primary() (Node, error) {
	if p.peek().kind == tLParen {
		p.next()
		n, err := p.or()
		if err != nil {
			return nil, err
		}
		if _, err := p.expect(tRParen, "')'"); err != nil {
			return nil, err
		}
		return n, nil
	}
	field, err := p.expect(tIdent, "a column name")
	if err != nil {
		return nil, err
	}
	negate := false
	if p.peek().kind == tNot {
		p.next()
		negate = true
		if p.peek().kind != tIn {
			t := p.peek()
			return nil, fmt.Errorf("filter: expected IN after NOT at position %d", t.pos)
		}
	}
	if p.peek().kind == tIn {
		p.next()
		if _, err := p.expect(tLParen, "'(' after IN"); err != nil {
			return nil, err
		}
		var vals []Literal
		for {
			v, err := p.literal()
			if err != nil {
				return nil, err
			}
			vals = append(vals, v)
			if p.peek().kind == tComma {
				p.next()
				continue
			}
			if _, err := p.expect(tRParen, "',' or ')'"); err != nil {
				return nil, err
			}
			break
		}
		var n Node = &In{Field: field.text, Values: vals}
		if negate {
			n = &Not{n}
		}
		return n, nil
	}
	opTok, err := p.expect(tOp, "a comparison operator")
	if err != nil {
		return nil, err
	}
	op := map[string]Op{"=": Eq, "!=": Ne, "<": Lt, "<=": Le, ">": Gt, ">=": Ge}[opTok.text]
	v, err := p.literal()
	if err != nil {
		return nil, err
	}
	return &Cmp{Field: field.text, Op: op, Value: v}, nil
}

func (p *parser) literal() (Literal, error) {
	t := p.next()
	switch t.kind {
	case tInt:
		i, err := strconv.ParseInt(t.text, 10, 64)
		if err != nil {
			return Literal{}, fmt.Errorf("filter: bad integer %q", t.text)
		}
		return Literal{Kind: Int, I: i, F: float64(i)}, nil
	case tFloat:
		f, err := strconv.ParseFloat(t.text, 64)
		if err != nil {
			return Literal{}, fmt.Errorf("filter: bad number %q", t.text)
		}
		return Literal{Kind: Float, F: f}, nil
	case tString:
		return Literal{Kind: String, S: t.text}, nil
	}
	return Literal{}, fmt.Errorf("filter: expected a value, got %q at position %d", t.text, t.pos)
}
