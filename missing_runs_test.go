package eql

import (
	"encoding/json"
	"strings"
	"testing"
)

const missingRunsQuery = `sequence with maxspan=1m [a where true] ![b where true] with runs=2 [c where true]`

func TestSequenceMissingStepRunsPreserveShape(t *testing.T) {
	ast, err := Parse(missingRunsQuery)
	if err != nil {
		t.Fatalf("Parse rejected documented missing-step runs: %v", err)
	}
	seq := ast.Body.(*Sequence)
	if len(seq.Steps) != 3 || !seq.Steps[1].Missing || seq.Steps[1].Runs != 2 || seq.Steps[1].WithKey != "runs" {
		t.Fatalf("authored steps lost missing/runs shape: %+v", seq.Steps)
	}
	if got := ast.String(); got != missingRunsQuery {
		t.Fatalf("round-trip = %q, want %q", got, missingRunsQuery)
	}

	result := ExtractConditions(missingRunsQuery)
	if len(result.Errors) != 0 || result.Sequence == nil || len(result.Sequence.Steps) != 3 {
		t.Fatalf("extract result = %+v", result)
	}
	step := result.Sequence.Steps[1]
	if !step.Missing || step.Runs != 2 || step.EventCategory != "b" || step.ConditionCount != 0 {
		t.Fatalf("missing repeated step was flattened/reclassified: %+v", step)
	}
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var round ParseResult
	if err := json.Unmarshal(data, &round); err != nil {
		t.Fatal(err)
	}
	if round.Sequence == nil || len(round.Sequence.Steps) != 3 || !round.Sequence.Steps[1].Missing || round.Sequence.Steps[1].Runs != 2 {
		t.Fatalf("JSON lost missing runs: %s", data)
	}

	semantic := AnalyzeQuery(missingRunsQuery)
	if len(semantic.Errors) != 0 || semantic.Sequence == nil || len(semantic.Sequence.Steps) != 3 {
		t.Fatalf("semantic result = %+v", semantic)
	}
	semanticStep := semantic.Sequence.Steps[1]
	if !semanticStep.Missing || semanticStep.Runs != 2 || semanticStep.EventCategory != "b" || semanticStep.ConditionCount != 0 {
		t.Fatalf("semantic missing repeated step was flattened/reclassified: %+v", semanticStep)
	}
	data, err = json.Marshal(semantic)
	if err != nil {
		t.Fatal(err)
	}
	var semanticRound SemanticQuery
	if err := json.Unmarshal(data, &semanticRound); err != nil {
		t.Fatal(err)
	}
	if semanticRound.Sequence == nil || len(semanticRound.Sequence.Steps) != 3 || !semanticRound.Sequence.Steps[1].Missing || semanticRound.Sequence.Steps[1].Runs != 2 {
		t.Fatalf("semantic JSON lost missing runs: %s", data)
	}
}

func TestSequenceMissingStepRunsKeepValidation(t *testing.T) {
	for _, query := range []string{
		`sequence [a where true] ![b where true] with runs=2`,  // still needs maxspan
		`sequence with maxspan=1m ![b where true] with runs=2`, // no positive event
		`sequence with maxspan=1m [a where true] ![b where true] with runs=0`,
		`sequence with maxspan=1m [a where true] ![b where true] with runs=101`,
	} {
		if _, err := Parse(query); err == nil {
			t.Errorf("Parse(%q) unexpectedly succeeded", query)
		}
	}

	for _, query := range []string{
		`sequence with maxspan=1m [a where true] ![b where true]`,
		`sequence with maxspan=1m [a where true] ![b where true] with runs=1`,
	} {
		if r := ExtractConditions(query); len(r.Errors) != 0 || r.Sequence == nil {
			t.Errorf("valid control %q: %+v", query, r.Errors)
		}
	}

	if _, err := Parse(`join [a where true] ![b where true] with runs=2`); err == nil || !strings.Contains(err.Error(), "only supported in sequence") {
		t.Errorf("join control error = %v", err)
	}
	if _, err := Parse(`sequence with maxspan=1m [a where true] ![b where true] with runs=100 [c where true] with runs=100 until [d where true] with runs=100`); err == nil || !strings.Contains(err.Error(), "more than 256 queries") {
		t.Errorf("expanded cardinality guard error = %v", err)
	}
}

func TestSequenceMissingRunsConditionAndHeaderRoles(t *testing.T) {
	const query = `sequence by host with maxspan=1m [a where true] ![b where b.id == 2] with runs=2 [c where true] until [d where d.id == 1]`
	result := ExtractConditions(query)
	if len(result.Errors) != 0 || result.Sequence == nil || result.Sequence.MaxSpan != "1m" || len(result.Sequence.ByFields) != 1 || result.Sequence.Until == nil {
		t.Fatalf("sequence metadata = %+v errors=%v", result.Sequence, result.Errors)
	}
	if len(result.Sequence.Steps) != 3 || !result.Sequence.Steps[1].Missing || result.Sequence.Steps[1].Runs != 2 {
		t.Fatalf("steps = %+v", result.Sequence.Steps)
	}
	if len(result.Conditions) != 2 || result.Conditions[0].Field != "b.id" || !result.Conditions[0].FromMissing || result.Conditions[0].SequenceStep != 1 || !result.Conditions[1].FromUntil {
		t.Fatalf("condition roles = %+v", result.Conditions)
	}
}
