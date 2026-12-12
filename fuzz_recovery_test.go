package eql

import (
	"context"
	"strings"
	"testing"
)

func hasRecoveredParserPanic(diagnostics []string) bool {
	for _, diagnostic := range diagnostics {
		if strings.HasPrefix(diagnostic, "parser panic: ") {
			return true
		}
	}
	return false
}

func TestFuzzRejectsRecoveredParserPanic(t *testing.T) {
	// Exercise the same recovery boundary used by the public extraction APIs.
	recovered := extractWithBudget(`process where a == 1`, newParseBudget(panickingContext{context.Background()}))
	if !hasRecoveredParserPanic(recovered.Errors) {
		t.Fatalf("fuzz detector accepted recovered panic: %v", recovered.Errors)
	}
	if !hasRecoveredParserPanic(append([]string{"ordinary syntax error"}, recovered.Errors...)) {
		t.Fatal("fuzz detector ignored a later recovered-panic diagnostic")
	}
}

func TestFuzzAllowsExpectedDiagnostics(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for name, result := range map[string]*ParseResult{
		"malformed":         ExtractConditions(`process where a ==`),
		"quoted panic text": ExtractConditions(`process where a == "parser panic: quoted" and`),
		"canceled":          ExtractConditionsContext(ctx, `process where a == 1`),
		"input limit":       ExtractConditions(strings.Repeat("x", MaxInputSize+1)),
	} {
		if len(result.Errors) == 0 {
			t.Fatalf("%s control has no expected diagnostic", name)
		}
		if hasRecoveredParserPanic(result.Errors) {
			t.Errorf("%s mistaken for an internal failure: %v", name, result.Errors)
		}
	}
	for _, diagnostics := range [][]string{nil, {`unexpected token "parser panic: quoted"`}, {"parser panic:"}} {
		if hasRecoveredParserPanic(diagnostics) {
			t.Errorf("ordinary diagnostic mistaken for an internal failure: %v", diagnostics)
		}
	}
}
