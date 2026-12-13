package eql

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestCorrelationFilterRootPreservesPositiveSteps(t *testing.T) {
	for _, kind := range []string{"sequence", "join"} {
		q := kind + ` [process where a == 1 or b == 2] [file where not(c == 3)] | filter d == 4 or e == 5 | head 1 | filter not(f == 6)`
		for name, s := range map[string]*SemanticQuery{"analyze": AnalyzeQuery(q), "context": AnalyzeQueryContext(context.Background(), q)} {
			if len(s.Errors) != 0 {
				t.Fatalf("%s: %v", name, s.Errors)
			}
			got := sequenceRootShape(s.Expression)
			want := `and(or(a == 1@0, b == 2@0), not c == 3@1, or(d == 4@0, e == 5@0), not f == 6@0)`
			if got != want {
				t.Errorf("%s %s: got %s want %s", name, kind, got, want)
			}
		}
	}
}

func TestCorrelationFilterRootMissingUntilScalarValue(t *testing.T) {
	q := `sequence with maxspan=5s [process where length(a) > 1 or true == b in (1)] ![file where missing == 1] [network where c == 3] until [process where expired == 1] | filter length(d) > 1 | filter true == e in (1)`
	for name, s := range map[string]*SemanticQuery{"analyze": AnalyzeQuery(q), "context": AnalyzeQueryContext(context.Background(), q)} {
		if len(s.Errors) != 0 {
			t.Fatalf("%s: %v", name, s.Errors)
		}
		var leaves []BooleanOperator
		var visit func(*SemanticExpression)
		visit = func(e *SemanticExpression) {
			if e == nil {
				t.Fatal("nil expression")
			}
			if len(e.Children) == 0 {
				leaves = append(leaves, e.Operator)
			}
			if e.Condition != nil && (e.Condition.Field == "missing" || e.Condition.Field == "expired") {
				t.Fatal("negative term leaked")
			}
			for _, c := range e.Children {
				visit(c)
			}
		}
		visit(s.Expression)
		if !reflect.DeepEqual(leaves, []BooleanOperator{BooleanScalar, BooleanValue, BooleanCondition, BooleanScalar, BooleanValue}) {
			t.Fatalf("%s: lost step or filter scalar/value leaves: %v", name, leaves)
		}
		if !strings.Contains(sequenceRootShape(s.Expression), "c == 3@2") {
			t.Fatal("positive condition lost")
		}
	}
}

// Pipes consume the previous stage's output; filter leaves retain their actual
// ordered pipe index even around head, rather than becoming pre-head filters.
// https://github.com/endgameinc/eql/blob/master/docs/query-guide/pipes.rst
func TestFilterLeafStagesAcrossPublicModels(t *testing.T) {
	for _, body := range []string{`process where body == 1`, `sequence [process where body == 1] [file where other == 2]`} {
		q := body + ` | filter x == 1 or x == 2 or length(y) > 1 | head 1 | filter not(true == z in (1))`
		p := ExtractConditions(q)
		s := AnalyzeQuery(q)
		if len(p.Errors)+len(s.Errors) != 0 {
			t.Fatalf("errors %v / %v", p.Errors, s.Errors)
		}
		if !reflect.DeepEqual(p, ExtractConditionsContext(context.Background(), q)) || !reflect.DeepEqual(s, AnalyzeQueryContext(context.Background(), q)) {
			t.Fatal("context path differs")
		}
		var parseLeaves func(*ConditionExpression)
		seen := map[string]bool{}
		parseLeaves = func(e *ConditionExpression) {
			if e == nil {
				return
			}
			if len(e.Children) == 0 {
				if e.PipeStage > 0 {
					seen[fmt.Sprintf("%s/%d", e.Operator, e.PipeStage)] = true
				}
				if e.Operator == BooleanCondition && p.Conditions[e.ConditionIndex].PipeStage != e.PipeStage {
					t.Fatal("condition index/stage remapping differs")
				}
			}
			for _, c := range e.Children {
				parseLeaves(c)
			}
		}
		parseLeaves(p.Expression)
		for _, key := range []string{"condition/1", "scalar/1", "value/3"} {
			if !seen[key] {
				t.Fatalf("missing parser stage %s: %v", key, seen)
			}
		}
		seen = map[string]bool{}
		var semanticLeaves func(*SemanticExpression)
		semanticLeaves = func(e *SemanticExpression) {
			if e == nil {
				return
			}
			if len(e.Children) == 0 && e.PipeStage > 0 {
				seen[fmt.Sprintf("%s/%d", e.Operator, e.PipeStage)] = true
			}
			for _, c := range e.Children {
				semanticLeaves(c)
			}
		}
		semanticLeaves(s.Expression)
		for _, key := range []string{"condition/1", "scalar/1", "value/3"} {
			if !seen[key] {
				t.Fatalf("missing semantic stage %s: %v", key, seen)
			}
		}
		if len(p.Pipes) != 3 || p.Pipes[1].Name != "head" || p.Pipes[2].Name != "filter" {
			t.Fatal("ordered pipes changed")
		}
		pb, _ := json.Marshal(p)
		var pc ParseResult
		if err := json.Unmarshal(pb, &pc); err != nil || !reflect.DeepEqual(p.Expression, pc.Expression) {
			t.Fatal("parser expression JSON lost stages")
		}
		sb, _ := json.Marshal(s)
		var sc SemanticQuery
		if err := json.Unmarshal(sb, &sc); err != nil || !reflect.DeepEqual(s.Expression, sc.Expression) {
			t.Fatal("semantic expression JSON lost stages")
		}
	}
}

func TestCorrelationFilterConversionOwnershipAndBounds(t *testing.T) {
	const q = `sequence [process where a == 1] [file where true == b in (2)] | filter length(c) > 1 | head 1 | filter true == d in (3)`
	p := ExtractConditions(q)
	s := semanticFromExtraction(p)
	before, _ := json.Marshal(s)
	p.Expression.Children[0].Scalar.Syntax = "changed"
	p.Expression.Children[1].Value.Expression.Operator = "changed"
	p.Sequence.Steps[0].Subquery.Conditions[0].Field = "changed"
	after, _ := json.Marshal(s)
	if string(before) != string(after) {
		t.Fatal("semantic conversion aliases parse trees")
	}
	// Root's copied body predicates are independent of Sequence's owned subtrees.
	s.Sequence.Steps[0].Subquery.Expression.Condition.Field = "changed"
	after, _ = json.Marshal(s.Expression)
	if strings.Contains(string(after), "changed") {
		t.Fatal("root aliases sequence subquery")
	}
	for _, resource := range []string{"nodes", "work", "output"} {
		b := newParseBudget(context.Background())
		switch resource {
		case "nodes":
			b.nodes = 1
		case "work":
			b.work = 1
		case "output":
			b.output = 1
		}
		failed := analyzeWithBudget(q, b)
		if len(failed.Errors) == 0 || failed.Expression != nil || failed.Sequence != nil {
			t.Fatalf("%s failure leaked partial semantics: %+v", resource, failed)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if r := AnalyzeQueryContext(ctx, q); len(r.Errors) == 0 || r.Expression != nil || r.Sequence != nil {
		t.Fatal("cancellation leaked semantics")
	}
}

func TestCorrelationFilterRepeatedUntilAndSampleDiagnostics(t *testing.T) {
	q := `sequence [process where a == 1] until [file where b == 2] with runs=3 | filter c == 3`
	s := AnalyzeQuery(q)
	if len(s.Errors) != 0 || s.Sequence == nil || len(s.Sequence.Steps) != 2 || s.Sequence.Steps[1].Runs != 2 || sequenceRootShape(s.Expression) != `and(a == 1@0, b == 2@1, c == 3@0)` {
		t.Fatalf("normalized repeated until changed: %+v", s)
	}
	if s.Sequence.Until == nil || s.Sequence.Until.Subquery.Conditions[0].FromUntil {
		t.Fatal("until subquery missing or incorrectly contextualized")
	}
	// Elastic disallows sample pipes. Best-effort metadata must still include the
	// body projection and preserve the diagnostic rather than certify validity.
	s = AnalyzeQuery(`sample by host.id [process where a == 1] [file where b == 2] | filter c == 3`)
	if !strings.Contains(strings.Join(s.Errors, " "), "samples do not support pipes") || sequenceRootShape(s.Expression) != `and(a == 1@0, b == 2@1, c == 3@0)` {
		t.Fatalf("sample diagnostic/body lost: %+v", s)
	}
}

func TestFilterStagesAfterReducingPipes(t *testing.T) {
	for _, pipe := range []string{"head 1", "unique x", "count x"} {
		q := `process where body == 1 | filter a == 1 | ` + pipe + ` | filter not(length(b) > 1 or true == c in (2))`
		s := AnalyzeQuery(q)
		if len(s.Errors) != 0 {
			t.Fatalf("%s: %v", pipe, s.Errors)
		}
		count := 0
		var visit func(*SemanticExpression)
		visit = func(e *SemanticExpression) {
			if e.Scalar != nil || e.Value != nil {
				count++
				if e.PipeStage != 3 {
					t.Fatalf("downstream stage moved before %s: %+v", pipe, e)
				}
				if e.Value == nil || e.Value.Expression.Kind != ValueNot || len(e.Value.Expression.Children) != 1 || e.Value.Expression.Children[0].Kind != ValueGroup || e.Value.Expression.Children[0].Children[0].Kind != ValueBinary || e.Value.Expression.Children[0].Children[0].Operator != "or" {
					t.Fatalf("downstream grouped predicate lost: %+v", e)
				}
			}
			for _, child := range e.Children {
				visit(child)
			}
		}
		visit(s.Expression)
		if count != 1 || len(s.Pipes) != 3 {
			t.Fatal("downstream predicates or ordered pipes lost")
		}
	}
}

func TestFilterStageRemappingDoesNotDeduplicateAcrossStages(t *testing.T) {
	tree := &ConditionExpression{Operator: BooleanAnd, Children: []*ConditionExpression{
		{Operator: BooleanCondition, ConditionIndex: 0, PipeStage: 1},
		{Operator: BooleanCondition, ConditionIndex: 1, PipeStage: 3},
	}}
	got := remapConditionExpression(tree, []int{0, 0})
	if got.Operator != BooleanAnd || len(got.Children) != 2 || got.Children[0].PipeStage != 1 || got.Children[1].PipeStage != 3 {
		t.Fatalf("cross-stage predicates collapsed: %+v", got)
	}
}
