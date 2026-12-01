package eql

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

// EqlBase.g4 has ANY: 'any'; all other casings are IDENTIFIER event values.
// https://github.com/elastic/elasticsearch/blob/main/x-pack/plugin/eql/src/main/antlr/EqlBase.g4
func TestWildcardCategoryKeywordRetainsCaseTruth(t *testing.T) {
	for _, category := range []string{"ANY", "Any", "aNy", "any"} {
		query := category + ` where marker == 1`
		for api, parse := range map[string]func(string) (*Query, error){"parse": Parse, "context": func(q string) (*Query, error) { return ParseContext(context.Background(), q) }} {
			q, err := parse(query)
			if err != nil {
				t.Fatalf("%s %s: %v", api, query, err)
			}
			event := q.Body.(*EventQuery)
			for _, actual := range []string{"ANY", "Any", "aNy", "any", "process", ""} {
				// Independent reference rule: only exact lowercase any skips category equality.
				want := category == "any" || actual == category
				got := event.CategoryAny || actual == event.Category
				if got != want {
					t.Errorf("%s %s category %q: matched %t want %t (AST %+v)", api, query, actual, got, want, event)
				}
			}
			again, err := Parse(q.String())
			if err != nil || !reflect.DeepEqual(q, again) {
				t.Errorf("category roundtrip changed %s: %+v %v", q.String(), again, err)
			}
		}
		for api, r := range map[string]*ParseResult{"extract": ExtractConditions(query), "context": ExtractConditionsContext(context.Background(), query)} {
			if len(r.Errors) != 0 || len(r.EventCategories) != 1 || r.EventCategories[0] != category || r.EventCategoryAny != (category == "any") || len(r.Conditions) != 1 || r.Conditions[0].EventCategoryAny != (category == "any") {
				t.Errorf("%s %s: %+v", api, query, r)
			}
		}
		for api, r := range map[string]*SemanticQuery{"analyze": AnalyzeQuery(query), "context": AnalyzeQueryContext(context.Background(), query)} {
			if len(r.Errors) != 0 || r.EventCategoryAny != (category == "any") || len(r.EventCategories) != 1 || r.EventCategories[0] != category {
				t.Errorf("%s %s: %+v", api, query, r)
			}
		}
	}
}

func TestWildcardNamedFieldRetainsCase(t *testing.T) {
	for _, field := range []string{"ANY", "Any", "aNy"} {
		for _, optional := range []string{"", "?"} {
			query := `process where ` + optional + field + ` == "yes"`
			r := ExtractConditions(query)
			if len(r.Errors) != 0 || len(r.Conditions) != 1 || r.Conditions[0].Field != field || r.Conditions[0].IsOptional != (optional == "?") {
				t.Errorf("%s: %+v", query, r)
			}
		}
	}
}

func TestWildcardCategoryCaseInCorrelations(t *testing.T) {
	for _, kind := range []string{"sequence", "join", "sample"} {
		prefix := kind
		if kind == "sample" {
			prefix += " by marker"
		}
		query := prefix + ` [ANY where marker == 1] [any where marker == 2]`
		if kind != "sample" {
			query += ` until [Any where marker == 3]`
		}
		for api, r := range map[string]*SemanticQuery{"analyze": AnalyzeQuery(query), "context": AnalyzeQueryContext(context.Background(), query)} {
			if len(r.Errors) != 0 || r.Sequence == nil || len(r.Sequence.Steps) != 2 {
				t.Fatalf("%s %s: %+v", api, query, r)
			}
			steps := r.Sequence.Steps
			if r.Sequence.Until != nil {
				steps = append(steps, *r.Sequence.Until)
			}
			for i, step := range steps {
				wantName := []string{"ANY", "any", "Any"}[i]
				if step.EventCategoryAny != (i == 1) || step.EventCategory != wantName || step.Subquery == nil || step.Subquery.EventCategoryAny != (i == 1) {
					t.Errorf("%s step %d: %+v", query, i, step)
				}
			}
			encoded, err := json.Marshal(r)
			var restored SemanticQuery
			if err != nil || json.Unmarshal(encoded, &restored) != nil || !reflect.DeepEqual(r, &restored) {
				t.Fatalf("JSON changed correlation identity: %s %v", encoded, err)
			}
		}
	}
}

func TestWildcardCategoryEscapingAndOperatorAliases(t *testing.T) {
	for _, category := range []string{`"any"`, "`any`", `"ANY"`, "`ANY`"} {
		q, err := Parse(category + ` where true`)
		if err != nil || q.Body.(*EventQuery).CategoryAny {
			t.Fatalf("escaped category became unrestricted: %s %+v %v", category, q, err)
		}
		again, err := Parse(q.String())
		if err != nil || !reflect.DeepEqual(q, again) {
			t.Fatalf("escaped category roundtrip: %s %v", q.String(), err)
		}
	}
	// Uppercase NOT(...) is an identifier-named call in Elastic's grammar.
	// Use lowercase not when checking De Morgan negation of the grouped aliases.
	r := ExtractConditions(`process WHERE ANY == "yes" AND not (?Any == "no" OR marker IN (1,2))`)
	if len(r.Errors) != 0 || len(r.Conditions) != 3 || r.Conditions[0].Field != "ANY" || r.Conditions[1].Field != "Any" || !r.Conditions[1].Negated || !r.Conditions[2].Negated {
		t.Fatalf("operator aliases changed: %+v", r)
	}
	for _, field := range []string{"ANY", "Any", "aNy"} {
		r := ExtractConditions(`process where marker == ?` + field)
		if len(r.Errors) != 0 || len(r.Conditions) != 1 || r.Conditions[0].RHS == nil || r.Conditions[0].RHS.Kind != OperandField || r.Conditions[0].RHS.Text != field || !r.Conditions[0].RHS.Optional {
			t.Errorf("RHS wildcard-named field changed: %+v", r)
		}
	}
}
