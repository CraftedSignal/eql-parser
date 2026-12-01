package eql

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// Elastic's grammar defines lowercase keywords and [A-Za-z] identifiers.
// Tolerant uppercase operator aliases must not consume names in operand slots.
// https://github.com/elastic/elasticsearch/blob/main/x-pack/plugin/eql/src/main/antlr/EqlBase.g4
func TestKeywordIdentifiersInOperandPositions(t *testing.T) {
	for _, name := range []string{"AND", "OR", "NOT", "IN", "LIKE", "REGEX", "WHERE", "SEQUENCE", "JOIN", "SAMPLE", "UNTIL", "BY", "WITH", "MAXSPAN", "OF", "And", "Where"} {
		for _, optional := range []bool{false, true} {
			source := name
			if optional {
				source = "?" + source
			}
			query := "process where " + source + ` == "x"`
			t.Run(source, func(t *testing.T) {
				ast, err := Parse(query)
				if err != nil {
					t.Fatalf("valid identifier rejected: %v", err)
				}
				event := ast.Body.(*EventQuery)
				binary, ok := event.Where.(*Binary)
				if !ok {
					t.Fatalf("wrong AST %T", event.Where)
				}
				field, ok := binary.L.(*Field)
				if !ok || field.Name() != name || field.Optional != optional {
					t.Fatalf("wrong field: %#v", binary.L)
				}
				for _, r := range []*ParseResult{ExtractConditions(query), ExtractConditionsContext(context.Background(), query)} {
					if len(r.Errors) != 0 || len(r.Conditions) != 1 || r.Conditions[0].Field != name || r.Conditions[0].IsOptional != optional || !reflect.DeepEqual(r.Fields, []string{name}) {
						t.Fatalf("extraction lost name: %+v", r)
					}
				}
				for _, r := range []*SemanticQuery{AnalyzeQuery(query), AnalyzeQueryContext(context.Background(), query)} {
					if len(r.Errors) != 0 || r.Expression == nil || r.Expression.Condition == nil || r.Expression.Condition.Field != name || r.Expression.Condition.IsOptional != optional {
						t.Fatalf("semantics lost name: %+v", r)
					}
					encoded, err := json.Marshal(r)
					if err != nil {
						t.Fatal(err)
					}
					var decoded SemanticQuery
					if err = json.Unmarshal(encoded, &decoded); err != nil || decoded.Expression.Condition.Field != name {
						t.Fatalf("JSON lost name: %s %v", encoded, err)
					}
				}
				if _, err = Parse(ast.String()); err != nil {
					t.Fatalf("canonical query rejected: %s %v", ast.String(), err)
				}
			})
		}
	}
}

func TestKeywordIdentifierContextsAndAliases(t *testing.T) {
	for _, expression := range []string{`NOT.field == 1`, `NOT[0] == 1`, `NOT in ("x")`, `NOT IN ("x")`, `f(NOT) == true`, `x == NOT`, `AND + OR == 3`, `AND(IN, ?WHERE) == true`, `WHERE~(IN)`, `IN~(AND)`, `NOT~(OR)`} {
		t.Run(expression, func(t *testing.T) {
			if _, err := ParseExpression(expression); err != nil {
				t.Fatalf("valid identifier context rejected: %v", err)
			}
		})
	}
	for _, category := range []string{"AND", "WHERE", "SEQUENCE", "JOIN", "SAMPLE"} {
		ast, err := Parse(category + ` where IN == "x"`)
		if err != nil {
			t.Errorf("category %s: %v", category, err)
			continue
		}
		event, ok := ast.Body.(*EventQuery)
		if !ok || event.Category != category {
			t.Errorf("category lost: %#v", ast.Body)
		}
	}
	for _, query := range []string{`process WHERE x == 1 AND NOT y == 2 OR z == 3`, `SEQUENCE BY user.name WITH MAXSPAN=1m [process WHERE AND == true] [file WHERE ?IN == "x"]`, `process where NOT x == 1`} {
		if _, err := Parse(query); err != nil {
			t.Errorf("legacy operator alias regressed: %s: %v", query, err)
		}
	}
	// Reference-valid function/arithmetic names take priority over tolerant aliases.
	expression, err := ParseExpression(`NOT(x)`)
	if err != nil {
		t.Fatal(err)
	}
	if fn, ok := expression.(*Call); !ok || fn.Name != "NOT" {
		t.Fatalf("keyword function changed meaning: %#v", expression)
	}
	for _, source := range []string{`NOT +1`, `NOT -1`} {
		e, err := ParseExpression(source)
		if err != nil {
			t.Fatal(err)
		}
		binary, ok := e.(*Binary)
		if !ok {
			t.Fatalf("keyword arithmetic changed meaning: %#v", e)
		}
		field, ok := binary.L.(*Field)
		if !ok || field.Name() != "NOT" {
			t.Fatalf("keyword arithmetic field lost: %#v", binary.L)
		}
	}
	call, err := ParseExpression(`AND~(x)`)
	if err != nil {
		t.Fatal(err)
	}
	fn, ok := call.(*Call)
	if !ok || fn.Name != "AND" || !fn.Insensitive {
		t.Fatalf("keyword function identity lost: %#v", call)
	}
	for _, expression := range []string{`and == 1`, `?in == "x"`, `&& == 1`, `?|| == 2`, `&&(x)`, `AND~ == 1`, `?IN~ == "x"`} {
		if _, err := ParseExpression(expression); err == nil {
			t.Errorf("invalid keyword field accepted: %s", expression)
		}
	}
	if _, err := ParseExpression(strings.Repeat("NOT ", maxExprDepth+1) + `AND == true`); err == nil {
		t.Error("keyword operands bypassed nesting limit")
	}
}

func TestKeywordIdentifierSemanticOperands(t *testing.T) {
	query := `process where AND == ?IN`
	result := AnalyzeQuery(query)
	if len(result.Errors) != 0 || result.Expression == nil || result.Expression.Condition == nil {
		t.Fatalf("missing semantic comparison: %+v", result)
	}
	c := result.Expression.Condition
	if c.Field != "AND" || !c.ValueIsField || c.Value != "IN" || c.RHS == nil || c.RHS.Kind != OperandField || c.RHS.Text != "IN" || !c.RHS.Optional {
		t.Fatalf("field operand lost identity: %+v", c)
	}
	if !reflect.DeepEqual(result.Fields, []string{"AND", "IN"}) {
		t.Fatalf("wrong field inventory: %v", result.Fields)
	}
	expression, err := ParseExpression(`NOT not x == 1`)
	if err != nil {
		t.Fatal(err)
	}
	outer, ok := expression.(*Not)
	if !ok {
		t.Fatalf("legacy nested alias lost: %T", expression)
	}
	if _, ok = outer.X.(*Not); !ok {
		t.Fatalf("nested lowercase not lost: %T", outer.X)
	}
	for _, source := range []string{`! == 1`, `?&& == 2`, `!(x) == 1`} {
		// ! remains a tolerated logical operator, never an identifier. A valid
		// !(x) comparison can parse, but its left side must be logical negation.
		expr, err := ParseExpression(source)
		if err == nil && source != `!(x) == 1` {
			t.Errorf("symbol accepted as name: %s (%T)", source, expr)
		}
		if err == nil && source == `!(x) == 1` {
			if _, ok := expr.(*Not); !ok {
				t.Errorf("symbol no longer negates: %T", expr)
			}
		}
	}
}

func TestKeywordNotFieldNegatedMembership(t *testing.T) {
	expression, err := ParseExpression(`NOT not in ("x")`)
	if err != nil {
		t.Fatalf("valid negated membership rejected: %v", err)
	}
	membership, ok := expression.(*InExpr)
	if !ok || !membership.Negated {
		t.Fatalf("membership meaning lost: %#v", expression)
	}
	field, ok := membership.X.(*Field)
	if !ok || field.Name() != "NOT" {
		t.Fatalf("membership field lost: %#v", membership.X)
	}
}

func TestKeywordTildeFunctionMaximalToken(t *testing.T) {
	for _, name := range []string{"and", "not", "where", "any", "true"} {
		source := name + "~(x)"
		expression, err := ParseExpression(source)
		if err != nil {
			t.Errorf("valid tilde function rejected: %s: %v", source, err)
			continue
		}
		call, ok := expression.(*Call)
		if !ok || call.Name != name || !call.Insensitive {
			t.Errorf("tilde function identity lost: %#v", expression)
		}
	}
	for _, source := range []string{`in~(x)`, `like~(x)`, `regex~(x)`} {
		if _, err := ParseExpression(source); err == nil {
			t.Errorf("reserved predicate name accepted as call: %s", source)
		}
	}
}
