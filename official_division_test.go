package eql_test

import (
	"encoding/json"
	"reflect"
	"testing"

	eql "github.com/craftedsignal/eql-parser"
)

// Elastic's integer-division example deliberately distinguishes 4 from 4.0:
// https://www.elastic.co/docs/reference/query-languages/eql/eql-syntax#eql-divide-operator-float-rounding
// This parser preserves that distinction; it does not evaluate division.
func TestOfficialDivisionExamplesPreserveNumericNotation(t *testing.T) {
	var predicates []*eql.SemanticExpression
	for _, numerator := range []string{"4", "4.0"} {
		t.Run(numerator, func(t *testing.T) {
			predicate := "(" + numerator + " / process.args_count) == 1"
			input := "process where " + predicate
			ast, err := eql.Parse(input)
			if err != nil {
				t.Fatal(err)
			}
			want := &eql.EventQuery{Category: "process", Where: &eql.Binary{Op: "==",
				L: &eql.Paren{X: &eql.Binary{Op: "/", L: &eql.Literal{Kind: eql.LitNumber, Text: numerator}, R: &eql.Field{Path: []eql.PathSeg{{Name: "process"}, {Name: "args_count"}}}}},
				R: &eql.Literal{Kind: eql.LitNumber, Text: "1"}}}
			if !reflect.DeepEqual(ast.Body, want) {
				t.Fatalf("division operand order or notation changed: %#v", ast.Body)
			}
			canonical := ast.String()
			round, err := eql.Parse(canonical)
			if err != nil || !reflect.DeepEqual(round, ast) || round.String() != canonical {
				t.Fatalf("AST canonical round trip: %q, %v", canonical, err)
			}

			extracted := eql.ExtractConditions(input)
			semantic := eql.AnalyzeQuery(input)
			if len(extracted.Errors)+len(semantic.Errors) != 0 {
				t.Fatalf("API errors: %v / %v", extracted.Errors, semantic.Errors)
			}
			if extracted.Expression == nil || extracted.Expression.Operator != eql.BooleanScalar || extracted.Expression.Scalar == nil || extracted.Expression.Scalar.Syntax != predicate || extracted.Expression.Scalar.Negated || extracted.Expression.Value != nil {
				t.Fatalf("extracted arithmetic predicate lost: %+v", extracted.Expression)
			}
			expected := &eql.SemanticExpression{Operator: eql.BooleanScalar, Scalar: &eql.ScalarPredicate{Syntax: predicate}}
			if !reflect.DeepEqual(semantic.Expression, expected) {
				t.Fatalf("semantic predicate changed: %+v", semantic.Expression)
			}
			predicates = append(predicates, semantic.Expression)
			if !reflect.DeepEqual(extracted.Fields, []string{"process.args_count"}) || !reflect.DeepEqual(semantic.Fields, extracted.Fields) {
				t.Fatalf("division field discovery changed: %v / %v", extracted.Fields, semantic.Fields)
			}
			// Flat extraction is a compatibility projection; the complete predicate
			// must survive separately so the quotient never becomes plain field equality.
			if len(extracted.Conditions) != 1 || extracted.Conditions[0].PredicateSyntax != predicate || !reflect.DeepEqual(extracted.Conditions, semantic.Conditions) {
				t.Fatalf("predicate provenance lost: %+v / %+v", extracted.Conditions, semantic.Conditions)
			}

			decodedExtraction := officialDivisionJSONRoundTrip(t, extracted)
			if !reflect.DeepEqual(decodedExtraction.Expression, extracted.Expression) || !reflect.DeepEqual(decodedExtraction.Conditions, extracted.Conditions) {
				t.Fatalf("JSON lost extracted predicate: %+v", decodedExtraction)
			}
			decodedSemantic := officialDivisionJSONRoundTrip(t, semantic)
			if !reflect.DeepEqual(decodedSemantic.Expression, semantic.Expression) || !reflect.DeepEqual(decodedSemantic.Conditions, semantic.Conditions) {
				t.Fatalf("JSON lost semantic predicate: %+v", decodedSemantic)
			}
			if got := eql.ExtractConditions(canonical); !reflect.DeepEqual(got, extracted) {
				t.Fatalf("canonical extraction changed: %+v", got)
			}
			if got := eql.AnalyzeQuery(canonical); !reflect.DeepEqual(got, semantic) {
				t.Fatalf("canonical analysis changed: %+v", got)
			}
		})
	}
	if len(predicates) != 2 || reflect.DeepEqual(predicates[0], predicates[1]) {
		t.Fatal("integer and decimal division predicates collapsed")
	}
}

func officialDivisionJSONRoundTrip[T any](t *testing.T, value *T) *T {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var decoded T
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	round, err := json.Marshal(&decoded)
	if err != nil {
		t.Fatal(err)
	}
	if string(round) != string(encoded) {
		t.Fatalf("JSON round trip changed division metadata: %s -> %s", encoded, round)
	}
	return &decoded
}
