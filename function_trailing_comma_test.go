package eql

import (
	"context"
	"testing"
)

func TestFunctionCallsRejectTrailingComma(t *testing.T) {
	invalid := []struct {
		name  string
		query string
		want  string
		expr  string
	}{
		{"single argument", `process where foo(x,) == true`, `process where foo(x) == true`, `foo(x,) == true`},
		{"nested call", `process where outer(inner(x,), y) == true`, `process where outer(inner(x), y) == true`, `outer(inner(x,), y) == true`},
		{"filter pipe", `process where true | filter foo(x,)`, `process where true | filter foo(x)`, `foo(x,)`},
		{"comment before close", `process where foo(x, /* comment */) == true`, `process where foo(x) == true`, `foo(x, /* comment */) == true`},
		{"comma before eof", `process where foo(x,`, `process where foo(x)`, `foo(x,`},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			parsed, err := Parse(tc.query)
			if err == nil {
				t.Error("Parse accepted a function-call trailing comma")
			}
			if parsed == nil || parsed.String() != tc.want {
				t.Errorf("Parse recovery AST = %v, want %q", parsed, tc.want)
			}
			if _, err := ParseExpression(tc.expr); err == nil {
				t.Error("ParseExpression accepted a function-call trailing comma")
			}
			if got := ExtractConditions(tc.query); len(got.Errors) == 0 {
				t.Error("ExtractConditions reported no error")
			}
			if got := ExtractConditionsContext(context.Background(), tc.query); len(got.Errors) == 0 {
				t.Error("ExtractConditionsContext reported no error")
			}
			if got := AnalyzeQuery(tc.query); len(got.Errors) == 0 {
				t.Error("AnalyzeQuery reported no error")
			}
			if got := AnalyzeQueryContext(context.Background(), tc.query); len(got.Errors) == 0 {
				t.Error("AnalyzeQueryContext reported no error")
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

func TestFunctionCallTrailingCommaRecoveryKeepsFollowingCondition(t *testing.T) {
	query := `process where foo(x,) and y == 1`
	parsed, err := Parse(query)
	if err == nil {
		t.Fatal("Parse accepted a function-call trailing comma")
	}
	if parsed == nil || parsed.String() != `process where foo(x) and y == 1` {
		t.Fatalf("recovery AST = %v", parsed)
	}
	for name, result := range map[string]*ParseResult{
		"extract":         ExtractConditions(query),
		"extract context": ExtractConditionsContext(context.Background(), query),
	} {
		if len(result.Errors) == 0 || len(result.Conditions) != 2 || result.Conditions[1].Field != "y" || result.Conditions[1].Value != "1" {
			t.Errorf("%s did not retain the following condition: %+v", name, result)
		}
	}
}
