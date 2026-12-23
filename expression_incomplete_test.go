package eql

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func incompleteJSON(t *testing.T, v any) bool {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(b, &fields); err != nil {
		t.Fatal(err)
	}
	return string(fields["expression_incomplete"]) == "true"
}

func TestExpressionIncompleteRecovery(t *testing.T) {
	for _, q := range []string{
		"process where a == 1 and", "process where (a == 1",
		"process where a == 1 garbage", "process where a == 1 | filter b == 2 and",
		"process where a == 1 | filter b == 2, c == 3",
		"process where a == 0x", "process where a == \"\\u{1}\"",
		"sequence [process where a == 1 and] [file where b == 2]",
		"sequence [process where a == 1] [file where b == 2] until [process where c == 3 and]",
		"sequence [process where a == 1]",
	} {
		t.Run(q, func(t *testing.T) {
			for _, r := range []*ParseResult{ExtractConditions(q), ExtractConditionsContext(context.Background(), q)} {
				if len(r.Errors) == 0 || r.Expression != nil || !incompleteJSON(t, r) {
					t.Fatalf("unsafe extraction: %+v", r)
				}
			}
			for _, r := range []*SemanticQuery{AnalyzeQuery(q), AnalyzeQueryContext(context.Background(), q)} {
				if len(r.Errors) == 0 || r.Expression != nil || !incompleteJSON(t, r) {
					t.Fatalf("unsafe semantic: %+v", r)
				}
			}
		})
	}
}

func TestExpressionIncompleteHealthySiblings(t *testing.T) {
	q := "sequence [process where a == 1 and] [file where b == 2]"
	r := ExtractConditions(q)
	if r.Sequence == nil || len(r.Sequence.Steps) != 2 {
		t.Fatalf("lost sequence: %+v", r)
	}
	bad, good := r.Sequence.Steps[0].Subquery, r.Sequence.Steps[1].Subquery
	if bad.Expression != nil || !incompleteJSON(t, bad) || len(bad.Errors) == 0 {
		t.Fatalf("unsafe bad child: %+v", bad)
	}
	if good.Expression == nil || incompleteJSON(t, good) || len(good.Errors) != 0 {
		t.Fatalf("damaged healthy child: %+v", good)
	}
}

func TestExpressionIncompleteMalformedParenPreservesSequenceSibling(t *testing.T) {
	q := "sequence [any where (] [file where b == 2]"
	for _, r := range []*ParseResult{ExtractConditions(q), ExtractConditionsContext(context.Background(), q)} {
		if len(r.Errors) == 0 || !r.ExpressionIncomplete || r.Expression != nil || r.Sequence == nil || len(r.Sequence.Steps) != 2 {
			t.Errorf("extraction lost malformed diagnostic or sibling: %+v", r)
			continue
		}
		if strings.Contains(strings.Join(r.Errors, " "), "sequence requires at least two events") {
			t.Fatalf("reported a missing sequence term after preserving the sibling: %+v", r.Errors)
		}
		badStep, goodStep := r.Sequence.Steps[0], r.Sequence.Steps[1]
		bad, good := badStep.Subquery, goodStep.Subquery
		if bad.Expression != nil || !incompleteJSON(t, bad) || len(bad.Errors) == 0 {
			t.Fatalf("malformed first term was certified: %+v", bad)
		}
		if goodStep.EventCategory != "file" || good.Expression == nil || incompleteJSON(t, good) || len(good.Errors) != 0 || len(good.Conditions) != 1 || good.Conditions[0].Field != "b" || good.Conditions[0].Operator != "==" || good.Conditions[0].Value != "2" || good.Conditions[0].RHS == nil || good.Conditions[0].RHS.Kind != OperandNumber || len(r.Conditions) != 1 || r.Conditions[0].SequenceStep != 1 || r.Conditions[0].PipeStage != 0 || r.Conditions[0].Field != "b" {
			t.Fatalf("healthy second term was damaged: %+v", good)
		}
	}
	for _, s := range []*SemanticQuery{AnalyzeQuery(q), AnalyzeQueryContext(context.Background(), q)} {
		if len(s.Errors) == 0 || !s.ExpressionIncomplete || s.Expression != nil || s.Sequence == nil || len(s.Sequence.Steps) != 2 {
			t.Errorf("analysis lost malformed diagnostic or sibling: %+v", s)
			continue
		}
		if strings.Contains(strings.Join(s.Errors, " "), "sequence requires at least two events") {
			t.Fatalf("reported a missing sequence term after preserving the sibling: %+v", s.Errors)
		}
		badStep, goodStep := s.Sequence.Steps[0], s.Sequence.Steps[1]
		bad, good := badStep.Subquery, goodStep.Subquery
		if bad.Expression != nil || !bad.ExpressionIncomplete || len(bad.Errors) == 0 {
			t.Fatalf("malformed first term was certified: %+v", bad)
		}
		if goodStep.EventCategory != "file" || good.Expression == nil || good.ExpressionIncomplete || len(good.Errors) != 0 || len(good.Conditions) != 1 || good.Conditions[0].Field != "b" || good.Conditions[0].Operator != "==" || good.Conditions[0].Value != "2" || good.Conditions[0].RHS == nil || good.Conditions[0].RHS.Kind != OperandNumber || len(s.Conditions) != 1 || s.Conditions[0].SequenceStep != 1 || s.Conditions[0].PipeStage != 0 || s.Conditions[0].Field != "b" {
			t.Fatalf("healthy second term was damaged: %+v", good)
		}
	}
}

func TestExpressionCompleteWithUnrelatedPipeDiagnostics(t *testing.T) {
	for _, q := range []string{"process where a == 1 | head -1", "process where a == 1 | head 0x", "sequence [process where a == 1] [file where b == 2] | head -1"} {
		r, s := ExtractConditions(q), AnalyzeQuery(q)
		if len(r.Errors) == 0 || incompleteJSON(t, r) || incompleteJSON(t, s) || s.Expression == nil {
			t.Fatalf("lost healthy predicate for %q: %+v %+v", q, r, s)
		}
	}
}

func TestExpressionIncompleteResourceErrors(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, r := range []*ParseResult{ExtractConditionsContext(ctx, "process where a == 1"), ExtractConditions(strings.Repeat("x", MaxInputSize+1))} {
		if r.Expression != nil || !incompleteJSON(t, r) || len(r.Errors) == 0 {
			t.Fatalf("unmarked failure: %+v", r)
		}
	}
}

func TestExpressionIncompleteJSONRoundTrip(t *testing.T) {
	q := "sequence [process where a == 1 and] [file where b == 2]"
	original := ExtractConditions(q)
	encoded, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	var restored ParseResult
	if err = json.Unmarshal(encoded, &restored); err != nil {
		t.Fatal(err)
	}
	semantic := semanticFromExtraction(&restored)
	if !restored.ExpressionIncomplete || semantic.Expression != nil || !semantic.ExpressionIncomplete {
		t.Fatalf("restored root resurrected: %+v", semantic)
	}
	bad, good := semantic.Sequence.Steps[0].Subquery, semantic.Sequence.Steps[1].Subquery
	if !bad.ExpressionIncomplete || bad.Expression != nil || len(bad.Errors) == 0 || good.ExpressionIncomplete || good.Expression == nil {
		t.Fatalf("restored children: bad=%+v good=%+v", bad, good)
	}
	valid, _ := json.Marshal(AnalyzeQuery("process where a == 1"))
	if strings.Contains(string(valid), "expression_incomplete") {
		t.Fatalf("false marker serialized: %s", valid)
	}
}

func TestExpressionIncompleteLexicalScopeBoundaries(t *testing.T) {
	for _, q := range []string{
		"/* unfinished", "process where a == 1 |", "process where a == 1 /* unfinished",
		"sequence [process where a == 1] [file where b == 2] until",
		"process where a == 1 | filter", "process where a == 1 | filter b == 0x",
		"process where a == \"\\u{1} unfinished", // reversed lexer diagnostic positions
	} {
		r := ExtractConditions(q)
		if !r.ExpressionIncomplete || r.Expression != nil || len(r.Errors) == 0 {
			t.Fatalf("certified %q: %+v", q, r)
		}
	}
	q := "sequence\r\n [process where name == \"é\\u{1}\"]\r\n [file where b == 2] | head 0x"
	r := ExtractConditions(q)
	if !r.ExpressionIncomplete || r.Sequence.Steps[0].Subquery.Expression != nil || len(r.Sequence.Steps[0].Subquery.Errors) != 1 || r.Sequence.Steps[1].Subquery.Expression == nil || len(r.Sequence.Steps[1].Subquery.Errors) != 0 {
		t.Fatalf("lexical ownership: %+v", r)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, s := range []*SemanticQuery{AnalyzeQueryContext(ctx, q), AnalyzeQuery(strings.Repeat("x", MaxInputSize+1))} {
		if !s.ExpressionIncomplete || s.Expression != nil || len(s.Errors) == 0 {
			t.Fatalf("resource result: %+v", s)
		}
	}
}

func TestExpressionIncompleteOutsideTermBoundary(t *testing.T) {
	q := "sequence [process where a == 1] [file where b == 2] /* unfinished"
	r := ExtractConditions(q)
	if !r.ExpressionIncomplete || len(r.Errors) != 1 {
		t.Fatalf("root: %+v", r)
	}
	for _, step := range r.Sequence.Steps {
		if step.Subquery.ExpressionIncomplete || step.Subquery.Expression == nil || len(step.Subquery.Errors) != 0 {
			t.Fatalf("outside diagnostic leaked: %+v", step.Subquery)
		}
	}
	// Internal parser users need no completeness constructor to parse recovery.
	lex := newLexer("process where a == 1 and")
	parser := &parser{toks: lex.tokens}
	if parser.parseStatement() == nil || parser.completeness == nil || !parser.completeness.incomplete {
		t.Fatal("direct parser lost completeness")
	}
}
