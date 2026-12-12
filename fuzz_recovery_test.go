package eql

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func hasRecoveredParserPanic(diagnostics []string) bool {
	return recoveredParserFailure(diagnostics) != nil
}

func TestFuzzRejectsRecoveredParserPanic(t *testing.T) {
	// Exercise the same recovery boundary used by the public extraction APIs.
	recovered := extractWithBudget(`process where a == 1`, newParseBudget(panickingContext{context.Background()}))
	if !hasRecoveredParserPanic(recovered.Errors) {
		t.Fatalf("fuzz detector accepted recovered panic: %v", recovered.Errors)
	}
	semantic := semanticFromExtraction(recovered)
	if !hasRecoveredParserPanic(semantic.Errors) {
		t.Fatalf("semantic projection lost recovered panic: %v", semantic.Errors)
	}
	if !hasRecoveredParserPanic(append([]string{"ordinary syntax error"}, recovered.Errors...)) {
		t.Fatal("fuzz detector ignored a later recovered-panic diagnostic")
	}
}

// Unexpected semantic-path panics remain exposed, so native Go fuzzing fails
// automatically. This semantic-boundary control does not isolate a late conversion
// panic: the context panics at each budget check, including during extraction.
func TestFuzzSemanticPanicPropagates(t *testing.T) {
	defer func() {
		if got := recover(); got != "boom" {
			t.Fatalf("semantic boundary panic = %v, want boom", got)
		}
	}()
	analyzeWithBudget(`process where a == 1`, newParseBudget(panickingContext{context.Background()}))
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
	for name, result := range map[string]*SemanticQuery{
		"malformed":         AnalyzeQuery(`process where a ==`),
		"quoted panic text": AnalyzeQuery(`process where a == "parser panic: quoted" and`),
		"canceled":          AnalyzeQueryContext(ctx, `process where a == 1`),
		"input limit":       AnalyzeQuery(strings.Repeat("x", MaxInputSize+1)),
	} {
		if len(result.Errors) == 0 {
			t.Fatalf("%s semantic control has no expected diagnostic", name)
		}
		if hasRecoveredParserPanic(result.Errors) {
			t.Errorf("%s semantic control mistaken for an internal failure: %v", name, result.Errors)
		}
	}
	for _, diagnostics := range [][]string{nil, {`unexpected token "parser panic: quoted"`}, {"parser panic:"}} {
		if hasRecoveredParserPanic(diagnostics) {
			t.Errorf("ordinary diagnostic mistaken for an internal failure: %v", diagnostics)
		}
	}
}

// recoveredParserFailure is the shared boundary for robustness/corpus checks.
func recoveredParserFailure(diagnostics []string) error {
	for _, diagnostic := range diagnostics {
		if strings.HasPrefix(diagnostic, "parser panic: ") {
			return fmt.Errorf("recovered internal failure: %s", diagnostic)
		}
	}
	return nil
}

func TestRobustnessRejectsActualRecovery(t *testing.T) {
	recovered := extractWithBudget(`process where a == 1`, newParseBudget(panickingContext{context.Background()}))
	for name, diagnostics := range map[string][]string{
		"extraction":       recovered.Errors,
		"semantic":         semanticFromExtraction(recovered).Errors,
		"later diagnostic": append([]string{"ordinary syntax error"}, recovered.Errors...),
	} {
		err := recoveredParserFailure(diagnostics)
		if err == nil || !strings.Contains(err.Error(), recovered.Errors[0]) {
			t.Errorf("%s: recovery accepted/lost diagnostic: %v", name, err)
		}
	}
}

func TestRobustnessAllowsExpectedDiagnostics(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for name, result := range map[string]*ParseResult{
		"syntax":      ExtractConditions(`process where a ==`),
		"quoted text": ExtractConditions(`process where a == "parser panic: quoted" and`),
		"cancel":      ExtractConditionsContext(ctx, `process where a == 1`),
		"input limit": ExtractConditions(strings.Repeat("x", MaxInputSize+1)),
	} {
		if len(result.Errors) == 0 {
			t.Fatalf("%s: missing control diagnostic", name)
		}
		if err := recoveredParserFailure(result.Errors); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}
