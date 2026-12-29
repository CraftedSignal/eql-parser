package eql

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestTrailingCallCommaFeatureFact(t *testing.T) {
	positive := []struct {
		name      string
		query     string
		canonical string
	}{
		{"published wildcard", `process where wildcard(name,"a*",)`, `process where wildcard(name, "a*")`},
		{"line comment", "process where foo(x, // line\n)", `process where foo(x)`},
		{"block comment", `process where foo(x, /* block */)`, `process where foo(x)`},
		{"nested and quoted comma", `process where outer(inner(x,), "a,)",)`, `process where outer(inner(x), "a,)")`},
		{"case insensitive call", `process where endsWith~(name, "a,)",)`, `process where endsWith~(name, "a,)")`},
	}
	for _, tc := range positive {
		t.Run(tc.name, func(t *testing.T) {
			parsed, err := Parse(tc.query)
			if err != nil {
				t.Fatalf("Parse rejected legacy call: %v", err)
			}
			if got := parsed.String(); got != tc.canonical {
				t.Fatalf("canonical rendering = %q, want %q", got, tc.canonical)
			}
			assertTrailingCallCommaFact(t, ExtractConditions(tc.query), true)
			assertTrailingCallCommaFact(t, ExtractConditionsContext(context.Background(), tc.query), true)
			assertTrailingCallCommaFact(t, AnalyzeQuery(tc.query), true)
			assertTrailingCallCommaFact(t, AnalyzeQueryContext(context.Background(), tc.query), true)
		})
	}
}

func TestTrailingCallCommaFeatureFactNegativeAndRecoveryControls(t *testing.T) {
	for _, tc := range []struct {
		name  string
		query string
	}{
		{"ordinary call", `process where foo(x)`},
		{"two arguments", `process where foo(x, y)`},
		{"quoted comma only", `process where foo("a,)")`},
		{"empty call", `process where foo()`},
		{"empty argument", `process where foo(,)`},
		{"doubled comma", `process where foo(x,,)`},
		{"missing close", `process where foo(x,`},
		{"lexically damaged call", `process where foo(x, /* unterminated)`},
		{"membership list", `process where name in ("a",)`},
		{"pattern list", `process where name regex ("a",)`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertTrailingCallCommaFact(t, ExtractConditions(tc.query), false)
			assertTrailingCallCommaFact(t, AnalyzeQuery(tc.query), false)
		})
	}

	// A local completed call remains a positive syntax fact when an unrelated
	// later predicate is damaged; existing whole-query recovery still applies.
	query := "process where foo(x,) and y =="
	result := ExtractConditions(query)
	if len(result.Errors) == 0 || !result.ExpressionIncomplete || result.Expression != nil {
		t.Fatalf("legacy recovery changed: %+v", result)
	}
	assertTrailingCallCommaFact(t, result, true)
	semantic := AnalyzeQuery(query)
	if len(semantic.Errors) == 0 || !semantic.ExpressionIncomplete || semantic.Expression != nil {
		t.Fatalf("semantic recovery changed: %+v", semantic)
	}
	assertTrailingCallCommaFact(t, semantic, true)
}

func TestTrailingCallCommaFeatureFactContextAndJSON(t *testing.T) {
	query := `process where foo(x,)`
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	canceled := ExtractConditionsContext(ctx, query)
	if len(canceled.Errors) == 0 || !canceled.ExpressionIncomplete {
		t.Fatalf("cancellation behavior changed: %+v", canceled)
	}
	assertTrailingCallCommaFact(t, canceled, false)
	assertTrailingCallCommaFact(t, AnalyzeQueryContext(ctx, query), false)

	large := strings.Repeat("x", MaxInputSize+1)
	assertTrailingCallCommaFact(t, ExtractConditions(large), false)
	assertTrailingCallCommaFact(t, AnalyzeQuery(large), false)

	semantic := AnalyzeQuery(query)
	assertTrailingCallCommaFact(t, semantic, true)
	encoded, err := json.Marshal(semantic)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	var decoded SemanticQuery
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	assertTrailingCallCommaFact(t, &decoded, true)
	if !reflect.DeepEqual(semantic, &decoded) {
		t.Fatalf("semantic JSON round trip changed result: before=%+v after=%+v", semantic, decoded)
	}
	if raw, ok := fields["trailing_call_comma_used"]; !ok || string(raw) != "true" {
		t.Errorf("positive feature JSON field = %s, present=%t; want true", raw, ok)
	}
	ordinary, err := json.Marshal(AnalyzeQuery(`process where foo(x)`))
	if err != nil {
		t.Fatal(err)
	}
	fields = nil
	if err := json.Unmarshal(ordinary, &fields); err != nil {
		t.Fatal(err)
	}
	if _, ok := fields["trailing_call_comma_used"]; ok {
		t.Errorf("false feature field should be omitted: %s", ordinary)
	}
}

func assertTrailingCallCommaFact(t *testing.T, model any, want bool) {
	t.Helper()
	value := reflect.ValueOf(model)
	if value.Kind() != reflect.Pointer || value.IsNil() {
		t.Fatalf("feature model must be a non-nil pointer, got %T", model)
	}
	fieldType, ok := value.Type().Elem().FieldByName("TrailingCallCommaUsed")
	if !ok {
		t.Errorf("%T is missing typed TrailingCallCommaUsed feature field", model)
		return
	}
	if fieldType.Type.Kind() != reflect.Bool || fieldType.Tag.Get("json") != "trailing_call_comma_used,omitempty" {
		t.Errorf("feature field type/tag = %s/%q, want bool/trailing_call_comma_used,omitempty", fieldType.Type, fieldType.Tag.Get("json"))
		return
	}
	if got := value.Elem().FieldByIndex(fieldType.Index).Bool(); got != want {
		t.Errorf("%T TrailingCallCommaUsed = %t, want %t", model, got, want)
	}
}
