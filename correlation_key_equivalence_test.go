package eql_test

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	eql "github.com/craftedsignal/eql-parser"
)

// Elastic documents moving a shared key from every term to `sequence by`:
// https://www.elastic.co/docs/reference/query-languages/eql/eql-syntax#by-keyword
// The parser preserves the authored placement, so compare ordered effective
// keys per term rather than comparing the raw global and local key lists.
func TestSequenceSharedJoinKeyPlacementEquivalence(t *testing.T) {
	field := func(name string, optional bool) eql.CorrelationKey {
		syntax := name
		if optional {
			syntax = "?" + name
		}
		return eql.CorrelationKey{Syntax: syntax, Field: &eql.CorrelationKeyField{Name: name, Optional: optional}}
	}
	for _, tc := range []struct {
		name, local, global string
		maxSpan             string
		maxSpanMS           int64
		keys                [][]eql.CorrelationKey
		negative            []string
	}{
		{
			name:   "shared and different local keys",
			local:  `sequence [file where file.extension == "exe"] by user.name, file.path [process where process.name == "cmd"] by user.name, process.executable`,
			global: `sequence by user.name [file where file.extension == "exe"] by file.path [process where process.name == "cmd"] by process.executable`,
			keys: [][]eql.CorrelationKey{
				{field("user.name", false), field("file.path", false)},
				{field("user.name", false), field("process.executable", false)},
			},
			negative: []string{
				`sequence by user.id [file where file.extension == "exe"] by file.path [process where process.name == "cmd"] by process.executable`,
				`sequence [file where file.extension == "exe"] by user.name, file.path [process where process.name == "cmd"] by process.executable, user.name`,
			},
		},
		{
			name:      "optional shared key and maxspan",
			local:     `sequence with maxspan=5s [file where file.extension == "exe"] by ?user.name, file.path [process where process.name == "cmd"] by ?user.name, process.executable`,
			global:    `sequence by ?user.name with maxspan=5s [file where file.extension == "exe"] by file.path [process where process.name == "cmd"] by process.executable`,
			maxSpan:   "5s",
			maxSpanMS: 5000,
			keys: [][]eql.CorrelationKey{
				{field("user.name", true), field("file.path", false)},
				{field("user.name", true), field("process.executable", false)},
			},
			negative: []string{
				`sequence by user.name with maxspan=5s [file where file.extension == "exe"] by file.path [process where process.name == "cmd"] by process.executable`,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, api := range []struct {
				name string
				run  func(string) any
			}{
				{"extract", func(q string) any { return eql.ExtractConditions(q) }},
				{"extract context", func(q string) any { return eql.ExtractConditionsContext(context.Background(), q) }},
				{"analyze", func(q string) any { return eql.AnalyzeQuery(q) }},
				{"analyze context", func(q string) any { return eql.AnalyzeQueryContext(context.Background(), q) }},
			} {
				t.Run(api.name, func(t *testing.T) {
					local := sequenceKeySnapshot(t, api.run(tc.local))
					global := sequenceKeySnapshot(t, api.run(tc.global))
					if !reflect.DeepEqual(local, global) {
						t.Fatalf("moving the shared key changed sequence semantics:\nlocal:  %+v\nglobal: %+v", local, global)
					}
					if local.Kind != "sequence" || local.MaxSpan != tc.maxSpan || local.MaxSpanMS != tc.maxSpanMS || len(local.Steps) != 2 || local.Steps[0].Category != "file" || local.Steps[1].Category != "process" {
						t.Fatalf("missing or reordered sequence steps: %+v", local)
					}
					for i, step := range local.Steps {
						if !reflect.DeepEqual(step.Keys, tc.keys[i]) || len(step.Subquery) == 0 || string(step.Subquery) == "null" {
							t.Fatalf("step %d lost its ordered typed keys or predicate: %+v", i, step)
						}
						var predicate struct {
							Conditions []eql.Condition `json:"conditions"`
							Expression json.RawMessage `json:"expression"`
						}
						if err := json.Unmarshal(step.Subquery, &predicate); err != nil {
							t.Fatal(err)
						}
						fields := []string{"file.extension", "process.name"}
						values := []string{"exe", "cmd"}
						if len(predicate.Conditions) != 1 || predicate.Conditions[0].Field != fields[i] || predicate.Conditions[0].Operator != "==" || predicate.Conditions[0].Value != values[i] || len(predicate.Expression) == 0 || string(predicate.Expression) == "null" {
							t.Fatalf("step %d lost its expected predicate: %s", i, step.Subquery)
						}
					}
					for _, query := range tc.negative {
						changed := sequenceKeySnapshot(t, api.run(query))
						if len(changed.Steps) != 2 {
							t.Fatalf("negative control lost its steps: %+v", changed)
						}
						if reflect.DeepEqual(local.Steps[0].Keys, changed.Steps[0].Keys) && reflect.DeepEqual(local.Steps[1].Keys, changed.Steps[1].Keys) {
							t.Fatalf("changed key was not detected: %s", query)
						}
					}
				})
			}
		})
	}
}

type sequenceKeyTerm struct {
	Category string               `json:"event_category"`
	Any      bool                 `json:"event_category_any"`
	Keys     []eql.CorrelationKey `json:"by_keys"`
	Runs     int                  `json:"runs"`
	Missing  bool                 `json:"missing"`
	Count    int                  `json:"condition_count"`
	Subquery json.RawMessage      `json:"subquery"`
}

type sequenceKeyView struct {
	Kind      string               `json:"kind"`
	MaxSpan   string               `json:"max_span"`
	MaxSpanMS int64                `json:"max_span_ms"`
	Keys      []eql.CorrelationKey `json:"by_keys"`
	Steps     []sequenceKeyTerm    `json:"steps"`
	Until     *sequenceKeyTerm     `json:"until"`
}

// Marshal the public API result so this also checks the JSON representation;
// retain the entire per-step subquery instead of treating the root Boolean
// predicate projection as an evaluator of temporal sequence semantics.
func sequenceKeySnapshot(t *testing.T, result any) sequenceKeyView {
	t.Helper()
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var value struct {
		Errors   []string         `json:"errors"`
		Sequence *sequenceKeyView `json:"sequence"`
	}
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatal(err)
	}
	if len(value.Errors) != 0 || value.Sequence == nil {
		t.Fatalf("missing sequence or unexpected errors: %s", data)
	}
	sequence := value.Sequence
	for i := range sequence.Steps {
		sequence.Steps[i].Keys = append(append([]eql.CorrelationKey(nil), sequence.Keys...), sequence.Steps[i].Keys...)
	}
	if sequence.Until != nil {
		sequence.Until.Keys = append(append([]eql.CorrelationKey(nil), sequence.Keys...), sequence.Until.Keys...)
	}
	sequence.Keys = nil
	return *sequence
}
