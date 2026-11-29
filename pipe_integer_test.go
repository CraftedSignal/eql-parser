package eql

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// Pinned Elastic LogicalPlanTests.testFoldedHeadTailValidValue accepts
// 2147483648-1. Arithmetic cases also follow QL Arithmetics and parseIntegral.
// https://github.com/elastic/elasticsearch/blob/4c2ca9ea6e3ed7d649327d94297960dd3d60b594/x-pack/plugin/eql/src/test/java/org/elasticsearch/xpack/eql/parser/LogicalPlanTests.java
func TestHeadTailIntegerExpressions(t *testing.T) {
	for _, tc := range []struct {
		expression string
		valid      bool
	}{
		{"0", true}, {"1", true}, {"0001", true}, {"2147483647", true},
		{"2147483648-1", true}, {"(1+2)*3", true}, {"+1", true}, {"--1", true}, {"(1)", true},
		{"7/3", true}, {"(-7/3)+3", true}, {"(-7%3)+2", true}, {"7%-3", true},
		{"((-2147483647-1)/-1)+2147483647+1", true},
		{"((-9223372036854775807-1)/-1)+9223372036854775807+1", true},
		{"(-2147483647-1)%-1", true},
		{"18446744073709551615-18446744073709551614", true},
		{"18446744073709551615+(-1)-18446744073709551614", true},
		{"9223372036854775808/9223372036854775808", true},
		{"2147483648", false}, {"-1", false}, {"2147483647+1-1", false},
		{"2147483647*2/2", false}, {"9223372036854775807+1-1", false},
		{"9223372036854775807*2/2", false}, {"-(-2147483647-1)+1", false},
		{"-9223372036854775808", false}, {"-18446744073709551615", false},
		{"18446744073709551615+1-1", false},
		{"9223372036854775808-9223372036854775809+1", false},
		{"18446744073709551616-18446744073709551615", false},
		{"1/0", false}, {"1%0", false}, {"1.0", false}, {"1e0", false}, {"2.0-1.0", false},
		{"null+1", false}, {"true", false}, {"\"1\"", false}, {"pid", false}, {"length(\"x\")", false},
		{strings.Repeat("0", 999) + "1", true}, {strings.Repeat("0", 1000) + "1", false},
	} {
		name := tc.expression
		if len(name) > 60 {
			name = name[:60]
		}
		t.Run(name, func(t *testing.T) {
			for _, pipe := range []string{"head", "tail"} {
				query := `process where x == 1 | ` + pipe + ` ` + tc.expression
				for name, parse := range map[string]func(string) (*Query, error){"parse": Parse, "context": func(s string) (*Query, error) { return ParseContext(context.Background(), s) }} {
					ast, err := parse(query)
					if (err == nil) != tc.valid {
						t.Errorf("%s %s validity=%v error=%v", name, pipe, tc.valid, err)
					}
					if ast == nil || len(ast.Pipes) != 1 || len(ast.Pipes[0].Args) != 1 {
						t.Fatalf("%s lost AST: %+v", name, ast)
					}
					rendered := ast.String()
					again, againErr := parse(rendered)
					if (againErr == nil) != tc.valid || again == nil || again.String() != rendered {
						t.Errorf("roundtrip changed validity/source: %s %v", rendered, againErr)
					}
				}
				for name, r := range map[string]*ParseResult{"extract": ExtractConditions(query), "extract-context": ExtractConditionsContext(context.Background(), query)} {
					if (len(r.Errors) == 0) != tc.valid || len(r.Conditions) != 1 || len(r.Pipes) != 1 || len(r.Pipes[0].Args) != 1 {
						t.Errorf("%s %s lost validity/metadata: %+v", name, pipe, r)
					}
				}
				for name, r := range map[string]*SemanticQuery{"analyze": AnalyzeQuery(query), "analyze-context": AnalyzeQueryContext(context.Background(), query)} {
					if (len(r.Errors) == 0) != tc.valid || len(r.Conditions) != 1 || len(r.Pipes) != 1 || len(r.Pipes[0].Args) != 1 {
						t.Errorf("%s %s lost validity/metadata: %+v", name, pipe, r)
					}
				}
			}
		})
	}
}

func TestHeadTailIntegerMetadataRetainsExpression(t *testing.T) {
	query := `process where x == 1 | head (2147483648 - 1)`
	r, s := ExtractConditions(query), AnalyzeQuery(query)
	if !reflect.DeepEqual(r.Pipes, s.Pipes) || len(r.Pipes) != 1 || !reflect.DeepEqual(r.Pipes[0].Args, []string{"(2147483648 - 1)"}) {
		t.Fatalf("source replaced by folded limit: %+v %+v", r.Pipes, s.Pipes)
	}
}

func TestPipeIntegerFoldValuesAndLimits(t *testing.T) {
	for expression, want := range map[string]int64{
		"7/3": 2, "(-7/3)+3": 1, "(-7%3)+2": 1, "7%-3": 1,
		"2147483648-1": 2147483647,
		"18446744073709551615-18446744073709551614": 1,
		"((-2147483647-1)/-1)+2147483647+1":         0,
	} {
		ast, err := ParseExpression(expression)
		if err != nil {
			t.Fatal(err)
		}
		n, ok := foldPipeInteger(ast, newParseBudget(context.Background()))
		if !ok || n.value.Int64() != want {
			t.Errorf("%s = %s,%v want %d", expression, n.value.String(), ok, want)
		}
	}
	// Left-associative trees may be much deeper than parenthesized input. The
	// evaluator must visit each node once without using recursive traversal.
	var expression Expr = &Literal{Kind: LitNumber, Text: "1"}
	for range 5000 {
		expression = &Binary{Op: "+", L: expression, R: &Literal{Kind: LitNumber, Text: "1"}}
	}
	n, ok := foldPipeInteger(expression, newParseBudget(context.Background()))
	if !ok || n.value.Int64() != 5001 {
		t.Fatalf("long chain = %s,%v", n.value.String(), ok)
	}
	for _, resource := range []string{"work", "cancel"} {
		t.Run(resource, func(t *testing.T) {
			ctx := context.Background()
			if resource == "cancel" {
				ctx = &checkpointContext{Context: ctx, remaining: 8}
			}
			budget := newParseBudget(ctx)
			if resource == "work" {
				budget.work = 8
			}
			defer func() {
				value := recover()
				if value == nil {
					t.Fatal("fold bypassed resource limit")
				}
				err := recoveredParseError(value)
				want := ErrResourceLimit
				if resource == "cancel" {
					want = context.Canceled
				}
				if !errors.Is(err, want) {
					t.Fatalf("unexpected fold abort: %v", err)
				}
			}()
			_, _ = foldPipeInteger(expression, budget)
		})
	}
}
