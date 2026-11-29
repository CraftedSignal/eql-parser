package eql

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// Elastic documents functions in event filters and same-value correlation keys:
// https://www.elastic.co/docs/reference/query-languages/eql/eql-syntax#eql-sequences
func TestCorrelationValueFieldRolesPublic(t *testing.T) {
	for _, tc := range []struct {
		query, field string
		usage        FieldUsage
		provenance   FieldProvenance
	}{
		{`sequence by user.name [process where concat(process.name,process.executable) like "cmd*"] [file where file.path=="x"]`, "process.executable", FieldUsage{Steps: []int{0}}, ProvenanceMain},
		{`sequence [process where true] [file where concat(file.name,file.extension) in ("x")]`, "file.extension", FieldUsage{Steps: []int{1}}, ProvenanceJoined},
		{`sequence [process where true] [file where true] until [process where not (concat(process.name,process.executable) like "cmd*")]`, "process.executable", FieldUsage{InUntil: true}, ProvenanceJoined},
		{`sequence by user.name [process where concat(user.name,"suffix") like "cmd*"] [file where true]`, "user.name", FieldUsage{IsJoinKey: true, Steps: []int{0}}, ProvenanceAmbiguous},
		{`sequence by user.name [process where concat(process.name,"suffix") like "cmd*"] [file where true]`, "user.name", FieldUsage{IsJoinKey: true}, ProvenanceJoinKey},
		{`join [process where concat(process.name,process.executable) like "cmd*"] [file where true]`, "process.executable", FieldUsage{Steps: []int{0}}, ProvenanceMain},
		{`sample by user.name [process where true] [file where concat(file.name,file.extension) like "x*"]`, "file.extension", FieldUsage{Steps: []int{1}}, ProvenanceJoined},
		{`sequence with maxspan=5s [process where true] ![file where concat(file.name,file.extension) like "x*"] [process where true]`, "file.extension", FieldUsage{Steps: []int{1}}, ProvenanceJoined},
		{`sequence [process where concat(process.name,process.executable) like "x*"] [file where concat(process.name,process.executable) like "x*"]`, "process.executable", FieldUsage{Steps: []int{0, 1}}, ProvenanceAmbiguous},
		{`sequence [process where concat(process.name,process.executable) like "x*"] [file where process.executable=="x"] until [process where concat(process.name,process.executable) like "x*"]`, "process.executable", FieldUsage{Steps: []int{0, 1}, InUntil: true}, ProvenanceAmbiguous},
		{`sequence [process where true] [file where concat(file.name,file.extension) like "x*"] | filter file.extension=="x"`, "file.extension", FieldUsage{Steps: []int{1}, InPipes: true}, ProvenanceAmbiguous},
		{`sequence [process where concat(substring(?process.name,0,2),process.executable,process.executable) like "x*"] [file where true]`, "process.executable", FieldUsage{Steps: []int{0}}, ProvenanceMain},
		{"sequence [process where concat(?`process.name`,`process`.`executable`) like \"x*\"] [file where true]", "process.executable", FieldUsage{Steps: []int{0}}, ProvenanceMain},
		{`sequence [process where true] [file where true] until [process where concat(process.name,"suffix") like "x*"]`, "suffix", FieldUsage{}, ProvenanceUnknown},

		{`sequence with maxspan=5s [process where true] ![file where file.name=="x" or concat(file.name,file.extension) like "x*"] [process where true]`, "file.extension", FieldUsage{Steps: []int{1}}, ProvenanceJoined},
		{`sequence [process where true] [file where true] until [process where process.name=="x" and concat(process.name,process.executable) like "x*"] with runs=3`, "process.executable", FieldUsage{Steps: []int{2}, InUntil: true}, ProvenanceJoined},
		{`sequence [process where (process.name=="x" and not (concat(process.name,process.executable) like "x*")) or concat(process.name,process.executable) in ("y")] [file where true]`, "process.executable", FieldUsage{Steps: []int{0}}, ProvenanceMain},
		{`sequence [process where child of [process where process.name=="x"] and concat(process.name,process.executable) like "x*"] [file where true]`, "process.executable", FieldUsage{Steps: []int{0}}, ProvenanceMain},
		{`sequence [process where concat(process.name,"process.executable") like "x*"] [file where true]`, "process.executable", FieldUsage{}, ProvenanceUnknown},
		{`sequence [process where concat(process.name,process.executable) like "x*"] [file where true]`, "Process.executable", FieldUsage{}, ProvenanceUnknown},
	} {
		t.Run(tc.query+"/"+tc.field, func(t *testing.T) {
			for _, v := range []any{ExtractConditions(tc.query), ExtractConditionsContext(context.Background(), tc.query), AnalyzeQuery(tc.query), AnalyzeQueryContext(context.Background(), tc.query)} {
				// Both public models have the same scope inventory JSON shape. Restoring
				// that shape also verifies the helpers do not depend on private AST caches.
				b, err := json.Marshal(v)
				if err != nil {
					t.Fatal(err)
				}
				var restored ParseResult
				if err = json.Unmarshal(b, &restored); err != nil {
					t.Fatal(err)
				}
				if len(restored.Errors) > 0 {
					t.Fatal(restored.Errors)
				}
				currents := []*ParseResult{&restored}
				if r, ok := v.(*ParseResult); ok {
					currents = append(currents, r)
				}
				for _, r := range currents {
					if got := ClassifyFieldUsage(r, tc.field); !reflect.DeepEqual(got, tc.usage) {
						t.Errorf("usage%+v want%+v", got, tc.usage)
					}
					if got := ClassifyFieldProvenance(r, tc.field); got != tc.provenance {
						t.Errorf("provenance%s want%s", got, tc.provenance)
					}
				}
			}
		})
	}
}

func TestCorrelationFieldInventoryScopeAndNoProjection(t *testing.T) {
	q := `sequence by user.name [process where concat(process.name,process.executable) like "x*"] by process.pid [file where concat(file.name,file.extension) in ("x")] by file.pid until [process where concat(process.name,"suffix") like "x*"] by process.pid | filter process.parent.name=="x"`
	r := ExtractConditions(q)
	requireNoErrors(t, r)
	if !reflect.DeepEqual(r.Sequence.Steps[0].Subquery.Fields, []string{"process.name", "process.executable"}) || !reflect.DeepEqual(r.Sequence.Steps[1].Subquery.Fields, []string{"file.name", "file.extension"}) || !reflect.DeepEqual(r.Sequence.Until.Subquery.Fields, []string{"process.name"}) {
		t.Fatalf("term inventory contains surrounding keys or pipes: %+v", r.Sequence)
	}
	if len(r.Conditions) != 1 || r.Conditions[0].PipeStage != 1 || r.Sequence.Steps[0].Subquery.Expression.Operator != BooleanValue || r.Sequence.Steps[1].Subquery.Expression.Operator != BooleanValue {
		t.Fatalf("fabricated flat projections: %+v", r)
	}
	for _, f := range []string{"user.name", "process.pid", "file.pid"} {
		if got := ClassifyFieldUsage(r, f); !got.IsJoinKey || len(got.Steps) > 0 || got.InPipes || got.InUntil {
			t.Fatalf("key gained event role: %s %+v", f, got)
		}
	}
	if got := ClassifyFieldUsage(r, "process.parent.name"); !got.InPipes || len(got.Steps) > 0 || got.InUntil {
		t.Fatal(got)
	}
}

func TestCorrelationFieldRolesManualGraphsAndBounds(t *testing.T) {
	sub := &ParseResult{Fields: []string{"x"}, Conditions: []Condition{{Field: "x", Lineage: "child"}}}
	cycle := &ConditionExpression{Operator: BooleanAnd}
	cycle.Children = []*ConditionExpression{cycle}
	sub.Expression = cycle
	r := &ParseResult{Sequence: &SequenceInfo{Steps: []SequenceStepInfo{{Subquery: sub}, {Subquery: sub}}, Until: &SequenceStepInfo{Subquery: sub}}}
	want := FieldUsage{Steps: []int{0, 1}, InUntil: true}
	if got := ClassifyFieldUsage(r, "x"); !reflect.DeepEqual(got, want) || ClassifyFieldProvenance(r, "x") != ProvenanceAmbiguous {
		t.Fatalf("shared scope occurrences: %+v", got)
	}
	// Nested correlation/pipe/error results are not self-contained event filters.
	for _, invalid := range []*ParseResult{{Fields: []string{"x"}, Sequence: r.Sequence}, {Fields: []string{"x"}, Pipes: []PipeInfo{{Name: "filter"}}}, {Fields: []string{"x"}, Errors: []string{"bad event filter"}},
		{Fields: []string{"x"}, JoinKeys: []string{"key"}},
		{Fields: []string{"x"}, Conditions: []Condition{{PipeStage: 1}}},
		{Fields: []string{"x"}, Conditions: []Condition{{SequenceStep: 1}}},
		{Fields: []string{"x"}, Conditions: []Condition{{FromUntil: true}}},
		{Fields: []string{"x"}, Conditions: []Condition{{FromMissing: true}}}} {
		r.Sequence = &SequenceInfo{Steps: []SequenceStepInfo{{Subquery: invalid}}}
		if got := ClassifyFieldUsage(r, "x"); !reflect.DeepEqual(got, FieldUsage{}) || ClassifyFieldProvenance(r, "x") != ProvenanceUnknown {
			t.Fatalf("invalid event scope: %+v", got)
		}
	}
	for _, large := range []*SequenceInfo{{Steps: make([]SequenceStepInfo, 4097)}, {Steps: []SequenceStepInfo{{Subquery: &ParseResult{Fields: make([]string, 4097)}}}},
		{Steps: []SequenceStepInfo{{Subquery: &ParseResult{Conditions: make([]Condition, 4097), Fields: []string{"x"}}}}}, {Until: &SequenceStepInfo{Subquery: &ParseResult{Fields: []string{strings.Repeat("x", 128<<10)}}}}} {
		r = &ParseResult{JoinKeys: []string{"x"}, Sequence: large}
		if got := ClassifyFieldUsage(r, "x"); !reflect.DeepEqual(got, FieldUsage{}) || ClassifyFieldProvenance(r, "x") != ProvenanceUnknown {
			t.Fatalf("budget emitted partial confidence: %+v", got)
		}
	}

	nested := &ParseResult{Fields: []string{"x"}, Conditions: make([]Condition, 1024)}
	r = &ParseResult{JoinKeys: []string{"x"}, Sequence: &SequenceInfo{Steps: []SequenceStepInfo{{Subquery: nested}, {Subquery: nested}, {Subquery: nested}, {Subquery: nested}}}}
	if got := ClassifyFieldUsage(r, "x"); !reflect.DeepEqual(got, FieldUsage{}) || ClassifyFieldProvenance(r, "x") != ProvenanceUnknown {
		t.Fatalf("nested condition inventories bypassed total budget: %+v", got)
	}
	r = &ParseResult{JoinKeys: []string{"x"}, Conditions: make([]Condition, 1024), Sequence: &SequenceInfo{Steps: make([]SequenceStepInfo, 1024)}}
	for i := range r.Sequence.Steps {
		r.Sequence.Steps[i].Subquery = &ParseResult{Fields: []string{"a", "b"}}
	}
	if got := ClassifyFieldUsage(r, "x"); !reflect.DeepEqual(got, FieldUsage{}) || ClassifyFieldProvenance(r, "x") != ProvenanceUnknown {
		t.Fatalf("independent inventories bypassed total budget: %+v", got)
	}
}

func TestCorrelationFieldRolesResourceFailures(t *testing.T) {
	q := `sequence [process where concat(process.name,process.executable) like "x*"] [file where true]`
	for _, semantic := range []bool{false, true} {
		full := newParseBudget(context.Background())
		if semantic {
			r := analyzeWithBudget(q, full)
			if len(r.Errors) > 0 {
				t.Fatal(r.Errors)
			}
		} else {
			requireNoErrors(t, extractWithBudget(q, full))
		}
		for _, resource := range []string{"work", "output"} {
			b := newParseBudget(context.Background())
			if resource == "work" {
				b.work = maxParseWork - full.work - 1
			} else {
				b.output = MaxOutputBytes - full.output - 1
			}
			if semantic {
				r := analyzeWithBudget(q, b)
				if len(r.Errors) == 0 || r.Sequence != nil || len(r.Conditions) > 0 {
					t.Fatalf("semantic partial after failure: %+v", r)
				}
			} else {
				r := extractWithBudget(q, b)
				if len(r.Errors) == 0 || r.Sequence != nil || len(r.Conditions) > 0 || ClassifyFieldProvenance(r, "process.executable") != ProvenanceUnknown {
					t.Fatalf("partial after failure: %+v", r)
				}
			}
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if r := ExtractConditionsContext(ctx, q); len(r.Errors) == 0 || r.Sequence != nil || len(r.Conditions) > 0 {
		t.Fatal(r)
	}
	if r := AnalyzeQueryContext(ctx, q); len(r.Errors) == 0 || r.Sequence != nil || len(r.Conditions) > 0 {
		t.Fatal(r)
	}
}
