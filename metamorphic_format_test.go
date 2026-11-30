package eql_test

import (
	"context"
	"reflect"
	"testing"

	eql "github.com/craftedsignal/eql-parser"
)

// Formatting and redundant Boolean grouping do not alter the EQL predicates.
// The witnesses use only token boundaries; comments inside strings are literal.
func TestEquivalentEQLFormattingPreservesPredicates(t *testing.T) {
	for _, tc := range []struct {
		name       string
		base       string
		variants   []string
		root       eql.BooleanOperator
		conditions int
	}{
		{
			name: "conjunction",
			base: `process where a == 1 and b == 2`,
			variants: []string{
				`process where ((a == 1)) and (b == 2)`,
				"process // event\n where a == 1 and\n b == 2",
				"process where a == 1 // first predicate\n and b == 2",
			},
			root: eql.BooleanAnd, conditions: 2,
		},
		{
			name: "grouped alternatives and negation",
			base: `process where (a == 1 or b == 2) and not c == 3`,
			variants: []string{
				`process where (((a == 1) or (b == 2))) and not (c == 3)`,
				"process where (a == 1 // first alternative\n or b == 2)\n and not c == 3",
			},
			root: eql.BooleanAnd, conditions: 3,
		},
		{
			name: "list and optional field",
			base: `file where name in ("alpha", "beta") and ?status != null`,
			variants: []string{
				`file where (name in ("alpha", "beta")) and (?status != null)`,
				"file where name in (\"alpha\", // separator\n \"beta\")\n and ?status != null",
			},
			root: eql.BooleanAnd, conditions: 2,
		},
		{
			name: "comment markers in literal",
			base: `process where message == "x // y" or code == 7`,
			variants: []string{
				`process where (message == "x // y") or (code == 7)`,
				"process where message == \"x // y\" // real comment\n or code == 7",
			},
			root: eql.BooleanOr, conditions: 2,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := eql.ExtractConditions(tc.base)
			wantSemantic := eql.AnalyzeQuery(tc.base)
			if len(want.Errors) != 0 || len(wantSemantic.Errors) != 0 || len(want.Conditions) != tc.conditions || want.Expression == nil || want.Expression.Operator != tc.root || wantSemantic.Expression == nil || wantSemantic.Expression.Operator != tc.root {
				t.Fatalf("invalid baseline: extract=%+v semantic=%+v", want, wantSemantic)
			}
			indices := predicateIndices(t, want.Expression)
			seen := make(map[int]bool, len(indices))
			for _, index := range indices {
				if index < 0 || index >= len(want.Conditions) || seen[index] {
					t.Fatalf("baseline expression has invalid or duplicate condition index %d", index)
				}
				seen[index] = true
			}
			if len(indices) != tc.conditions || predicateSemanticLeaves(t, wantSemantic.Expression) != tc.conditions {
				t.Fatalf("baseline expression does not cover every predicate: extract=%+v semantic=%+v", want.Expression, wantSemantic.Expression)
			}
			wantConditions := predicateConditions(want.Conditions)
			wantSemanticConditions := predicateConditions(wantSemantic.Conditions)
			wantTree := predicateSemanticTree(t, wantSemantic.Expression)
			for _, query := range append([]string{tc.base}, tc.variants...) {
				for name, got := range map[string]*eql.ParseResult{
					"extract":         eql.ExtractConditions(query),
					"extract context": eql.ExtractConditionsContext(context.Background(), query),
				} {
					if len(got.Errors) != 0 || !reflect.DeepEqual(predicateConditions(got.Conditions), wantConditions) || !reflect.DeepEqual(got.Expression, want.Expression) {
						t.Errorf("%s %q: got %+v; baseline %+v", name, query, got, want)
					}
				}
				for name, got := range map[string]*eql.SemanticQuery{
					"analyze":         eql.AnalyzeQuery(query),
					"analyze context": eql.AnalyzeQueryContext(context.Background(), query),
				} {
					if len(got.Errors) != 0 || !reflect.DeepEqual(predicateConditions(got.Conditions), wantSemanticConditions) || !reflect.DeepEqual(predicateSemanticTree(t, got.Expression), wantTree) {
						t.Errorf("%s %q: got %+v; baseline %+v", name, query, got, wantSemantic)
					}
				}
			}
		})
	}
}

// PredicateSyntax is a canonical source representation, not part of this
// formatting-invariance assertion. All other exported condition facts count.
func predicateConditions(conditions []eql.Condition) []eql.Condition {
	out := append([]eql.Condition(nil), conditions...)
	for i := range out {
		out[i].PredicateSyntax = ""
	}
	return out
}

type predicateTree struct {
	operator  eql.BooleanOperator
	pipeStage int
	condition *eql.Condition
	children  []predicateTree
}

func predicateSemanticTree(t *testing.T, expression *eql.SemanticExpression) *predicateTree {
	t.Helper()
	if expression == nil {
		return nil
	}
	if expression.Scalar != nil || expression.Value != nil {
		t.Fatalf("witness unexpectedly produced an opaque predicate: %+v", expression)
	}
	out := &predicateTree{operator: expression.Operator, pipeStage: expression.PipeStage}
	if expression.Condition != nil {
		copy := predicateConditions([]eql.Condition{*expression.Condition})[0]
		out.condition = &copy
	}
	for _, child := range expression.Children {
		converted := predicateSemanticTree(t, child)
		if converted == nil {
			t.Fatal("nil child in semantic predicate tree")
		}
		out.children = append(out.children, *converted)
	}
	return out
}

// Every witness uses only simple condition leaves; no scalar predicate should
// replace or silently drop any of them in either public expression view.
func predicateIndices(t *testing.T, expression *eql.ConditionExpression) []int {
	t.Helper()
	if expression == nil {
		t.Fatal("missing extracted predicate tree")
	}
	if expression.Operator == eql.BooleanCondition {
		return []int{expression.ConditionIndex}
	}
	if expression.Operator != eql.BooleanAnd && expression.Operator != eql.BooleanOr {
		t.Fatalf("unexpected extracted predicate node: %+v", expression)
	}
	var indices []int
	for _, child := range expression.Children {
		indices = append(indices, predicateIndices(t, child)...)
	}
	return indices
}

func predicateSemanticLeaves(t *testing.T, expression *eql.SemanticExpression) int {
	t.Helper()
	if expression == nil {
		t.Fatal("missing semantic predicate tree")
	}
	if expression.Operator == eql.BooleanCondition && expression.Condition != nil {
		return 1
	}
	if expression.Operator != eql.BooleanAnd && expression.Operator != eql.BooleanOr {
		t.Fatalf("unexpected semantic predicate node: %+v", expression)
	}
	leaves := 0
	for _, child := range expression.Children {
		leaves += predicateSemanticLeaves(t, child)
	}
	return leaves
}
