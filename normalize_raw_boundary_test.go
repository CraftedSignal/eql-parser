package eql

import (
	"context"
	"testing"
)

// Endgame RAW_DQ_STRING /\?"(\\\"|[^"\r\n])*"/ permits literal
// backslashes before an escaped quote; only the quote is unescaped.
// https://github.com/endgameinc/eql/blob/master/eql/etc/eql.g
func TestNormalizeLegacyRawQuoteBoundaries(t *testing.T) {
	for _, query := range []string{
		`process where a == ?"x\\"–literal" and b == 1`,
		`process where a == ?'x\\'–literal' and b == 1`,
		`process where a == ?"x\\"\nliteral" and b == 1`,
	} {
		parsed, err := Parse(query)
		if err != nil {
			t.Fatalf("valid legacy raw syntax: %v", err)
		}
		want := parsed.Body.(*EventQuery).Where.(*Binary).L.(*Binary).R.(*Literal).Value
		if got := NormalizeQuery(query); got != query {
			t.Errorf("raw source changed: got %q want %q", got, query)
		}
		for _, result := range []*ParseResult{ExtractConditions(query), ExtractConditionsContext(context.Background(), query)} {
			requireNoErrors(t, result)
			if len(result.Conditions) != 2 {
				t.Fatalf("lost predicates: %+v", result.Conditions)
			}
			if result.Conditions[0].Value != want {
				t.Errorf("extracted raw value %q want AST %q", result.Conditions[0].Value, want)
			}
		}
		for _, result := range []*SemanticQuery{AnalyzeQuery(query), AnalyzeQueryContext(context.Background(), query)} {
			if len(result.Errors) != 0 || len(result.Conditions) != 2 || result.Conditions[0].Value != want {
				t.Errorf("semantic raw fidelity: %+v", result)
			}
		}
	}
}

func TestNormalizeAfterLegacyRawTrailingBackslash(t *testing.T) {
	query := `process where a == ?"C:\"\nand b == 1`
	want := "process where a == ?\"C:\\\"\nand b == 1"
	if got := NormalizeQuery(query); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	result := ExtractConditions(query)
	requireNoErrors(t, result)
	requireConditions(t, result, `a == C:\`, "b == 1")
}
