package eql

import (
	"context"
	"strings"
	"testing"
)

// Even without a recoverable token, malformed input must retain the lexer's
// actionable diagnostic rather than being mislabeled as an empty query.
func TestTokenlessLexicalDiagnosticsAcrossPublicAPIs(t *testing.T) {
	for _, query := range []string{"/* unfinished", "\n  /* outer /* nested */", "/* valid */\n/* unfinished"} {
		t.Run(query, func(t *testing.T) {
			_, parseErr := Parse(query)
			_, expressionErr := ParseExpression(query)
			_, parseContextErr := ParseContext(context.Background(), query)
			_, expressionContextErr := ParseExpressionContext(context.Background(), query)
			extracted := ExtractConditions(query)
			for name, message := range map[string]string{"Parse": tokenlessDiagnosticText(parseErr), "ParseContext": tokenlessDiagnosticText(parseContextErr), "ParseExpressionContext": tokenlessDiagnosticText(expressionContextErr), "ParseExpression": tokenlessDiagnosticText(expressionErr), "ExtractConditions": strings.Join(extracted.Errors, "; "), "AnalyzeQuery": strings.Join(AnalyzeQuery(query).Errors, "; ")} {
				if !strings.Contains(message, "unterminated block comment") || strings.Contains(message, ErrEmptyQuery.Error()) {
					t.Errorf("%s diagnostic = %q", name, message)
				}
			}
			if len(extracted.Conditions) != 0 || extracted.Expression != nil {
				t.Fatalf("tokenless query returned predicates: %#v", extracted)
			}
		})
	}
}

func tokenlessDiagnosticText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestValidTokenlessInputRemainsEmpty(t *testing.T) {
	for _, query := range []string{"", " \n\t", "// comment", "/* complete */", "/* outer /* nested */ complete */"} {
		_, parseErr := Parse(query)
		_, expressionErr := ParseExpression(query)
		result := ExtractConditions(query)
		if tokenlessDiagnosticText(parseErr) != ErrEmptyQuery.Error() || tokenlessDiagnosticText(expressionErr) != ErrEmptyQuery.Error() || len(result.Errors) != 1 || result.Errors[0] != ErrEmptyQuery.Error() {
			t.Errorf("%q: Parse=%v expression=%v extraction=%v", query, parseErr, expressionErr, result.Errors)
		}
	}
}
