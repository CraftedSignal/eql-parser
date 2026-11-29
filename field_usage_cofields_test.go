package eql

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

func TestFieldUsageCoFieldsPublic(t *testing.T) {
	q := `sequence [process where concat(process.name," ",process.arg_count)=="x"] [file where file.name=="x"] until [process where concat(process.name,process.executable)=="x"]`
	r := ExtractConditions(q)
	requireNoErrors(t, r)
	for _, current := range []*ParseResult{ExtractConditionsContext(context.Background(), q), semanticUsageResult(AnalyzeQuery(q)), semanticUsageResult(AnalyzeQueryContext(context.Background(), q))} {
		if len(current.Errors) > 0 {
			t.Fatal(current.Errors)
		}
		if got := ClassifyFieldUsage(current, "process.arg_count"); !reflect.DeepEqual(got.Steps, []int{0}) {
			t.Errorf("API secondary step: %+v", got)
		}
		if got := ClassifyFieldUsage(current, "process.executable"); !got.InUntil {
			t.Errorf("API secondary until: %+v", got)
		}
		b, err := json.Marshal(current)
		if err != nil {
			t.Fatal(err)
		}
		var restored ParseResult
		if err = json.Unmarshal(b, &restored); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(ClassifyFieldUsage(&restored, "process.arg_count").Steps, []int{0}) {
			t.Error("API JSON secondary step")
		}
	}
	for _, roundtrip := range []bool{false, true} {
		current := r
		if roundtrip {
			b, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			current = new(ParseResult)
			if err = json.Unmarshal(b, current); err != nil {
				t.Fatal(err)
			}
		}
		if got := ClassifyFieldUsage(current, "process.arg_count"); !reflect.DeepEqual(got.Steps, []int{0}) {
			t.Errorf("roundtrip=%v: secondary step: %+v", roundtrip, got)
		}
		if got := ClassifyFieldUsage(current, "process.executable"); !got.InUntil {
			t.Errorf("roundtrip=%v: secondary until: %+v", roundtrip, got)
		}
		if got := ClassifyFieldUsage(current, "Process.arg_count"); len(got.Steps) != 0 {
			t.Errorf("case mismatch: %+v", got)
		}
	}
}

func TestFieldUsageCoFieldsRoles(t *testing.T) {
	r := &ParseResult{JoinKeys: []string{"x"}, Conditions: []Condition{
		{Field: "a", CoFields: []string{"x", "x"}, SequenceStep: 2},
		{Field: "x", SequenceStep: 2},
		{CoFields: []string{"x"}, FromUntil: true},
		{CoFields: []string{"x"}, FromUntil: true, PipeStage: 1},
	}}
	want := FieldUsage{IsJoinKey: true, Steps: []int{2}, InPipes: true, InUntil: true}
	if got := ClassifyFieldUsage(r, "x"); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v want %+v", got, want)
	}
}

func TestFieldUsageDefensiveMetadata(t *testing.T) {
	if got := ClassifyFieldUsage(nil, "x"); !reflect.DeepEqual(got, FieldUsage{}) {
		t.Fatal(got)
	}
	if got := ClassifyFieldUsage(&ParseResult{Conditions: []Condition{{}}}, ""); !reflect.DeepEqual(got, FieldUsage{}) {
		t.Fatal(got)
	}
	for _, r := range []*ParseResult{
		{JoinKeys: []string{"x"}, Conditions: make([]Condition, 4097)},
		{JoinKeys: []string{"x"}, Conditions: []Condition{{CoFields: make([]string, 4097)}}},
		{JoinKeys: []string{"x"}, Conditions: []Condition{{CoFields: []string{string(make([]byte, 128<<10))}}}},
	} {
		if got := ClassifyFieldUsage(r, "x"); !reflect.DeepEqual(got, FieldUsage{}) {
			t.Errorf("partial confidence: %+v", got)
		}
	}
}

func semanticUsageResult(s *SemanticQuery) *ParseResult {
	return &ParseResult{Conditions: s.Conditions, JoinKeys: s.JoinKeys, Pipes: s.Pipes, Errors: s.Errors}
}

func TestFieldUsageCoFieldsNegationAndScalarGraphs(t *testing.T) {
	r := ExtractConditions(`process where not (concat(process.name,process.executable)=="x")`)
	requireNoErrors(t, r)
	if got := ClassifyFieldUsage(r, "process.executable"); !reflect.DeepEqual(got.Steps, []int{0}) {
		t.Fatal(got)
	}
	// Usage consumes authoritative flat field metadata, never recursive predicates.
	cycle := &ConditionExpression{}
	cycle.Children = []*ConditionExpression{cycle}
	r.Expression = cycle
	if got := ClassifyFieldUsage(r, "process.executable"); !reflect.DeepEqual(got.Steps, []int{0}) {
		t.Fatal(got)
	}
	if got := ClassifyFieldUsage(r, "process.exec"); !reflect.DeepEqual(got, FieldUsage{}) {
		t.Fatal(got)
	}
}

func TestFieldUsageLegacyAndGlobalBounds(t *testing.T) {
	cycle := &Operand{Kind: OperandList}
	cycle.Items = make([]Operand, 1)
	cycle.Items[0].Items = cycle.Items
	r := &ParseResult{Conditions: []Condition{{Field: "primary", Value: "secondary", ValueIsField: true, RHS: cycle}}}
	if got := ClassifyFieldUsage(r, "secondary"); !reflect.DeepEqual(got.Steps, []int{0}) {
		t.Fatal(got)
	}
	// Individually short slices share one item limit; an early key cannot leak
	// positive confidence when later metadata exhausts the global budget.
	r = &ParseResult{JoinKeys: []string{"x"}, Conditions: make([]Condition, 2048)}
	for i := range r.Conditions {
		r.Conditions[i].CoFields = []string{"a"}
	}
	if got := ClassifyFieldUsage(r, "x"); !reflect.DeepEqual(got, FieldUsage{}) {
		t.Fatal(got)
	}
}
