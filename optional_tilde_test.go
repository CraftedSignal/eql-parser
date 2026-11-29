package eql

import (
	"context"
	"strings"
	"testing"
)

// Elastic EqlBase.g4 admits TILDE_IDENTIFIER only as functionName;
// qualifiedName segments must be IDENTIFIER or QUOTED_IDENTIFIER.
func TestFieldTildeDiagnosticsAcrossPublicAPIs(t *testing.T) {
	for _, field := range []string{"foo~", "?foo~", "foo.bar~", "?foo.bar~", "foo~.bar", "?foo~.bar", "foo[0].bar~"} {
		expression := field + ` == "x" and marker == 1`
		query := "process where " + expression
		for name, parse := range map[string]func() error{
			"parse":              func() error { _, err := Parse(query); return err },
			"parse context":      func() error { _, err := ParseContext(context.Background(), query); return err },
			"expression":         func() error { _, err := ParseExpression(expression); return err },
			"expression context": func() error { _, err := ParseExpressionContext(context.Background(), expression); return err },
		} {
			if err := parse(); err == nil || !strings.Contains(err.Error(), "'~' is only valid on function names") {
				t.Errorf("%s %s: %v", name, field, err)
			}
		}
		for name, r := range map[string]*ParseResult{"extract": ExtractConditions(query), "extract context": ExtractConditionsContext(context.Background(), query)} {
			if !strings.Contains(strings.Join(r.Errors, ";"), "'~' is only valid on function names") {
				t.Errorf("%s %s accepted: %+v", name, field, r)
			}
			if len(r.Conditions) != 2 || r.Conditions[1].Field != "marker" {
				t.Errorf("%s %s recovery lost sibling: %+v", name, field, r.Conditions)
			}
		}
		for name, r := range map[string]*SemanticQuery{"analyze": AnalyzeQuery(query), "analyze context": AnalyzeQueryContext(context.Background(), query)} {
			if !strings.Contains(strings.Join(r.Errors, ";"), "'~' is only valid on function names") {
				t.Errorf("%s %s accepted: %+v", name, field, r)
			}
			if len(r.Conditions) != 2 || r.Conditions[1].Field != "marker" {
				t.Errorf("%s %s recovery lost sibling: %+v", name, field, r.Conditions)
			}
		}
	}
}

func TestFieldTildeQuotedAndOperatorControls(t *testing.T) {
	for _, expression := range []string{"?`foo~` == \"x\"", "foo.`bar~` == \"x\"", "?foo.`bar~` == \"x\"", `endsWith~(?foo.bar, "X")`, `?foo.bar in~ ("X")`, `?foo.bar like~ "X*"`, `?foo.bar regex~ "X.*"`} {
		q, err := Parse("process where " + expression)
		if err != nil {
			t.Fatalf("valid %s: %v", expression, err)
		}
		again, err := Parse(q.String())
		if err != nil || again.String() != q.String() {
			t.Fatalf("roundtrip %s: %v", expression, err)
		}
		r := ExtractConditions(q.String())
		if len(r.Errors) != 0 || len(r.Conditions) != 1 || !r.Conditions[0].IsOptional && strings.Contains(expression, "?") {
			t.Errorf("control %s: %+v", expression, r)
		}
	}
}
