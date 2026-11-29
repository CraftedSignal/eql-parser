package eql

import (
	"fmt"
	"strings"
	"testing"
)

// The reference truth functions below are independent of parser helpers.
// Boolean rows contain only present, non-null scalar strings: Boolean complement
// laws must not silently assume a runtime's null/missing-value behavior.
// Logical and membership semantics: https://www.elastic.co/docs/reference/query-languages/eql/eql-syntax
// NOT > AND > OR precedence: Elastic's booleanExpression rule in
// https://github.com/elastic/elasticsearch/blob/main/x-pack/plugin/eql/src/main/antlr/EqlBase.g4
func TestEventPredicateTruthTables(t *testing.T) {
	cases := []struct {
		name, expression string
		want             func(a, b, c, d bool) bool
	}{
		{"and before or", `$a or $b and $c`, func(a, b, c, d bool) bool { return a || b && c }},
		{"and before trailing or", `$a and $b or $c`, func(a, b, c, d bool) bool { return a && b || c }},
		{"not before and", `not $a and $b or $c`, func(a, b, c, d bool) bool { return !a && b || c }},
		{"parentheses", `($a or $b) and $c`, func(a, b, c, d bool) bool { return (a || b) && c }},
		{"negated conjunction", `not ($a and $b)`, func(a, b, c, d bool) bool { return !a || !b }},
		{"De Morgan disjunction", `not $a or not $b`, func(a, b, c, d bool) bool { return !a || !b }},
		{"negated disjunction", `not ($a or $b)`, func(a, b, c, d bool) bool { return !a && !b }},
		{"De Morgan conjunction", `not $a and not $b`, func(a, b, c, d bool) bool { return !a && !b }},
		{"nested negation", `not ($a or ($b and not $c))`, func(a, b, c, d bool) bool { return !a && (!b || c) }},
		{"double not", `not not $a`, func(a, b, c, d bool) bool { return a }},
		{"duplicate OR", `$a or $a`, func(a, b, c, d bool) bool { return a }},
		{"duplicate AND", `$a and $a`, func(a, b, c, d bool) bool { return a }},
		{"contradiction", `$a and not $a`, func(a, b, c, d bool) bool { return false }},
		{"tautology", `$a or not $a`, func(a, b, c, d bool) bool { return true }},
		{"distribution factored", `$a and ($b or $c)`, func(a, b, c, d bool) bool { return a && (b || c) }},
		{"distribution expanded", `($a and $b) or ($a and $c)`, func(a, b, c, d bool) bool { return a && (b || c) }},
		{"pairwise alternatives", `($a and $b) or ($a and $c) or ($b and $c)`, func(a, b, c, d bool) bool { return a && b || a && c || b && c }},
		{"negated pairwise", `not (($a and $b) or ($a and $c) or ($b and $c))`, func(a, b, c, d bool) bool { return (!a || !b) && (!a || !c) && (!b || !c) }},
		{"four atoms", `($a or $b) and ($c or not $d)`, func(a, b, c, d bool) bool { return (a || b) && (c || !d) }},
		{"constant false", `$a and false`, func(a, b, c, d bool) bool { return false }},
		{"constant true", `$a or true`, func(a, b, c, d bool) bool { return true }},
		{"negated constant", `not (false or $a)`, func(a, b, c, d bool) bool { return !a }},
		{"constant identity", `true and $a`, func(a, b, c, d bool) bool { return a }},
	}
	for _, tc := range cases {
		for _, quoted := range []bool{false, true} {
			names := []string{"a", "b", "c", "d"}
			if quoted {
				names = []string{"alpha_field", "beta_field", "gamma_field", "delta_field"}
			}
			var replacements []string
			for i, name := range names {
				field := name
				if quoted {
					field = "`" + name + "`"
				}
				replacements = append(replacements, "$"+string(rune('a'+i)), field+` == "yes"`)
			}
			expression := strings.NewReplacer(replacements...).Replace(tc.expression)
			for _, comments := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/quoted=%t/comments=%t", tc.name, quoted, comments), func(t *testing.T) {
					query := "process where " + expression
					if comments {
						query = strings.ReplaceAll(query, " ", " /* gap */ ")
					}
					events := make([]map[string]*string, 0, 16)
					expected := make([]bool, 0, 16)
					for bits := 0; bits < 16; bits++ {
						event := map[string]*string{}
						for i, name := range names {
							value := "no"
							if bits&(1<<i) != 0 {
								value = "yes"
							}
							event[name] = &value
						}
						events = append(events, event)
						expected = append(expected, tc.want(bits&1 != 0, bits&2 != 0, bits&4 != 0, bits&8 != 0))
					}
					assertEventTruthTable(t, query, events, expected)
				})
			}
		}
	}
}

func TestMembershipPredicateTruthTables(t *testing.T) {
	cases := []struct {
		name, expression string
		want             func(value int, b bool) bool
	}{
		{"explicit alternatives", `a == "yes" or a == "maybe"`, func(v int, b bool) bool { return v == 0 || v == 1 }},
		{"membership", `a in ("yes","maybe")`, func(v int, b bool) bool { return v == 0 || v == 1 }},
		{"inequality", `a != "yes"`, func(v int, b bool) bool { return v != 0 }},
		{"negated inequality", `not (a != "yes")`, func(v int, b bool) bool { return v == 0 }},
		{"insensitive exclusion", `a not in~ ("yes","maybe")`, func(v int, b bool) bool { return v == 2 }},
		{"duplicate membership", `a in ("yes","maybe","yes")`, func(v int, b bool) bool { return v == 0 || v == 1 }},
		{"insensitive membership", `a in~ ("yes","maybe")`, func(v int, b bool) bool { return v != 2 }},
		{"negated membership", `a not in ("yes","maybe")`, func(v int, b bool) bool { return v != 0 && v != 1 }},
		{"NOT membership", `not (a in ("yes","maybe"))`, func(v int, b bool) bool { return v != 0 && v != 1 }},
		{"negated separate alternatives", `not (a == "yes") or not (a == "maybe")`, func(v int, b bool) bool { return true }},
		{"negated grouped alternatives", `not (a == "yes" or a == "maybe")`, func(v int, b bool) bool { return v != 0 && v != 1 }},
		{"compacted alternatives and gate", `(a == "yes" or a == "maybe") and b == "yes"`, func(v int, b bool) bool { return (v == 0 || v == 1) && b }},
		{"separate alternatives and gate", `a == "yes" or (a == "maybe" and b == "yes")`, func(v int, b bool) bool { return v == 0 || v == 1 && b }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var events []map[string]*string
			var expected []bool
			for i, value := range []string{"yes", "maybe", "no", "YES"} {
				for _, b := range []bool{false, true} {
					gate := "no"
					if b {
						gate = "yes"
					}
					events = append(events, map[string]*string{"a": &value, "b": &gate})
					expected = append(expected, tc.want(i, b))
				}
			}
			assertEventTruthTable(t, "process where "+tc.expression, events, expected)
		})
	}
}

// Only explicit ==null/!=null tests admit missing/null values. Elastic documents
// these optional-field comparisons as absence/presence checks. Ordinary nullable
// comparisons, multivalued fields and opaque functions are outside this oracle.
func TestOptionalPresenceTruthTables(t *testing.T) {
	cases := []struct {
		expression string
		want       func(a, b bool) bool
	}{
		{`?a == null`, func(a, b bool) bool { return !a }},
		{`?a != null`, func(a, b bool) bool { return a }},
		{`not (?a == null)`, func(a, b bool) bool { return a }},
		{`not (?a != null)`, func(a, b bool) bool { return !a }},
		{`?a == null or ?b != null`, func(a, b bool) bool { return !a || b }},
		{`not (?a == null and ?b != null)`, func(a, b bool) bool { return a || !b }},
	}
	for _, tc := range cases {
		t.Run(tc.expression, func(t *testing.T) {
			var events []map[string]*string
			var expected []bool
			for a := 0; a < 4; a++ {
				for b := 0; b < 4; b++ {
					event := map[string]*string{}
					for name, mode := range map[string]int{"a": a, "b": b} {
						switch mode {
						case 1:
							event[name] = nil
						case 2, 3:
							value := "present"
							if mode == 3 {
								value = ""
							}
							event[name] = &value
						}
					}
					events = append(events, event)
					expected = append(expected, tc.want(a >= 2, b >= 2))
				}
			}
			assertEventTruthTable(t, "process where "+tc.expression, events, expected)
		})
	}
}

func assertEventTruthTable(t *testing.T, query string, events []map[string]*string, expected []bool) {
	t.Helper()
	ast, err := Parse(query)
	if err != nil || ast == nil {
		t.Fatalf("Parse: %v\n%s", err, query)
	}
	// Rendering is another semantics-preserving transformation, checked against
	// the independent expectations rather than comparing two parser outputs.
	for _, variant := range []struct{ name, query string }{{"original", query}, {"rendered", ast.String()}} {
		parsed, semantic := ExtractConditions(variant.query), AnalyzeQuery(variant.query)
		if len(parsed.Errors)+len(semantic.Errors) > 0 {
			t.Fatalf("%s parse errors: %v / %v\n%s", variant.name, parsed.Errors, semantic.Errors, variant.query)
		}
		expressions := map[string]*SemanticExpression{"extraction": eventOracleParseTree(t, parsed.Expression, parsed.Conditions), "semantic": semantic.Expression}
		for i, event := range events {
			for api, expression := range expressions {
				if got := eventOracleMatches(t, expression, event); got != expected[i] {
					display := make(map[string]any, len(event))
					for field, value := range event {
						if value == nil {
							display[field] = nil
						} else {
							display[field] = *value
						}
					}
					t.Fatalf("%s/%s row=%d event=%v: got %t want %t\noriginal: %s\nquery: %s", variant.name, api, i, display, got, expected[i], query, variant.query)
				}
			}
		}
	}
}

// Adapt exported condition indexes only; do not call parser tree helpers.
func eventOracleParseTree(t *testing.T, e *ConditionExpression, conditions []Condition) *SemanticExpression {
	t.Helper()
	if e == nil {
		return nil
	}
	out := &SemanticExpression{Operator: e.Operator, Scalar: e.Scalar, Value: e.Value}
	if e.Operator == BooleanCondition {
		if e.ConditionIndex < 0 || e.ConditionIndex >= len(conditions) {
			t.Fatalf("invalid condition index %d", e.ConditionIndex)
		}
		out.Condition = &conditions[e.ConditionIndex]
	}
	for _, child := range e.Children {
		out.Children = append(out.Children, eventOracleParseTree(t, child, conditions))
	}
	return out
}

func eventOracleMatches(t *testing.T, e *SemanticExpression, event map[string]*string) bool {
	t.Helper()
	if e == nil {
		t.Fatal("missing expression")
		return false
	}
	if e.Value != nil {
		t.Fatalf("unsupported value predicate: %+v", e.Value)
	}
	switch e.Operator {
	case BooleanAnd, BooleanOr:
		if len(e.Children) == 0 {
			t.Fatal("empty Boolean group")
		}
		matched := e.Operator == BooleanAnd
		for _, child := range e.Children {
			value := eventOracleMatches(t, child, event)
			if e.Operator == BooleanAnd {
				matched = matched && value
			} else {
				matched = matched || value
			}
		}
		return matched
	case BooleanScalar:
		if e.Scalar == nil || (e.Scalar.Syntax != "true" && e.Scalar.Syntax != "false") {
			t.Fatalf("unsupported scalar: %+v", e.Scalar)
		}
		return (e.Scalar.Syntax == "true") != e.Scalar.Negated
	case BooleanCondition:
		c := e.Condition
		if c == nil || len(e.Children) > 0 || c.RHS == nil {
			t.Fatalf("malformed condition: %+v", e)
		}
		if c.Function != "" || c.ValueIsField || len(c.CoFields) > 0 || c.Lineage != "" {
			t.Fatalf("unsupported condition: %+v", c)
		}
		value, exists := event[c.Field]
		matched := false
		if c.RHS.Kind == OperandNull {
			if !c.IsOptional || (c.Operator != "==" && c.Operator != "!=") {
				t.Fatalf("unsupported null condition: %+v", c)
			}
			matched = value == nil
			if c.Operator == "!=" {
				matched = !matched
			}
		} else {
			if !exists || value == nil {
				t.Fatalf("ordinary comparison requires a present non-null string: %+v", c)
			}
			choices := c.Alternatives
			if len(choices) == 0 {
				if c.RHS.Kind != OperandString {
					t.Fatalf("unsupported operand: %+v", c.RHS)
				}
				choices = []string{c.RHS.Text}
			}
			if c.Operator != "==" && c.Operator != "!=" && c.Operator != "in" {
				t.Fatalf("unsupported operator %q", c.Operator)
			}
			if c.Operator == "!=" && len(choices) != 1 {
				t.Fatal("ambiguous inequality alternatives")
			}
			for _, choice := range choices {
				equal := *value == choice
				if c.CaseInsensitive {
					equal = strings.EqualFold(*value, choice)
				}
				matched = matched || equal
			}
			if c.Operator == "!=" {
				matched = !matched
			}
		}
		return matched != c.Negated
	default:
		t.Fatalf("unsupported expression operator %q", e.Operator)
		return false
	}
}
