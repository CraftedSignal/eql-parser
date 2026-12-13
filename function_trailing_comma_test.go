package eql

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestFunctionCallsRejectMalformedArguments(t *testing.T) {
	for _, expr := range []string{`foo(,)`, `foo(,x)`, `foo(x,,)`, `foo(x,,y)`, `foo(x,`, `foo(x`, `foo(x, /* unterminated)`, "foo(x, // comment"} {
		t.Run(expr, func(t *testing.T) {
			query := "process where " + expr
			if _, err := Parse(query); err == nil {
				t.Error("Parse accepted malformed call")
			}
			if _, err := ParseExpression(expr); err == nil {
				t.Error("ParseExpression accepted malformed call")
			}
			for name, result := range map[string]*ParseResult{"extract": ExtractConditions(query), "context": ExtractConditionsContext(context.Background(), query)} {
				if len(result.Errors) == 0 || !result.ExpressionIncomplete {
					t.Errorf("%s: %+v", name, result)
				}
			}
			for name, result := range map[string]*SemanticQuery{"analysis": AnalyzeQuery(query), "context": AnalyzeQueryContext(context.Background(), query)} {
				if len(result.Errors) == 0 || !result.ExpressionIncomplete {
					t.Errorf("%s: %+v", name, result)
				}
			}
		})
	}
}

func TestFunctionCallsAcceptEmptyAndMultipleArguments(t *testing.T) {
	valid := []string{
		`process where foo() == true`,
		`process where foo(x, y, 3) == true`,
		`process where outer(inner(), x) == true`,
	}
	for _, query := range valid {
		t.Run(query, func(t *testing.T) {
			if got, err := Parse(query); err != nil || got.String() != query {
				t.Fatalf("Parse = %v, %v; want %q", got, err, query)
			}
			expr := query[len("process where "):]
			if _, err := ParseExpression(expr); err != nil {
				t.Fatalf("ParseExpression: %v", err)
			}
			if got := ExtractConditions(query); len(got.Errors) != 0 {
				t.Fatalf("ExtractConditions: %v", got.Errors)
			}
			if got := ExtractConditionsContext(context.Background(), query); len(got.Errors) != 0 {
				t.Fatalf("ExtractConditionsContext: %v", got.Errors)
			}
			if got := AnalyzeQuery(query); len(got.Errors) != 0 {
				t.Fatalf("AnalyzeQuery: %v", got.Errors)
			}
			if got := AnalyzeQueryContext(context.Background(), query); len(got.Errors) != 0 {
				t.Fatalf("AnalyzeQueryContext: %v", got.Errors)
			}
		})
	}
}

func TestLegacyTrailingCallsCanonicalAndContext(t *testing.T) {
	for _, tc := range []struct{ expr, canonical string }{
		{`foo(x,)`, `foo(x)`},
		{"foo(x, // line\n)", `foo(x)`},
		{`foo(x, /* block */)`, `foo(x)`},
		{`outer(inner(x,), "a,)",)`, `outer(inner(x), "a,)")`},
	} {
		t.Run(tc.expr, func(t *testing.T) {
			e, err := ParseExpression(tc.expr)
			if err != nil || legacyRender(e) != tc.canonical {
				t.Fatalf("expression = %v, %v", e, err)
			}
			query := `process where ` + tc.expr
			parsed, err := Parse(query)
			if err != nil || parsed.String() != `process where `+tc.canonical {
				t.Fatalf("parse = %v, %v", parsed, err)
			}
			for name, r := range map[string]*ParseResult{"plain": ExtractConditions(query), "context": ExtractConditionsContext(context.Background(), query)} {
				if len(r.Errors) != 0 || r.ExpressionIncomplete || r.Expression == nil {
					t.Errorf("%s: %+v", name, r)
				}
			}
			for name, r := range map[string]*SemanticQuery{"plain": AnalyzeQuery(query), "context": AnalyzeQueryContext(context.Background(), query)} {
				if len(r.Errors) != 0 || r.ExpressionIncomplete || r.Expression == nil {
					t.Errorf("%s: %+v", name, r)
				}
			}
		})
	}
}

func TestLegacyTrailingCallFilterStageAndJSON(t *testing.T) {
	query := `process where true | head 1 | filter foo(x, "a,)",)`
	sem := AnalyzeQuery(query)
	if len(sem.Errors) != 0 || sem.ExpressionIncomplete || sem.Expression == nil || len(sem.Expression.Children) != 2 {
		t.Fatalf("analysis: %+v", sem)
	}
	leaf := sem.Expression.Children[1]
	if leaf.PipeStage != 2 || leaf.Scalar == nil || leaf.Scalar.Syntax != `foo(x, "a,)")` {
		t.Fatalf("filter: %+v", leaf)
	}
	if len(sem.Conditions) != 1 || sem.Conditions[0].Value != "a,)" || sem.Conditions[0].PipeStage != 2 {
		t.Fatalf("conditions: %+v", sem.Conditions)
	}
	b, err := json.Marshal(sem)
	if err != nil {
		t.Fatal(err)
	}
	var decoded SemanticQuery
	if err = json.Unmarshal(b, &decoded); err != nil || !reflect.DeepEqual(sem, &decoded) {
		t.Fatalf("JSON: %v, %+v", err, decoded)
	}
}

func TestLegacyTrailingCallThenMalformedSuffix(t *testing.T) {
	query := "process where foo(x,) and y == 1 and\n z =="
	parsed, err := Parse(query)
	if err == nil || !strings.Contains(err.Error(), "line 2:") {
		t.Fatalf("diagnostic: %v", err)
	}
	if parsed == nil || !strings.Contains(parsed.String(), "y == 1") {
		t.Fatalf("recovery: %v", parsed)
	}
	result := ExtractConditions(query)
	if len(result.Errors) == 0 || !result.ExpressionIncomplete || len(result.Conditions) < 2 || result.Conditions[1].Field != "y" {
		t.Fatalf("recovery: %+v", result)
	}
}

func legacyRender(e Expr) string {
	if e == nil {
		return ""
	}
	var b strings.Builder
	e.render(&b)
	return b.String()
}
