package eql

import (
	"reflect"
	"testing"
)

func TestExpressionPreservesNegatedPairwiseOr(t *testing.T) {
	result := ExtractConditions(`ProcessRollup2 where not (((process.command_line : "*whoami*" and image : "*cmd.exe") or (process.command_line : "*whoami*" and parent_image : "*winword.exe") or (image : "*cmd.exe" and parent_image : "*winword.exe")))`)
	requireNoErrors(t, result)

	if result.Expression == nil {
		t.Fatalf("expected expression, got nil with conditions %#v", result.Conditions)
	}
	v := result.Expression.Value
	field := func(names ...string) *ValueExpression {
		var path []ValueFieldSegment
		for _, name := range names {
			path = append(path, ValueFieldSegment{Name: name})
		}
		return &ValueExpression{Kind: ValueField, FieldPath: path}
	}
	pattern := func(f *ValueExpression, text string) *ValueExpression {
		return &ValueExpression{Kind: ValuePattern, Operator: ":", Children: []*ValueExpression{f, {Kind: ValueLiteral, Literal: &Operand{Kind: OperandString, Text: text}}}}
	}
	group := func(e *ValueExpression) *ValueExpression {
		return &ValueExpression{Kind: ValueGroup, Children: []*ValueExpression{e}}
	}
	binary := func(op string, a, b *ValueExpression) *ValueExpression {
		return &ValueExpression{Kind: ValueBinary, Operator: op, Children: []*ValueExpression{a, b}}
	}
	command := func() *ValueExpression { return pattern(field("process", "command_line"), "*whoami*") }
	image := func() *ValueExpression { return pattern(field("image"), "*cmd.exe") }
	parent := func() *ValueExpression { return pattern(field("parent_image"), "*winword.exe") }
	want := &ValueExpression{Kind: ValueNot, Children: []*ValueExpression{group(group(binary("or", binary("or", group(binary("and", command(), image())), group(binary("and", command(), parent()))), group(binary("and", image(), parent())))))}}
	if result.Expression.Operator != BooleanValue || v == nil || v.Negated || !reflect.DeepEqual(v.Expression, want) || len(result.Conditions) != 6 {
		t.Fatalf("expected authored grouped NOT, got %#v", result.Expression)
	}
	for i, condition := range result.Conditions {
		if !condition.Negated {
			t.Fatalf("condition %d should remain negated in flat output: %#v", i, result.Conditions)
		}
	}
}

func TestExpressionPreservesNegatedSameFieldOr(t *testing.T) {
	result := ExtractConditions(`process where not (process.command_line : "*whoami*") or not (process.command_line : "*/priv*")`)
	requireNoErrors(t, result)
	if result.Expression == nil {
		t.Fatalf("expected expression, got nil conditions %#v errors %v", result.Conditions, result.Errors)
	}
	if result.Expression.Operator != BooleanOr || len(result.Expression.Children) != 2 {
		t.Fatalf("expected OR over two negated leaves, got %#v", result.Expression)
	}
	if len(result.Conditions) != 2 {
		t.Fatalf("expected two separate negated conditions, got %#v", result.Conditions)
	}
	for _, condition := range result.Conditions {
		if !condition.Negated || len(condition.Alternatives) != 0 {
			t.Fatalf("negated OR leaves must not merge into alternatives: %#v", result.Conditions)
		}
	}
}
