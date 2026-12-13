package eql

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestNullMembershipGroupedNegationProjection(t *testing.T) {
	field := func() *ValueExpression {
		return &ValueExpression{Kind: ValueField, FieldPath: []ValueFieldSegment{{Name: "a"}}}
	}
	literal := func(k OperandKind, text string) *ValueExpression {
		return &ValueExpression{Kind: ValueLiteral, Literal: &Operand{Kind: k, Text: text}}
	}
	for _, tc := range []struct {
		connector   string
		distributed BooleanOperator
	}{{"and", BooleanOr}, {"or", BooleanAnd}} {
		grouped := `process where not (a in (null) ` + tc.connector + ` a == "yes")`
		distributed := `process where not a in (null) ` + string(tc.distributed) + ` not a == "yes"`
		want := &ValueExpression{Kind: ValueNot, Children: []*ValueExpression{{Kind: ValueGroup, Children: []*ValueExpression{{Kind: ValueBinary, Operator: tc.connector, Children: []*ValueExpression{
			{Kind: ValueMembership, Children: []*ValueExpression{field(), literal(OperandNull, "")}},
			{Kind: ValueBinary, Operator: "==", Children: []*ValueExpression{field(), literal(OperandString, "yes")}},
		}}}}}}
		for _, q := range []struct {
			text    string
			grouped bool
		}{{grouped, true}, {distributed, false}} {
			ast, err := Parse(q.text)
			if err != nil {
				t.Fatal(err)
			}
			for _, input := range []string{q.text, ast.String()} {
				p, s := ExtractConditions(input), AnalyzeQuery(input)
				pc, sc := ExtractConditionsContext(context.Background(), input), AnalyzeQueryContext(context.Background(), input)
				for _, pair := range []struct {
					p *ParseResult
					s *SemanticQuery
				}{{p, s}, {generatedBooleanJSON(t, p), generatedBooleanJSON(t, s)}, {pc, sc}, {generatedBooleanJSON(t, pc), generatedBooleanJSON(t, sc)}} {
					if len(pair.p.Errors)+len(pair.s.Errors) != 0 || pair.p.ExpressionIncomplete || pair.s.ExpressionIncomplete || pair.p.Expression == nil || pair.s.Expression == nil {
						t.Fatalf("incomplete: %s", input)
					}
					for _, e := range []*SemanticExpression{eventOracleParseTree(t, pair.p.Expression, pair.p.Conditions), pair.s.Expression} {
						if q.grouped {
							if e.Operator != BooleanValue || e.Value == nil || e.Value.Negated || !reflect.DeepEqual(e.Value.Expression, want) {
								t.Fatalf("grouped authored projection %s: got %+v want %+v", input, e, want)
							}
						} else if e.Operator != tc.distributed || len(e.Children) != 2 || e.Children[0].Condition == nil || !e.Children[0].Condition.Negated || e.Children[1].Condition == nil || !e.Children[1].Condition.Negated {
							t.Fatalf("distributed projection %s: %+v", input, e)
						}
					}
				}
			}
		}
	}
}

func TestGroupedNotOwnershipAndIsolation(t *testing.T) {
	for _, query := range []string{
		`process where not not (a in (null) or a == "null")`,
		`process where a == "yes" | filter not (a in (null) and a == "yes")`,
		`sequence [process where not (a in (null) and a == "yes")] [file where a == "yes"]`,
	} {
		p, s := ExtractConditions(query), AnalyzeQuery(query)
		if len(p.Errors)+len(s.Errors) != 0 || p.ExpressionIncomplete || s.ExpressionIncomplete {
			t.Fatalf("%s: %v / %v", query, p.Errors, s.Errors)
		}
		var pe *ConditionExpression
		var se *SemanticExpression
		stage := 0
		if p.Sequence != nil {
			pe = p.Sequence.Steps[0].Subquery.Expression
			se = s.Sequence.Steps[0].Subquery.Expression
		} else if len(p.Pipes) > 0 {
			pe = p.Expression.Children[1]
			se = s.Expression.Children[1]
			stage = 1
		} else {
			pe = p.Expression
			se = s.Expression
		}
		if pe.Operator != BooleanValue || se.Operator != BooleanValue || pe.PipeStage != stage || se.PipeStage != stage || pe.Value == nil || se.Value == nil || pe.Value.Negated || pe.Value.Expression.Kind != ValueNot {
			t.Fatalf("ownership lost %s: %+v / %+v", query, pe, se)
		}
		cloned := generatedBooleanJSON(t, s)
		var ce *SemanticExpression
		if cloned.Sequence != nil {
			ce = cloned.Sequence.Steps[0].Subquery.Expression
		} else if len(cloned.Pipes) > 0 {
			ce = cloned.Expression.Children[1]
		} else {
			ce = cloned.Expression
		}
		if !reflect.DeepEqual(se.Value, ce.Value) {
			t.Fatalf("JSON changed value: %s", query)
		}
		pe.Value.Expression.Kind = ValueLiteral
		if se.Value.Expression.Kind != ValueNot || ce.Value.Expression.Kind != ValueNot {
			t.Fatalf("shared mutable value: %s", query)
		}
	}
}

func TestGroupedNotContextAndSameExtractionIsolation(t *testing.T) {
	q := `process where not (a in (null) and a == "yes")`
	p := ExtractConditionsContext(context.Background(), q)
	s := AnalyzeQueryContext(context.Background(), q)
	if !reflect.DeepEqual(p, ExtractConditions(q)) || !reflect.DeepEqual(s, AnalyzeQuery(q)) {
		t.Fatal("context APIs differ")
	}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var decoded ParseResult
	if err = json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	fromRaw, fromJSON := semanticFromExtraction(p), semanticFromExtraction(&decoded)
	if !reflect.DeepEqual(fromRaw.Expression, fromJSON.Expression) {
		t.Fatal("semantic conversion differs after JSON")
	}
	membership := func(v *ValueExpression) *ValueExpression { return v.Children[0].Children[0].Children[0] }
	pm, dm := membership(p.Expression.Value.Expression), membership(decoded.Expression.Value.Expression)
	rm, jm := membership(fromRaw.Expression.Value.Expression), membership(fromJSON.Expression.Value.Expression)
	pm.Children[0].FieldPath[0].Name = "changed"
	pm.Children[1].Literal.Kind = OperandString
	if dm.Children[0].FieldPath[0].Name != "a" || rm.Children[0].FieldPath[0].Name != "a" || jm.Children[1].Literal.Kind != OperandNull {
		t.Fatal("semantic/raw/JSON payload aliases")
	}
	rm.Children[0].FieldPath[0].Name = "other"
	rm.Children[1].Literal.Kind = OperandString
	if dm.Children[0].FieldPath[0].Name != "a" || jm.Children[0].FieldPath[0].Name != "a" || jm.Children[1].Literal.Kind != OperandNull {
		t.Fatal("semantic payload aliases another owner")
	}
}

// phaseWork measures the work spent before the expression builder, with the
// same stages as extraction. This lets the public failure happen inside the
// new NOT/Paren scan rather than during lexing or parsing.
type cancelAtCheckContext struct {
	context.Context
	calls, limit int
}

func (c *cancelAtCheckContext) Err() error {
	c.calls++
	if c.calls >= c.limit {
		return context.Canceled
	}
	return nil
}

func groupedNotPreBuilderWork(t *testing.T, query string, ctx context.Context) int {
	t.Helper()
	b := newParseBudget(ctx)
	b.check(0)
	b.check(2 * len(query))
	normalized := normalizeQueryWithBudget(query, b)
	b.check(0)
	completeness := newParseCompleteness()
	ast, _, _ := parseTolerantWithBudget(normalized, b, completeness)
	result := &ParseResult{Conditions: []Condition{}}
	ex := newExtractorWithBudget(result, b)
	ex.completeness = completeness
	ex.extractQuery(ast)
	return maxParseWork - b.work
}

func TestLeadingNotBuilderBudgetAndCancellation(t *testing.T) {
	for _, tail := range []string{`(a == "yes" and b == "yes")`, `a == "yes"`} {
		query := `process where ` + strings.Repeat("not (", 8) + tail + strings.Repeat(")", 8)
		counter := &cancelAtCheckContext{Context: context.Background(), limit: 1 << 30}
		pre := groupedNotPreBuilderWork(t, query, counter)
		b := newParseBudget(context.Background())
		b.work = pre + 4
		p := extractWithBudget(query, b)
		if len(p.Errors) == 0 || !p.ExpressionIncomplete || p.Expression != nil || len(p.Conditions) != 0 || len(p.Fields) != 0 || !strings.Contains(p.Errors[0], ErrResourceLimit.Error()) {
			t.Fatalf("budget failure leaked model: %+v", p)
		}
		lateCancel := &cancelAtCheckContext{Context: context.Background(), limit: counter.calls + 4}
		p = extractWithBudget(query, newParseBudget(lateCancel))
		if len(p.Errors) == 0 || !strings.Contains(p.Errors[0], context.Canceled.Error()) || !p.ExpressionIncomplete || p.Expression != nil || len(p.Conditions) != 0 || len(p.Fields) != 0 || lateCancel.calls != lateCancel.limit {
			t.Fatalf("late cancellation leaked model: %+v calls=%d limit=%d", p, lateCancel.calls, lateCancel.limit)
		}
		ast, err := ParseExpression(strings.TrimPrefix(query, "process where "))
		if err != nil {
			t.Fatal(err)
		}
		for _, cancel := range []bool{false, true} {
			ctx, stop := context.WithCancel(context.Background())
			if cancel {
				stop()
			}
			budget := newParseBudget(ctx)
			if !cancel {
				budget.work = 4
			}
			func() {
				defer func() {
					x := recover()
					a, ok := x.(parseAbort)
					if !ok || (!cancel && !errors.Is(a.err, ErrResourceLimit)) || (cancel && !errors.Is(a.err, context.Canceled)) {
						t.Errorf("builder abort: %v", x)
					}
				}()
				(&eqlExpressionBuilder{budget: budget}).expr(ast, false)
			}()
			stop()
		}
		ctx, stop := context.WithCancel(context.Background())
		stop()
		if s := AnalyzeQueryContext(ctx, query); len(s.Errors) == 0 || s.Expression != nil || len(s.Conditions) != 0 {
			t.Fatalf("canceled semantic leaked: %+v", s)
		}
	}
}
