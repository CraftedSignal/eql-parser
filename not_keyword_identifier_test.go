package eql

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// EqlBase.g4 has lowercase NOT/IN tokens; IN and IN~ are respectively
// IDENTIFIER and TILDE_IDENTIFIER, valid operands of logical negation.
// https://github.com/elastic/elasticsearch/blob/main/x-pack/plugin/eql/src/main/antlr/EqlBase.g4
func TestLogicalNotKeywordIdentifierOperands(t *testing.T) {
	for _, tc := range []struct{ source, field string }{
		{`not IN == 1`, "IN"}, {`not In == 1`, "In"}, {`not IN`, "IN"}, {`not IN~(x)`, "x"}, {`not In~(x)`, "x"}, {"not `IN` == 1", "IN"}, {`not ?IN == 1`, "IN"}, {`not ?IN`, "IN"}, {`not IN.field == 1`, "IN.field"}, {`not IN[0] == 1`, "IN[0]"}, {`! IN == 1`, "IN"}, {`! IN~(x)`, "x"}, {`NOT IN == 1`, "IN"}, {`NOT ?IN == 1`, "IN"}, {`not IN in (1)`, "IN"}, {`not NOT not in (1)`, "NOT"},
	} {
		source := tc.source
		t.Run(source, func(t *testing.T) {
			expression, err := ParseExpression(source)
			if err != nil {
				t.Fatalf("valid negation rejected: %v", err)
			}
			if _, ok := expression.(*Not); !ok {
				t.Fatalf("expected logical negation, got %T", expression)
			}
			for _, parse := range []func(string) (Expr, error){ParseExpression, func(s string) (Expr, error) { return ParseExpressionContext(context.Background(), s) }} {
				roundtrip, err := parse(ExprString(expression))
				if err != nil || !reflect.DeepEqual(expression, roundtrip) {
					t.Fatalf("expression roundtrip lost meaning: %s: %v", ExprString(expression), err)
				}
			}
			query := "process where " + source
			for _, parse := range []func(string) (*Query, error){Parse, func(s string) (*Query, error) { return ParseContext(context.Background(), s) }} {
				ast, err := parse(query)
				if err != nil {
					t.Fatal(err)
				}
				roundtrip, err := parse(ast.String())
				if err != nil || !reflect.DeepEqual(ast, roundtrip) {
					t.Fatalf("query roundtrip lost meaning: %s: %v", ast.String(), err)
				}
			}
			for _, r := range []*ParseResult{ExtractConditions(query), ExtractConditionsContext(context.Background(), query)} {
				if len(r.Errors) != 0 || !reflect.DeepEqual(r.Fields, []string{tc.field}) {
					t.Fatalf("extraction lost operand: %+v", r)
				}
				if strings.Contains(source, "==") && (len(r.Conditions) != 1 || !r.Conditions[0].Negated || r.Conditions[0].Field != tc.field || r.Conditions[0].IsOptional != strings.Contains(source, "?")) {
					t.Fatalf("extraction lost negated comparison: %+v", r.Conditions)
				}
			}
			for _, r := range []*SemanticQuery{AnalyzeQuery(query), AnalyzeQueryContext(context.Background(), query)} {
				if len(r.Errors) != 0 || r.Expression == nil || !reflect.DeepEqual(r.Fields, []string{tc.field}) {
					t.Fatalf("semantic operand lost: %+v", r)
				}
				if strings.Contains(source, "==") && !strings.Contains(source, "[0]") {
					c := r.Expression.Condition
					if c == nil || !c.Negated || c.Field != tc.field || c.IsOptional != strings.Contains(source, "?") {
						t.Fatalf("semantic negated comparison lost: %+v", r.Expression)
					}
				}
				encoded, err := json.Marshal(r)
				if err != nil {
					t.Fatal(err)
				}
				var decoded SemanticQuery
				if err = json.Unmarshal(encoded, &decoded); err != nil || !reflect.DeepEqual(r.Fields, decoded.Fields) || !reflect.DeepEqual(r.Expression, decoded.Expression) {
					t.Fatalf("JSON lost negation: %s: %v", encoded, err)
				}
			}
		})
	}
}

func TestNotMembershipAndCallControls(t *testing.T) {
	for _, tc := range []struct {
		source, field string
		negated       bool
	}{
		{`x not in (1)`, "x", true}, {`x NOT IN (1)`, "x", true}, {`NOT in (1)`, "NOT", false}, {`NOT IN (1)`, "NOT", false}, {`NOT in~ (1)`, "NOT", false}, {`NOT IN~ (1)`, "NOT", false}, {`NOT not in (1)`, "NOT", true}, {`NOT NOT IN (1)`, "NOT", true},
	} {
		source := tc.source
		e, err := ParseExpression(source)
		if err != nil {
			t.Fatalf("membership %s: %v", source, err)
		}
		membership, ok := e.(*InExpr)
		if !ok {
			t.Fatalf("%s: expected membership, got %T", source, e)
		}
		field, ok := membership.X.(*Field)
		if !ok || field.Name() != tc.field || membership.Negated != tc.negated {
			t.Fatalf("%s: membership changed: %#v", source, membership)
		}

	}
	for _, source := range []string{`NOT(x)`, `NOT~(x)`} {
		e, err := ParseExpression(source)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := e.(*Call); !ok {
			t.Fatalf("%s: %T", source, e)
		}
	}
	for _, source := range []string{`not in (1)`, `not in~ (1)`, `! in (1)`} {
		if _, err := ParseExpression(source); err == nil {
			t.Errorf("invalid standalone membership accepted: %s", source)
		}
	}
	if _, err := ParseExpression(strings.Repeat("not ", maxExprDepth+1) + `IN == 1`); err == nil {
		t.Fatal("keyword identifier bypassed nesting limit")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ParseExpressionContext(ctx, `not IN == 1`); err == nil {
		t.Fatal("canceled parse succeeded")
	}
}
