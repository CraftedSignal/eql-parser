package eql

import (
	"fmt"
	"reflect"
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

// These optional presence checks cover mapped fields; unmapped planning is excluded.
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

// These rows model known flat indexed keyword fields with no normalizer,
// null_value, ignore_above or filtering. Missing/nil means no indexed value;
// optional markers do not model unmapped-field planning. Expectations derive
// from native query translation at Elasticsearch commit 4c2ca9ea6e3ed7d649327d94297960dd3d60b594,
// not generic nullable processors or live backend execution. Null-bearing IN is excluded.
func TestMappedNullablePredicateTruthTables(t *testing.T) {
	cases := []struct {
		expression string
		want       func(a, b int) bool
	}{
		{`a == "yes"`, func(a, b int) bool { return a == 3 }},
		{`a != "yes"`, func(a, b int) bool { return a != 3 }},
		{`not (a == "yes")`, func(a, b int) bool { return a != 3 }},
		{`not (a != "yes")`, func(a, b int) bool { return a == 3 }},
		{`?a == "yes"`, func(a, b int) bool { return a == 3 }},
		{`?a != "yes"`, func(a, b int) bool { return a != 3 }},
		{`a == ""`, func(a, b int) bool { return a == 2 }},
		{`a == "null"`, func(a, b int) bool { return a == 6 }},
		{`a == null`, func(a, b int) bool { return a < 2 }},
		{`a != null`, func(a, b int) bool { return a >= 2 }},
		{`?a == null`, func(a, b int) bool { return a < 2 }},
		{`?a != null`, func(a, b int) bool { return a >= 2 }},
		{`a in ("yes")`, func(a, b int) bool { return a == 3 }},
		{`a in ("yes", "no", "yes")`, func(a, b int) bool { return a == 3 || a == 4 }},
		{`a not in ("yes", "no")`, func(a, b int) bool { return a != 3 && a != 4 }},
		{`not (a in ("yes", "no"))`, func(a, b int) bool { return a != 3 && a != 4 }},
		{`a == null or a == "null"`, func(a, b int) bool { return a < 2 || a == 6 }},
		{`a == null or a == "yes"`, func(a, b int) bool { return a < 2 || a == 3 }},
		{`not (a == null or a == "yes")`, func(a, b int) bool { return a >= 2 && a != 3 }},
		{`a == "yes" and b == "yes"`, func(a, b int) bool { return a == 3 && b == 3 }},
		{`a == "yes" or b == "yes"`, func(a, b int) bool { return a == 3 || b == 3 }},
		{`not (a == "yes" and b == "yes")`, func(a, b int) bool { return a != 3 || b != 3 }},
		{`not (a == "yes" or b == "yes")`, func(a, b int) bool { return a != 3 && b != 3 }},
		{`(a == null or a == "yes") and b != null`, func(a, b int) bool { return (a < 2 || a == 3) && b >= 2 }},
	}
	for _, tc := range cases {
		t.Run(tc.expression, func(t *testing.T) {
			var events []map[string]*string
			var expected []bool
			for a := 0; a < 7; a++ {
				for b := 0; b < 7; b++ {
					event := map[string]*string{}
					for name, state := range map[string]int{"a": a, "b": b} {
						if state == 1 {
							event[name] = nil
						}
						if state >= 2 {
							value := []string{"", "yes", "no", "YES", "null"}[state-2]
							event[name] = &value
						}
					}
					events = append(events, event)
					expected = append(expected, tc.want(a, b))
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
	if err := eventOracleNodePayload(e); err != nil {
		t.Fatal(err)
	}
	switch e.Operator {
	case BooleanValue:
		if e.Value == nil || e.Condition != nil || e.Scalar != nil || len(e.Children) != 0 {
			t.Fatal("malformed value predicate")
		}
		matched, err := eventOracleValue(e.Value.Expression, event)
		if err != nil {
			t.Fatal(err)
		}
		return matched != e.Value.Negated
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
		if len(e.Children) > 0 {
			t.Fatal("condition has children")
		}
		matched, err := eventOracleCondition(e.Condition, event)
		if err != nil {
			t.Fatal(err)
		}
		return matched

	default:
		t.Fatalf("unsupported expression operator %q", e.Operator)
		return false
	}
}

func eventOracleNodePayload(e *SemanticExpression) error {
	if e == nil {
		return fmt.Errorf("missing expression")
	}
	if e.Operator != BooleanValue && e.Value != nil {
		return fmt.Errorf("contradictory value predicate")
	}
	return nil
}

// eventOracleValue interprets only the same bounded atomic vocabulary as
// eventOracleCondition; in particular, null-bearing membership stays rejected.
func eventOracleValue(v *ValueExpression, event map[string]*string) (bool, error) {
	if v == nil {
		return false, fmt.Errorf("missing value")
	}
	if !eventOracleValuePayload(v) {
		return false, fmt.Errorf("contradictory value payload")
	}
	switch v.Kind {
	case ValueGroup, ValueNot:
		if len(v.Children) != 1 {
			return false, fmt.Errorf("bad unary arity")
		}
		m, err := eventOracleValue(v.Children[0], event)
		return m != (v.Kind == ValueNot), err
	case ValueLiteral:
		if v.Literal == nil || v.Literal.Kind != OperandBool || (v.Literal.Text != "true" && v.Literal.Text != "false") {
			return false, fmt.Errorf("unsupported Boolean literal")
		}
		return v.Literal.Text == "true", nil
	case ValueBinary:
		if len(v.Children) != 2 {
			return false, fmt.Errorf("bad binary arity")
		}
		if v.Operator == "and" || v.Operator == "or" {
			l, err := eventOracleValue(v.Children[0], event)
			if err != nil {
				return false, err
			}
			r, err := eventOracleValue(v.Children[1], event)
			if err != nil {
				return false, err
			}
			if v.Operator == "and" {
				return l && r, nil
			}
			return l || r, nil
		}
	}
	if v.Kind != ValueBinary && v.Kind != ValueMembership {
		return false, fmt.Errorf("unsupported value kind %s", v.Kind)
	}
	if len(v.Children) < 2 {
		return false, fmt.Errorf("missing operands")
	}
	f := v.Children[0]
	if f == nil || !eventOracleValuePayload(f) || f.Kind != ValueField || len(f.FieldPath) != 1 || f.FieldPath[0].IsIndex || f.FieldPath[0].Name == "" {
		return false, fmt.Errorf("unsupported field")
	}
	c := &Condition{Field: f.FieldPath[0].Name, Operator: v.Operator, CaseInsensitive: v.Insensitive, IsOptional: f.Optional, Negated: v.Negated}
	if v.Kind == ValueMembership {
		c.Operator = "in"
		c.RHS = &Operand{Kind: OperandList}
	}
	for _, item := range v.Children[1:] {
		if item == nil || !eventOracleValuePayload(item) || item.Kind != ValueLiteral || item.Literal == nil {
			return false, fmt.Errorf("unsupported value operand")
		}
		if v.Kind == ValueMembership {
			c.RHS.Items = append(c.RHS.Items, *item.Literal)
		} else {
			if c.RHS != nil {
				return false, fmt.Errorf("bad comparison arity")
			}
			c.RHS = item.Literal
		}
	}
	return eventOracleCondition(c, event)
}

func eventOracleValuePayload(v *ValueExpression) bool {
	if v == nil {
		return false
	}
	var expected ValueExpression
	switch v.Kind {
	case ValueGroup, ValueNot:
		expected = ValueExpression{Kind: v.Kind, Children: v.Children}
	case ValueBinary:
		expected = ValueExpression{Kind: v.Kind, Operator: v.Operator, Children: v.Children}
	case ValueMembership:
		expected = ValueExpression{Kind: v.Kind, Negated: v.Negated, Insensitive: v.Insensitive, Children: v.Children}
	case ValueField:
		expected = ValueExpression{Kind: v.Kind, FieldPath: v.FieldPath, Optional: v.Optional}
	case ValueLiteral:
		expected = ValueExpression{Kind: v.Kind, Literal: v.Literal}
	default:
		return false
	}
	return reflect.DeepEqual(*v, expected)
}

// eventOracleCondition implements only the declared mapped keyword domain.
func eventOracleCondition(c *Condition, event map[string]*string) (bool, error) {
	if c == nil || c.RHS == nil {
		return false, fmt.Errorf("missing condition or RHS")
	}
	if c.Function != "" || c.ValueIsField || len(c.CoFields) > 0 || c.Lineage != "" {
		return false, fmt.Errorf("unsupported condition: %+v", c)
	}
	if c.Operator != "==" && c.Operator != "!=" && c.Operator != "in" {
		return false, fmt.Errorf("unsupported operator %q", c.Operator)
	}
	value := event[c.Field]
	if c.CaseInsensitive && value == nil {
		return false, fmt.Errorf("nullable case-insensitive comparison excluded")
	}
	items := []Operand{*c.RHS}
	if c.RHS.Kind == OperandList {
		if c.Operator == "!=" || len(c.RHS.Items) == 0 || c.RHS.Text != "" || c.RHS.Optional {
			return false, fmt.Errorf("unsupported list")
		}
		items = c.RHS.Items
	} else if c.Operator == "in" {
		return false, fmt.Errorf("membership requires list")
	}
	for _, item := range items {
		if item.Optional || len(item.Items) != 0 || (item.Kind != OperandString && item.Kind != OperandNull) || (item.Kind == OperandNull && (c.Operator == "in" || item.Text != "")) {
			return false, fmt.Errorf("unsupported operand: %+v", item)
		}
	}
	matched := false
	for _, item := range items {
		if item.Kind == OperandNull {
			matched = matched || value == nil
			continue
		}
		if value != nil {
			equal := *value == item.Text
			if c.CaseInsensitive {
				equal = strings.EqualFold(*value, item.Text)
			}
			matched = matched || equal
		}
	}
	if c.Operator == "!=" {
		matched = !matched
	}
	return matched != c.Negated, nil
}

func TestEventOracleConditionDomain(t *testing.T) {
	yes, no := "yes", "no"
	str := Operand{Kind: OperandString, Text: "yes"}
	null := Operand{Kind: OperandNull}
	list := func(items ...Operand) *Operand { return &Operand{Kind: OperandList, Items: items} }
	base := Condition{Field: "a", Operator: "==", RHS: &str, Value: "wrong", Alternatives: []string{"wrong"}}
	if got, err := eventOracleCondition(&base, map[string]*string{"a": &yes}); err != nil || !got {
		t.Fatalf("typed scalar: %t %v", got, err)
	}
	base.RHS = list(str, null)
	for _, tc := range []struct {
		value *string
		want  bool
	}{{nil, true}, {&yes, true}, {&no, false}} {
		got, err := eventOracleCondition(&base, map[string]*string{"a": tc.value})
		if err != nil || got != tc.want {
			t.Fatalf("typed union: %t %v", got, err)
		}
	}
	literalNull, empty := "null", ""
	base.RHS = list(null, Operand{Kind: OperandString, Text: "null"})
	for _, tc := range []struct {
		value *string
		want  bool
	}{{nil, true}, {&literalNull, true}, {&yes, false}, {&empty, false}} {
		got, err := eventOracleCondition(&base, map[string]*string{"a": tc.value})
		if err != nil || got != tc.want {
			t.Fatalf("null union: %t %v", got, err)
		}
	}
	bad := []struct {
		name  string
		c     *Condition
		event map[string]*string
	}{
		{"nil", nil, nil}, {"missing RHS", &Condition{Operator: "=="}, nil},
		{"empty list", &Condition{Operator: "in", RHS: list()}, nil},
		{"inequality list", &Condition{Operator: "!=", RHS: list(str)}, nil},
		{"null IN", &Condition{Field: "a", Operator: "in", RHS: list(str, null)}, map[string]*string{"a": &yes}},
		{"operator", &Condition{Operator: ":", RHS: &str}, nil},
		{"function", &Condition{Operator: "==", RHS: &str, Function: "f"}, nil},
		{"field", &Condition{Operator: "==", RHS: &str, ValueIsField: true}, nil},
		{"cofields", &Condition{Operator: "==", RHS: &str, CoFields: []string{"b"}}, nil},
		{"lineage", &Condition{Operator: "==", RHS: &str, Lineage: "x"}, nil},
		{"nullable insensitive", &Condition{Operator: "==", RHS: &str, CaseInsensitive: true}, nil},
	}
	for _, kind := range []OperandKind{"unknown", OperandNumber, OperandBool, OperandField, OperandExpression, OperandList} {
		bad = append(bad, struct {
			name  string
			c     *Condition
			event map[string]*string
		}{string(kind), &Condition{Field: "a", Operator: "in", RHS: list(str, Operand{Kind: kind})}, map[string]*string{"a": &yes}})
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := eventOracleCondition(tc.c, tc.event); err == nil {
				t.Fatal("expected rejection")
			}
		})
	}
}

func TestEventOracleRejectsContradictoryValuePayload(t *testing.T) {
	for _, query := range []string{`process where a == "yes"`, `process where a == "yes" and b == "yes"`, `process where a == "yes" or b == "yes"`} {
		e := AnalyzeQuery(query).Expression
		e.Value = &ValuePredicate{Expression: &ValueExpression{Kind: ValueLiteral, Literal: &Operand{Kind: OperandBool, Text: "true"}}}
		if err := eventOracleNodePayload(e); err == nil {
			t.Errorf("ignored extra value for %s", query)
		}
	}
	if _, err := eventOracleValue(&ValueExpression{Kind: ValueMembership, Children: []*ValueExpression{{Kind: ValueField, FieldPath: []ValueFieldSegment{{Name: "a"}}}, {Kind: ValueLiteral, Literal: &Operand{Kind: OperandNull}}}}, nil); err == nil {
		t.Fatal("typed null IN accepted")
	}
}
