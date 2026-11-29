package eql

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// Elastic's eventFilter treats ANY as unrestricted, but STRING "any" as a
// literal equality against the configured event-category field.
func TestEventCategoryAnyPreserved(t *testing.T) {
	for _, api := range []struct {
		name    string
		extract func(string) *ParseResult
	}{
		{"extract", ExtractConditions}, {"context", func(q string) *ParseResult { return ExtractConditionsContext(context.Background(), q) }},
	} {
		t.Run(api.name, func(t *testing.T) {
			for _, suffix := range []string{"true", "x == 1 or x == 2"} {
				for _, any := range []bool{false, true} {
					category := `"any"`
					if any {
						category = "any"
					}
					r := api.extract(category + " where " + suffix)
					if len(r.Errors) > 0 || r.EventCategoryAny != any {
						t.Fatalf("%s: %+v", category, r)
					}
					if len(r.EventCategories) != 1 || r.EventCategories[0] != "any" {
						t.Fatalf("legacy categories: %v", r.EventCategories)
					}
					for _, c := range r.Conditions {
						if c.EventCategoryAny != any {
							t.Fatalf("condition: %+v", c)
						}
					}
					b, err := json.Marshal(r)
					if err != nil {
						t.Fatal(err)
					}
					if strings.Contains(string(b), `"event_category_any":true`) != any {
						t.Fatalf("JSON flag: %s", b)
					}
				}
			}
		})
	}
	for _, analyze := range []func(string) *SemanticQuery{AnalyzeQuery, func(q string) *SemanticQuery { return AnalyzeQueryContext(context.Background(), q) }} {
		r := analyze(`sequence [any where x == 1] ["any" where x == 1] until [any where true]`)
		if len(r.Errors) > 0 || r.EventCategoryAny || r.Sequence == nil {
			t.Fatalf("sequence: %+v", r)
		}
		for i, step := range append(r.Sequence.Steps, *r.Sequence.Until) {
			want := i != 1
			if step.EventCategoryAny != want || step.Subquery.EventCategoryAny != want {
				t.Fatalf("step %d: %+v", i, step)
			}
			for _, c := range step.Subquery.Conditions {
				if c.EventCategoryAny != want {
					t.Fatalf("step condition: %+v", c)
				}
			}
		}
	}
	r := ExtractConditions(`any where x == 1 | filter y == 2`)
	if len(r.Errors) > 0 || len(r.Conditions) != 2 || !r.Conditions[0].EventCategoryAny || r.Conditions[1].EventCategoryAny {
		t.Fatalf("pipe scope: %+v", r)
	}
}

func TestCategoryAnyConditionIdentity(t *testing.T) {
	a := Condition{Field: "x", Operator: "==", Value: "1", EventCategory: "any"}
	b := a
	b.LogicalOp = "OR"
	if !canMergeConditionAlternative(a, b) {
		t.Fatal("control conditions should merge")
	}
	b.EventCategoryAny = true
	if len(DeduplicateConditions([]Condition{a, b})) != 2 {
		t.Fatal("wildcard and literal categories deduplicated")
	}
	if canMergeConditionAlternative(a, b) {
		t.Fatal("wildcard and literal categories merged")
	}
}

func TestCategoryAnyASTAndSemanticParity(t *testing.T) {
	for _, parse := range []func(string) (*Query, error){Parse, func(q string) (*Query, error) { return ParseContext(context.Background(), q) }} {
		for _, input := range []string{`any where true`, `"any" where true`, `process where true`} {
			q, err := parse(input)
			if err != nil {
				t.Fatal(err)
			}
			want := input == `any where true`
			if q.Body.(*EventQuery).CategoryAny != want {
				t.Fatalf("AST: %+v", q)
			}
			for _, analyze := range []func(string) *SemanticQuery{AnalyzeQuery, func(q string) *SemanticQuery { return AnalyzeQueryContext(context.Background(), q) }} {
				r := analyze(input)
				if len(r.Errors) > 0 || r.EventCategoryAny != want {
					t.Fatalf("semantic %s: %+v", input, r)
				}
				b, _ := json.Marshal(r)
				var restored SemanticQuery
				if err := json.Unmarshal(b, &restored); err != nil || restored.EventCategoryAny != want {
					t.Fatalf("JSON: %s %v", b, err)
				}
			}
		}
	}
	for _, input := range []string{`join [any where x==1] ["any" where x==1]`, `sample by x [any where x==1] ["any" where x==1]`, `sequence with maxspan=1m [any where x==1] !["any" where x==1] [any where x==1]`} {
		r := ExtractConditions(input)
		if len(r.Errors) > 0 || r.Sequence == nil || r.EventCategoryAny {
			t.Fatalf("%s: %+v", input, r)
		}
		for i, s := range r.Sequence.Steps {
			want := i != 1
			if s.EventCategoryAny != want || s.Subquery.EventCategoryAny != want {
				t.Fatalf("step: %+v", s)
			}
		}
		for _, c := range r.Conditions {
			if c.EventCategoryAny != (c.SequenceStep != 1) {
				t.Fatalf("flat condition: %+v", c)
			}
		}
	}
}

func TestCategoryAnyCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := ExtractConditionsContext(ctx, "any where x == 1")
	if len(r.Errors) == 0 || r.EventCategoryAny || len(r.Conditions) != 0 {
		t.Fatalf("partial extraction: %+v", r)
	}
	s := AnalyzeQueryContext(ctx, "any where x == 1")
	if len(s.Errors) == 0 || s.EventCategoryAny || len(s.Conditions) != 0 {
		t.Fatalf("partial semantic: %+v", s)
	}
}
