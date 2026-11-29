package eql

import (
	"context"
	"strings"
)

const helperPredicateItems = 4096
const helperPredicateBytes = 128 << 10
const helperPredicateDepth = 64

type predicateInspector struct {
	budget      *parseBudget
	text        int
	results     map[*ParseResult]bool
	expressions map[*ConditionExpression]bool
	values      map[*ValueExpression]bool
}

func newPredicateInspector(ctx context.Context) *predicateInspector {
	b := newParseBudget(ctx)
	b.work = 1 << 20
	b.tokens = helperPredicateItems
	b.nodes = helperPredicateItems
	return &predicateInspector{budget: b, text: helperPredicateBytes, results: map[*ParseResult]bool{}, expressions: map[*ConditionExpression]bool{}, values: map[*ValueExpression]bool{}}
}
func (p *predicateInspector) strings(text ...string) {
	for _, s := range text {
		p.budget.check(1)
		if len(s) > p.text {
			p.budget.fail("helper predicate text")
		}
		p.text -= len(s)
	}
}
func (p *predicateInspector) node(depth int) {
	p.budget.node()
	if depth > helperPredicateDepth {
		p.budget.fail("helper predicate depth")
	}
}

// One deadline, work/token/node allowance and text allowance cover all source
// reparsing and caller graphs. Unknown/malformed metadata cannot certify simple.
func hasComplexPredicates(r *ParseResult) (complex bool) {
	if r == nil {
		return false
	}
	defer func() {
		if recover() != nil {
			complex = true
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), MaxParseTime)
	defer cancel()
	return newPredicateInspector(ctx).result(r, 0)
}
func (p *predicateInspector) result(r *ParseResult, depth int) bool {
	p.node(depth)
	if r == nil || p.results[r] {
		return true
	}
	p.results[r] = true
	if len(r.Errors) > 0 || len(r.Conditions) > helperPredicateItems || len(r.Pipes) > helperPredicateItems {
		return true
	}
	for i := range r.Conditions {
		c := &r.Conditions[i]
		p.node(depth)
		p.strings(c.Operator, c.Function)
		if complexOperators[c.Operator] || c.Function != "" || len(c.Alternatives) > 0 {
			return true
		}
		switch c.Operator {
		case "==", "!=", "<", "<=", ">", ">=", "=":
		default:
			return true
		}
		if c.PredicateSyntax != "" {
			if p.source(c.PredicateSyntax, depth+1) {
				return true
			}
		}
		if c.RHS != nil && p.operand(c.RHS, depth+1) {
			return true
		}
	}
	if r.Expression != nil && p.expression(r.Expression, r.Conditions, depth+1) {
		return true
	}
	// Legacy JSON/constructed models may have no root expression or leaf-stage
	// metadata. Ordered filter Args still describe predicates; other pipe Args
	// (e.g. sort length(x)) are not WHERE predicates.
	for _, pipe := range r.Pipes {
		p.node(depth)
		p.strings(pipe.Name)
		if pipe.Name != "filter" {
			continue
		}
		if len(pipe.Args) == 0 || len(pipe.Args) > helperPredicateItems {
			return true
		}
		for _, arg := range pipe.Args {
			if p.source(arg, depth+1) {
				return true
			}
		}
	}
	if r.Sequence != nil {
		if len(r.Sequence.Steps) == 0 || len(r.Sequence.Steps) > helperPredicateItems {
			return true
		}
		for _, step := range r.Sequence.Steps {
			p.node(depth)
			if step.Subquery == nil || p.result(step.Subquery, depth+1) {
				return true
			}
		}
		if r.Sequence.Until != nil {
			if r.Sequence.Until.Subquery == nil || p.result(r.Sequence.Until.Subquery, depth+1) {
				return true
			}
		}
	}
	return false
}
func (p *predicateInspector) expression(e *ConditionExpression, conditions []Condition, depth int) bool {
	p.node(depth)
	if e == nil || p.expressions[e] {
		return true
	}
	p.expressions[e] = true
	switch e.Operator {
	case BooleanCondition:
		return e.ConditionIndex < 0 || e.ConditionIndex >= len(conditions) || e.Scalar != nil || e.Value != nil || len(e.Children) != 0
	case BooleanScalar:
		if e.Scalar == nil || e.Value != nil || len(e.Children) != 0 || e.ConditionIndex != 0 {
			return true
		}
		return p.source(e.Scalar.Syntax, depth+1)
	case BooleanValue:
		if e.Value == nil || e.Scalar != nil || len(e.Children) != 0 || e.ConditionIndex != 0 {
			return true
		}
		return p.value(e.Value.Expression, depth+1)
	case BooleanAnd, BooleanOr:
		if e.ConditionIndex != 0 || len(e.Children) < 2 || len(e.Children) > helperPredicateItems || e.Scalar != nil || e.Value != nil {
			return true
		}
		for _, child := range e.Children {
			if p.expression(child, conditions, depth+1) {
				return true
			}
		}
		return false
	default:
		return true
	}
}
func (p *predicateInspector) value(v *ValueExpression, depth int) bool {
	p.node(depth)
	if v == nil || p.values[v] || len(v.Children) > helperPredicateItems || len(v.FieldPath) > helperPredicateItems {
		return true
	}
	p.values[v] = true
	validateValueExpressionNode(v, p.budget)
	p.strings(v.Operator, v.Name)
	switch v.Kind {
	case ValueCall, ValueMembership, ValuePattern, ValueRelationship:
		return true
	}
	if v.Literal != nil {
		p.strings(v.Literal.Text)
	}
	for _, segment := range v.FieldPath {
		p.node(depth)
		p.strings(segment.Name)
	}
	for _, child := range v.Children {
		if p.value(child, depth+1) {
			return true
		}
	}
	return false
}
func (p *predicateInspector) operand(o *Operand, depth int) bool {
	p.node(depth)
	if o == nil {
		return true
	}
	p.strings(string(o.Kind))
	switch o.Kind {
	case OperandExpression:
		if len(o.Items) != 0 || o.Optional {
			return true
		}
		return p.source(o.Text, depth+1)
	case OperandList:
		return true
	case OperandString, OperandNumber, OperandBool, OperandNull, OperandField:
		p.strings(o.Text)
		return len(o.Items) != 0 || (o.Optional && o.Kind != OperandField)
	default:
		return true
	}
}
func (p *predicateInspector) source(text string, depth int) bool {
	p.node(depth)
	p.strings(text)
	if text == "" {
		return true
	}
	// Parse canonical syntax as syntax only. The same budget is shared across
	// every opaque atom and legacy filter, never refreshed per expression.
	lex := newLexerWithBudget(text, p.budget)
	parser := &parser{toks: lex.tokens, errs: lex.errs, budget: p.budget}
	expression := parser.parseExpression()
	if len(parser.errs) > 0 || parser.cur().Type != TokenEOF {
		return true
	}
	return p.ast(expression, depth+1)
}
func (p *predicateInspector) ast(e Expr, depth int) bool {
	p.node(depth)
	switch n := e.(type) {
	case *Call, *InExpr, *PatternExpr, *Lineage:
		return true
	case *Binary:
		if n == nil {
			return true
		}
		return p.ast(n.L, depth+1) || p.ast(n.R, depth+1)
	case *Not:
		if n == nil {
			return true
		}
		return p.ast(n.X, depth+1)
	case *Paren:
		if n == nil {
			return true
		}
		return p.ast(n.X, depth+1)
	case *Unary:
		if n == nil {
			return true
		}
		return p.ast(n.X, depth+1)
	case *Literal:
		return n == nil
	case *Field:
		return n == nil
	default:
		return true
	}
}

// Provider identity is case-sensitive, unlike the historical event-code alias
// heuristic. Only positive literal/glob/list hints on these canonical fields
// can change its Windows/Sysmon family; unrelated values and regex cannot.
func sysmonProviderHint(c Condition, p *predicateInspector) bool {
	switch c.Field {
	case "event.provider", "winlog.provider_name", "provider", "event.module":
	default:
		return false
	}
	if c.Negated || c.ValueIsField || c.Function != "" {
		return false
	}
	switch c.Operator {
	case "==", "=", ":", "like", "in":
	default:
		return false
	}
	if len(c.Alternatives) > helperPredicateItems {
		p.budget.fail("provider alternatives")
	}
	hint := func(value string) bool {
		p.node(0)
		p.strings(value)
		p.budget.check(len(value))
		return strings.Contains(strings.ToLower(value), "sysmon")
	}
	if c.RHS == nil {
		if !hint(c.Value) {
			return false
		}
	} else {
		switch c.RHS.Kind {
		case OperandString:
			if c.RHS.Optional || len(c.RHS.Items) != 0 || !hint(c.RHS.Text) {
				return false
			}
		case OperandList:
			if (c.Operator == "==" || c.Operator == "=") && len(c.Alternatives) != len(c.RHS.Items) {
				return false
			}
			if c.RHS.Optional || len(c.RHS.Items) == 0 {
				return false
			}
			if len(c.RHS.Items) > helperPredicateItems {
				p.budget.fail("provider operands")
			}
			for _, o := range c.RHS.Items {
				if o.Kind != OperandString || o.Optional || len(o.Items) != 0 || !hint(o.Text) {
					return false
				}
			}
		default:
			return false
		}
	}
	for _, v := range c.Alternatives {
		if !hint(v) {
			return false
		}
	}
	return true
}

func eventTypeHeuristic(r *ParseResult) (eventType string) {
	if r == nil {
		return ""
	}
	defer func() {
		if recover() != nil {
			eventType = ""
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), MaxParseTime)
	defer cancel()
	p := newPredicateInspector(ctx)
	if len(r.Conditions) > helperPredicateItems {
		return ""
	}
	code := ""
	var selected Condition
	for _, c := range r.Conditions {
		p.node(0)
		p.strings(c.Field, c.Operator, c.Value, c.Function, c.EventCategory, c.Lineage)
		if !c.Negated && eventCodeFields[strings.ToLower(c.Field)] && c.Value != "" {
			switch c.Operator {
			case "==", ":", "in", "=":
				code, selected = c.Value, c
			}
		}
		if code != "" {
			break
		}
	}
	sysmon := false
	for _, c := range r.Conditions {
		p.node(0)
		p.strings(c.Field, c.Operator, c.Value, c.Function, c.EventCategory, c.Lineage)
		if c.Negated {
			continue
		}

		if c.PipeStage == selected.PipeStage && c.SequenceStep == selected.SequenceStep &&
			c.FromMissing == selected.FromMissing && c.FromUntil == selected.FromUntil &&
			c.EventCategory == selected.EventCategory && c.EventCategoryAny == selected.EventCategoryAny &&
			c.Lineage == selected.Lineage && sysmonProviderHint(c, p) {
			sysmon = true
		}
	}
	if code == "" {
		return ""
	}
	if sysmon {
		return "sysmon_" + code
	}
	return "windows_" + code
}
