package eql

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

const missingUntilRunsQuery = `sequence with maxspan=1m [a where a.id == 1] [b where b.id == 2] until ![c where c.id == 3] with runs=2`

func TestMissingUntilRunsNormalizeRepeatedMissingStep(t *testing.T) {
	ast, err := Parse(missingUntilRunsQuery)
	if err != nil {
		t.Fatal(err)
	}
	if got := ast.String(); got != missingUntilRunsQuery {
		t.Fatalf("source roundtrip = %q, want %q", got, missingUntilRunsQuery)
	}
	sequence := ast.Body.(*Sequence)
	if len(sequence.Steps) != 2 || sequence.Until == nil || !sequence.Until.Missing || sequence.Until.Runs != 2 {
		t.Fatalf("authored placement changed: %+v", sequence)
	}

	parsed := ExtractConditions(missingUntilRunsQuery)
	if len(parsed.Errors) != 0 || parsed.Sequence == nil || len(parsed.Sequence.Steps) != 3 || parsed.Sequence.Until == nil {
		t.Fatalf("extracted = %+v", parsed)
	}
	repeated, until := parsed.Sequence.Steps[2], parsed.Sequence.Until
	if !repeated.Missing || repeated.Runs != 1 || !until.Missing || until.Runs != 1 || repeated.EventCategory != "c" || until.EventCategory != "c" {
		t.Fatalf("wrong repeated/final missing roles: repeated=%+v until=%+v", repeated, until)
	}
	data, err := json.Marshal(parsed)
	if err != nil {
		t.Fatal(err)
	}
	var parsedRound ParseResult
	if err := json.Unmarshal(data, &parsedRound); err != nil || parsedRound.Sequence == nil || len(parsedRound.Sequence.Steps) != 3 || !parsedRound.Sequence.Steps[2].Missing || parsedRound.Sequence.Steps[2].Runs != 1 || parsedRound.Sequence.Until == nil || !parsedRound.Sequence.Until.Missing || parsedRound.Sequence.Until.Runs != 1 {
		t.Fatalf("JSON lost repeated/final missing roles: %s (%v)", data, err)
	}

	semantic := AnalyzeQuery(missingUntilRunsQuery)
	if len(semantic.Errors) != 0 || semantic.Sequence == nil || len(semantic.Sequence.Steps) != 3 || semantic.Sequence.Until == nil {
		t.Fatalf("semantic = %+v", semantic)
	}
	if got := semantic.Sequence.Steps[2]; !got.Missing || got.Runs != 1 {
		t.Fatalf("semantic repeated missing step = %+v", got)
	}
	if got := semantic.Sequence.Until; !got.Missing || got.Runs != 1 {
		t.Fatalf("semantic final missing step = %+v", got)
	}
	if len(semantic.Conditions) != 4 {
		t.Fatalf("condition copies were flattened or duplicated incorrectly: %+v", semantic.Conditions)
	}
	seenRepeated, seenFinal := false, false
	for _, condition := range semantic.Conditions {
		if condition.Field == "c.id" && condition.SequenceStep == 2 {
			seenRepeated = true
			if !condition.FromMissing || condition.FromUntil {
				t.Fatalf("repeated missing condition roles: %+v", condition)
			}
		}
		if condition.Field == "c.id" && condition.SequenceStep == 3 {
			seenFinal = true
			if condition.FromMissing || !condition.FromUntil {
				t.Fatalf("final missing condition roles: %+v", condition)
			}
		}
	}
	if !seenRepeated || !seenFinal {
		t.Fatalf("missing condition copies absent: repeated=%t final=%t", seenRepeated, seenFinal)
	}
	data, err = json.Marshal(semantic)
	if err != nil {
		t.Fatal(err)
	}
	var semanticRound SemanticQuery
	if err := json.Unmarshal(data, &semanticRound); err != nil || semanticRound.Sequence == nil || len(semanticRound.Sequence.Steps) != 3 || !semanticRound.Sequence.Steps[2].Missing || semanticRound.Sequence.Steps[2].Runs != 1 || semanticRound.Sequence.Until == nil || !semanticRound.Sequence.Until.Missing || semanticRound.Sequence.Until.Runs != 1 {
		t.Fatalf("semantic JSON lost missing roles: %s (%v)", data, err)
	}
}

func TestMissingUntilRunsKeepSequenceGuards(t *testing.T) {
	for _, query := range []string{
		`sequence [a where true] [b where true] until ![c where true] with runs=2`,   // repeated missing copy requires maxspan
		`sequence with maxspan=1m ![a where true] until ![c where true] with runs=2`, // no positive event
		`sequence with maxspan=1m [a where true] [b where true] until ![c where true] with runs=0`,
		`sequence with maxspan=1m [a where true] [b where true] until ![c where true] with runs=101`,
		`sequence with maxspan=1m [a where true] ![b where true] with runs=100 [c where true] with runs=100 until ![d where true] with runs=100`, // expanded cap
	} {
		p, s := ExtractConditions(query), AnalyzeQuery(query)
		if len(p.Errors) == 0 || len(s.Errors) == 0 {
			t.Errorf("invalid sequence accepted: %s", query)
		}
	}

	regular := `sequence [a where true] [b where true] until [c where true] with runs=2`
	p := ExtractConditions(regular)
	if len(p.Errors) != 0 || p.Sequence == nil || len(p.Sequence.Steps) != 3 || p.Sequence.Steps[2].Missing || p.Sequence.Steps[2].Runs != 1 || p.Sequence.Until == nil || p.Sequence.Until.Missing || p.Sequence.Until.Runs != 1 {
		t.Fatalf("regular until normalization changed: %+v", p)
	}
	onePositive := `sequence with maxspan=1m [a where true] until ![b where true] with runs=2`
	p = ExtractConditions(onePositive)
	if len(p.Errors) != 0 || p.Sequence == nil || len(p.Sequence.Steps) != 2 || p.Sequence.Steps[1].Runs != 1 || !p.Sequence.Steps[1].Missing || p.Sequence.Until == nil || !p.Sequence.Until.Missing {
		t.Fatalf("one positive plus repeated missing until should form two steps: %+v", p)
	}

	missingWithoutRuns := `sequence with maxspan=1m [a where true] [b where true] until ![c where true]`
	p = ExtractConditions(missingWithoutRuns)
	if len(p.Errors) != 0 || p.Sequence == nil || len(p.Sequence.Steps) != 2 || p.Sequence.Until == nil || !p.Sequence.Until.Missing || p.Sequence.Until.Runs != 0 {
		t.Fatalf("missing until without runs changed: %+v", p)
	}

	// A single final missing occurrence is excluded from maxspan validation,
	// matching Elastic's builder, which checks only terms before the final UNTIL.
	singleUntil := `sequence [a where true] [b where true] until ![c where true]`
	if p := ExtractConditions(singleUntil); len(p.Errors) != 0 || p.Sequence == nil || p.Sequence.Until == nil || !p.Sequence.Until.Missing {
		t.Fatalf("single missing until compatibility changed: %+v", p.Errors)
	}

	if _, err := Parse(`join [a where true] [b where true] until ![c where true] with runs=2`); err == nil || !strings.Contains(err.Error(), "only supported in sequence") {
		t.Fatalf("join control error = %v", err)
	}
}

func TestMissingUntilRunsSharedBudgetAndCancellation(t *testing.T) {
	for _, api := range []string{"extract", "analyze"} {
		exact := newParseBudget(context.Background())
		exact.conditions = 8 // four flat conditions plus four owned subquery copies
		var errs []string
		if api == "extract" {
			r := extractWithBudget(missingUntilRunsQuery, exact)
			errs = r.Errors
			if len(r.Errors) != 0 || r.Sequence == nil || len(r.Sequence.Steps) != 3 || exact.conditions != 0 {
				t.Fatalf("%s exact condition budget: %+v remaining=%d", api, r, exact.conditions)
			}
		} else {
			r := analyzeWithBudget(missingUntilRunsQuery, exact)
			errs = r.Errors
			if len(r.Errors) != 0 || r.Sequence == nil || len(r.Sequence.Steps) != 3 || exact.conditions != 0 {
				t.Fatalf("%s exact condition budget: %+v remaining=%d", api, r, exact.conditions)
			}
		}
		if len(errs) != 0 {
			t.Fatalf("%s exact budget errors: %v", api, errs)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p, s := ExtractConditionsContext(ctx, missingUntilRunsQuery), AnalyzeQueryContext(ctx, missingUntilRunsQuery)
	if len(p.Errors) != 1 || len(s.Errors) != 1 || !strings.Contains(p.Errors[0], context.Canceled.Error()) || !strings.Contains(s.Errors[0], context.Canceled.Error()) || len(p.Conditions)+len(s.Conditions) != 0 || p.Sequence != nil || s.Sequence != nil || p.Expression != nil || s.Expression != nil {
		t.Fatalf("cancellation exposed partial repeated-until output: %+v / %+v", p, s)
	}
}
