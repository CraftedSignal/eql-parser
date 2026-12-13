package eql

import "testing"

func TestLegacyTrailingCallCommaPublicRegression(t *testing.T) {
	query := `process where wildcard(name,"a*",) and x == 1`
	p, err := Parse(query)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if p.String() != `process where wildcard(name, "a*") and x == 1` {
		t.Fatalf("canonical: %s", p.String())
	}
	for name, result := range map[string]*ParseResult{"extract": ExtractConditions(query)} {
		if len(result.Errors) != 0 || result.ExpressionIncomplete || result.Expression == nil || len(result.Conditions) != 2 {
			t.Errorf("%s: %+v", name, result)
		}
	}
	if result := AnalyzeQuery(query); len(result.Errors) != 0 || result.ExpressionIncomplete || result.Expression == nil {
		t.Fatalf("analysis: %+v", result)
	}
}
