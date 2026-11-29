package eql

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestBodyValueFieldRolesPublic(t *testing.T) {
	for _, tc := range []struct {
		query, field string
		usage        FieldUsage
		provenance   FieldProvenance
	}{
		{`process where concat(process.name,process.executable) like "cmd*"`, "process.executable", FieldUsage{Steps: []int{0}}, ProvenanceMain},
		{`process where concat(process.name,process.executable) in ("cmd.exe")`, "process.executable", FieldUsage{Steps: []int{0}}, ProvenanceMain},
		{`process where not (concat(process.name,process.executable) like "cmd*")`, "process.executable", FieldUsage{Steps: []int{0}}, ProvenanceMain},
		{`process where process.name=="x" or concat(process.name,process.executable) like "cmd*"`, "process.executable", FieldUsage{Steps: []int{0}}, ProvenanceMain},
		{`process where concat(process.name,process.executable) like "cmd*" | filter tail=="x"`, "tail", FieldUsage{InPipes: true}, ProvenanceMain},
		{`process where concat(process.name,process.executable) like "cmd*" | filter process.executable=="x"`, "process.executable", FieldUsage{Steps: []int{0}, InPipes: true}, ProvenanceMain},
		{`process where process.name like "cmd*"`, "process.name", FieldUsage{Steps: []int{0}}, ProvenanceMain},
		{`process where stringContains(process.name,process.executable)`, "process.executable", FieldUsage{Steps: []int{0}}, ProvenanceMain},
		{`process where concat(process.name,"process.executable") like "cmd*"`, "process.executable", FieldUsage{}, ProvenanceUnknown},
		{`process where concat(process.name,process.executable) like "cmd*"`, "Process.executable", FieldUsage{}, ProvenanceUnknown},
	} {
		t.Run(tc.query+"/"+tc.field, func(t *testing.T) {
			for _, v := range []any{ExtractConditions(tc.query), ExtractConditionsContext(context.Background(), tc.query), AnalyzeQuery(tc.query), AnalyzeQueryContext(context.Background(), tc.query)} {
				data, err := json.Marshal(v)
				if err != nil {
					t.Fatal(err)
				}
				var restored ParseResult
				if err = json.Unmarshal(data, &restored); err != nil {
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

func TestBodyFieldInventoryBeforePipesAndLocals(t *testing.T) {
	q := `process where arraySearch(items,item,item.user==outside) and concat(?process.name,process.executable) like "x*" | filter extra=="x" | sort sortfield`
	for _, v := range []any{ExtractConditions(q), ExtractConditionsContext(context.Background(), q), AnalyzeQuery(q), AnalyzeQueryContext(context.Background(), q)} {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		var r ParseResult
		if err = json.Unmarshal(data, &r); err != nil {
			t.Fatal(err)
		}
		requireNoErrors(t, &r)
		want := []string{"items", "outside", "process.name", "process.executable"}
		if !reflect.DeepEqual(r.BodyFields, want) || !reflect.DeepEqual(r.Fields, append(append([]string{}, want...), "extra", "sortfield")) {
			t.Fatalf("scope inventory body%v all%v", r.BodyFields, r.Fields)
		}
		if len(ClassifyFieldUsage(&r, "extra").Steps) > 0 || len(ClassifyFieldUsage(&r, "sortfield").Steps) > 0 || len(ClassifyFieldUsage(&r, "item.user").Steps) > 0 {
			t.Fatal("pipe/local reference acquired body role")
		}
	}
	r := ExtractConditions(`process where true | filter concat(process.name,process.executable) like "x*"`)
	requireNoErrors(t, r)
	if len(r.BodyFields) > 0 || !ClassifyFieldUsage(r, "process.executable").InPipes {
		t.Fatalf("live pipe role changed: %+v", r)
	}
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var restored ParseResult
	if err = json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	// Preserve the established policy: bare JSON Pipes alone do not prove roles.
	if got := ClassifyFieldUsage(&restored, "process.executable"); !reflect.DeepEqual(got, FieldUsage{}) {
		t.Fatalf("JSON pipe inventory became body evidence: %+v", got)
	}
}

func TestBodyFieldLegacyAndMalformedMetadata(t *testing.T) {
	q := `process where concat(process.name,process.executable) like "x*"`
	r := ExtractConditions(q)
	requireNoErrors(t, r)
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var object map[string]json.RawMessage
	if err = json.Unmarshal(data, &object); err != nil {
		t.Fatal(err)
	}
	delete(object, "body_fields")
	legacy, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	var restored ParseResult
	if err = json.Unmarshal(legacy, &restored); err != nil {
		t.Fatal(err)
	}
	if got := ClassifyFieldUsage(&restored, "process.executable"); !reflect.DeepEqual(got, FieldUsage{}) || ClassifyFieldProvenance(&restored, "process.executable") != ProvenanceUnknown {
		t.Fatalf("legacy global Fields used as body proof: %+v", got)
	}
	// Existing flat-condition fallback remains available without the new metadata.
	restored.Conditions = []Condition{{Field: "process.executable"}}
	if got := ClassifyFieldUsage(&restored, "process.executable"); !reflect.DeepEqual(got.Steps, []int{0}) {
		t.Fatal(got)
	}
	for _, bad := range []*ParseResult{
		{BodyFields: []string{"x"}, Sequence: &SequenceInfo{}},
		{BodyFields: []string{"x"}, JoinKeys: []string{"key"}},
		{BodyFields: []string{"x"}, Errors: []string{"bad query"}},
		{BodyFields: []string{"x"}, Conditions: []Condition{{SequenceStep: 1}}},
		{BodyFields: []string{"x"}, Conditions: []Condition{{FromUntil: true}}},
		{BodyFields: []string{"x"}, Conditions: []Condition{{FromMissing: true}}},
		{BodyFields: []string{"x"}, Conditions: []Condition{{PipeStage: -1}}},
		{BodyFields: []string{"x"}, Conditions: []Condition{{PipeStage: 1}}},
	} {
		if got := ClassifyFieldUsage(bad, "x"); !reflect.DeepEqual(got, FieldUsage{}) || ClassifyFieldProvenance(bad, "x") != ProvenanceUnknown {
			t.Fatalf("contradictory body scope: %+v", got)
		}
	}
	cycle := &ConditionExpression{Operator: BooleanAnd}
	cycle.Children = []*ConditionExpression{cycle}
	valid := &ParseResult{BodyFields: []string{"x"}, Expression: cycle, Pipes: []PipeInfo{{Name: "filter"}}, Conditions: []Condition{{Field: "other", PipeStage: 1}}}
	if got := ClassifyFieldUsage(valid, "x"); !reflect.DeepEqual(got.Steps, []int{0}) || ClassifyFieldProvenance(valid, "x") != ProvenanceMain {
		t.Fatalf("metadata required recursive predicate traversal: %+v", got)
	}
}

func TestBodyFieldOwnershipAndCorrelationCompatibility(t *testing.T) {
	r := ExtractConditions(`process where concat(first,second) like "x*" | filter tail=="x"`)
	requireNoErrors(t, r)
	s := semanticFromExtraction(r)
	if !reflect.DeepEqual(s.BodyFields, []string{"first", "second"}) || len(r.Conditions) != 1 || r.Conditions[0].PipeStage != 1 || r.Expression.Children[0].Operator != BooleanValue {
		t.Fatalf("lost complete expression/projection: %+v", r)
	}
	before, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	_ = ClassifyFieldUsage(r, "second")
	_ = ClassifyFieldProvenance(r, "second")
	after, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("helpers mutated result")
	}
	r.BodyFields[0] = "changed"
	if r.Fields[0] != "first" || s.BodyFields[0] != "first" {
		t.Fatal("body inventory aliases global or semantic inventory")
	}
	s.BodyFields[1] = "changed"
	if r.BodyFields[1] != "second" {
		t.Fatal("semantic inventory aliases extraction")
	}
	seq := ExtractConditions(`sequence [process where concat(first,second) like "x*"] [file where true]`)
	requireNoErrors(t, seq)
	if len(seq.BodyFields) > 0 || !reflect.DeepEqual(seq.Sequence.Steps[0].Subquery.BodyFields, []string{"first", "second"}) || !reflect.DeepEqual(ClassifyFieldUsage(seq, "second").Steps, []int{0}) {
		t.Fatalf("correlation scope changed: %+v", seq)
	}
}

func TestBodyFieldSharedBoundsAndResourceFailures(t *testing.T) {
	for _, r := range []*ParseResult{
		{BodyFields: make([]string, 4097), Conditions: []Condition{{Field: "x"}}},
		{BodyFields: []string{"x", strings.Repeat("y", 128<<10)}, Conditions: []Condition{{Field: "x"}}},
		{BodyFields: []string{"x"}, Conditions: make([]Condition, 4097)},
	} {
		if got := ClassifyFieldUsage(r, "x"); !reflect.DeepEqual(got, FieldUsage{}) || ClassifyFieldProvenance(r, "x") != ProvenanceUnknown {
			t.Fatalf("metadata limit leaked positive roles: %+v", got)
		}
	}
	r := &ParseResult{BodyFields: make([]string, 2048), Conditions: make([]Condition, 2048)}
	r.BodyFields[0] = "x"
	for i := range r.Conditions {
		r.Conditions[i].CoFields = []string{"x"}
	}
	if got := ClassifyFieldUsage(r, "x"); !reflect.DeepEqual(got, FieldUsage{}) || ClassifyFieldProvenance(r, "x") != ProvenanceUnknown {
		t.Fatalf("body and condition inventories got separate budgets: %+v", got)
	}
	q := `process where concat(first,second) like "x*" | filter tail=="x"`
	for _, semantic := range []bool{false, true} {
		full := newParseBudget(context.Background())
		if semantic {
			s := analyzeWithBudget(q, full)
			if len(s.Errors) > 0 {
				t.Fatal(s.Errors)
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
				s := analyzeWithBudget(q, b)
				if len(s.Errors) == 0 || len(s.BodyFields) > 0 || len(s.Conditions) > 0 || s.Expression != nil {
					t.Fatalf("semantic partial output after %s: %+v", resource, s)
				}
			} else {
				r := extractWithBudget(q, b)
				if len(r.Errors) == 0 || len(r.BodyFields) > 0 || len(r.Conditions) > 0 || r.Expression != nil {
					t.Fatalf("partial output after %s: %+v", resource, r)
				}
			}
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if r := ExtractConditionsContext(ctx, q); len(r.Errors) == 0 || len(r.BodyFields) > 0 || len(r.Conditions) > 0 {
		t.Fatal(r)
	}
	if s := AnalyzeQueryContext(ctx, q); len(s.Errors) == 0 || len(s.BodyFields) > 0 || len(s.Conditions) > 0 {
		t.Fatal(s)
	}
}

func TestBodyFieldCallbackScopeSnapshots(t *testing.T) {
	for _, tc := range []struct {
		q    string
		want []string
	}{
		{`process where arrayCount(items,item,item.user==outside) in (1)`, []string{"items", "outside"}},
		{`process where arraySearch(item,item,item.user=="x")`, []string{"item"}},
		{`process where arraySearch(items,item,item.user==Item.user)`, []string{"items", "Item.user"}},
		{`process where arraySearch(items,item,arraySearch(item.children,child,child.user==outside))`, []string{"items", "outside"}},
		{"process where arraySearch(items,item,item.user==`item.user`)", []string{"items", "item.user"}},
	} {
		for _, v := range []any{ExtractConditions(tc.q), ExtractConditionsContext(context.Background(), tc.q), AnalyzeQuery(tc.q), AnalyzeQueryContext(context.Background(), tc.q)} {
			data, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			var r ParseResult
			if err = json.Unmarshal(data, &r); err != nil {
				t.Fatal(err)
			}
			requireNoErrors(t, &r)
			if !reflect.DeepEqual(r.BodyFields, tc.want) {
				t.Errorf("%s body%v want%v", tc.q, r.BodyFields, tc.want)
			}
			for _, f := range tc.want {
				if got := ClassifyFieldUsage(&r, f); !reflect.DeepEqual(got.Steps, []int{0}) {
					t.Fatalf("free body field lost %s %+v", f, got)
				}
			}
		}
	}
}
