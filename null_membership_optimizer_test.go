package eql

import (
	"reflect"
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
				for _, pair := range []struct {
					p *ParseResult
					s *SemanticQuery
				}{{p, s}, {generatedBooleanJSON(t, p), generatedBooleanJSON(t, s)}} {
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
