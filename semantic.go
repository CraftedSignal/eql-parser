package eql

import (
	"context"
	"fmt"
)

// SemanticQuery is the parser-owned semantic view of an EQL query.
// It resolves parser output into stable condition-bearing nodes so callers do
// not need to understand parser internals or condition indexes.
type SemanticQuery struct {
	// EventCategoryAny describes a root event filter, not the aggregate correlation query.
	EventCategoryAny bool `json:"event_category_any,omitempty"`
	// TrailingCallCommaUsed records a complete, undamaged nonempty call with a legacy trailing comma. False is inconclusive.
	TrailingCallCommaUsed bool                `json:"trailing_call_comma_used,omitempty"`
	Conditions            []Condition         `json:"conditions,omitempty"`
	ExpressionIncomplete  bool                `json:"expression_incomplete,omitempty"`
	Expression            *SemanticExpression `json:"expression,omitempty"`
	EventCategories       []string            `json:"event_categories,omitempty"`
	Sequence              *SemanticSequence   `json:"sequence,omitempty"`
	Pipes                 []PipeInfo          `json:"pipes,omitempty"`
	Commands              []string            `json:"commands,omitempty"`
	Fields                []string            `json:"fields,omitempty"`
	BodyFields            []string            `json:"body_fields,omitempty"`
	JoinKeys              []string            `json:"join_keys,omitempty"`
	Errors                []string            `json:"errors,omitempty"`
}

// SemanticExpression preserves cross-stage predicate grouping, not pipeline
// execution. PipeStage on leaves identifies ordered downstream filter stages.
// It points directly at
// semantic conditions instead of parser-internal condition indexes.
type SemanticExpression struct {
	// PipeStage is the 1-based ordered pipe index on filter leaves; zero is a body predicate.
	PipeStage int                   `json:"pipe_stage,omitempty"`
	Operator  BooleanOperator       `json:"operator"`
	Condition *Condition            `json:"condition,omitempty"`
	Children  []*SemanticExpression `json:"children,omitempty"`
	Scalar    *ScalarPredicate      `json:"scalar,omitempty"`
	Value     *ValuePredicate       `json:"value,omitempty"`
}

// SemanticSequence is the parser-owned semantic view of EQL sequence, join,
// and sample correlation metadata.
type SemanticSequence struct {
	Kind      string                 `json:"kind"`
	MaxSpan   string                 `json:"max_span,omitempty"`
	MaxSpanMS int64                  `json:"max_span_ms,omitempty"`
	ByFields  []string               `json:"by_fields,omitempty"`
	ByKeys    []CorrelationKey       `json:"by_keys,omitempty"`
	Steps     []SemanticSequenceStep `json:"steps"`
	Until     *SemanticSequenceStep  `json:"until,omitempty"`
}

// SemanticSequenceStep is one normalized term in an EQL correlation query.
// Runs carries multiplicity; the semantic Boolean tree is only a predicate
// projection, not an evaluator of temporal ordering or repeated occurrences.
type SemanticSequenceStep struct {
	EventCategoryAny bool             `json:"event_category_any,omitempty"`
	EventCategory    string           `json:"event_category"`
	ByFields         []string         `json:"by_fields,omitempty"`
	ByKeys           []CorrelationKey `json:"by_keys,omitempty"`
	Runs             int              `json:"runs,omitempty"`
	Missing          bool             `json:"missing,omitempty"`
	// ConditionCount counts flat condition records emitted for this term before
	// OR-alternative merging. It does not index final Subquery.Conditions.
	ConditionCount int            `json:"condition_count"`
	Subquery       *SemanticQuery `json:"subquery,omitempty"`
}

// AnalyzeQuery parses an EQL query and returns the parser-owned semantic model.
func AnalyzeQuery(query string) *SemanticQuery {
	return AnalyzeQueryContext(context.Background(), query)
}

// AnalyzeQueryContext shares one cooperative deadline and resource budget
// across extraction, semantic expressions, and sequence-subquery conversion.
func AnalyzeQueryContext(ctx context.Context, query string) *SemanticQuery {
	ctx, cancel := context.WithTimeout(ctx, MaxParseTime)
	defer cancel()
	return analyzeWithBudget(query, newParseBudget(ctx))
}

func analyzeWithBudget(query string, budget *parseBudget) (semantic *SemanticQuery) {
	defer func() {
		if value := recover(); value != nil {
			semantic = &SemanticQuery{ExpressionIncomplete: true, Errors: []string{recoveredParseError(value).Error()}}
		}
	}()
	result := extractWithBudget(query, budget)
	semantic = semanticFromExtractionWithBudget(result, budget)
	budget.check(0)
	return semantic
}

// semanticFromExtraction normalizes parser extraction output into the
// parser-owned semantic model.
func semanticFromExtraction(result *ParseResult) *SemanticQuery {
	return semanticFromExtractionWithBudget(result, nil)
}

func semanticFromExtractionWithBudget(result *ParseResult, budget *parseBudget) *SemanticQuery {
	budget.node()
	if result == nil {
		return nil
	}
	semantic := &SemanticQuery{
		ExpressionIncomplete:  result.ExpressionIncomplete,
		EventCategoryAny:      result.EventCategoryAny,
		TrailingCallCommaUsed: result.TrailingCallCommaUsed,
		Conditions:            cloneSemanticConditionsWithBudget(result.Conditions, budget),
		EventCategories:       cloneSemanticStringsWithBudget(result.EventCategories, budget),
		Sequence:              semanticSequenceFromParseSequenceWithBudget(result.Sequence, budget),
		Pipes:                 cloneSemanticPipesWithBudget(result.Pipes, budget),
		Commands:              cloneSemanticStringsWithBudget(result.Commands, budget),
		Fields:                cloneSemanticStringsWithBudget(result.Fields, budget),
		BodyFields:            cloneSemanticStringsWithBudget(result.BodyFields, budget),
		JoinKeys:              cloneSemanticStringsWithBudget(result.JoinKeys, budget),
		Errors:                cloneSemanticStringsWithBudget(result.Errors, budget),
	}
	if semantic.ExpressionIncomplete {
		return semantic
	}
	semantic.Expression = semanticExpressionFromParseExpressionWithBudget(result.Expression, semantic.Conditions, budget)
	if semantic.Sequence != nil {
		budget.node()
		semantic.Expression = combineSemanticExpressions(BooleanAnd, semanticSequenceExpressionWithBudget(semantic.Sequence, budget), semantic.Expression)
	} else if semantic.Expression == nil && !result.astExpression {
		semantic.Expression = semanticExpressionFromConditionsWithBudget(semantic.Conditions, budget)
	}
	return semantic
}

func semanticExpressionFromParseExpression(expression *ConditionExpression, conditions []Condition) *SemanticExpression {
	return semanticExpressionFromParseExpressionWithBudget(expression, conditions, nil)
}

func semanticExpressionFromParseExpressionWithBudget(expression *ConditionExpression, conditions []Condition, budget *parseBudget) *SemanticExpression {
	budget.node()
	if expression == nil {
		return nil
	}
	switch expression.Operator {
	case BooleanCondition:
		if expression.ConditionIndex < 0 || expression.ConditionIndex >= len(conditions) {
			return nil
		}
		condition := cloneConditionWithBudget(conditions[expression.ConditionIndex], budget)
		return &SemanticExpression{
			PipeStage: expression.PipeStage,
			Operator:  BooleanCondition,
			Condition: &condition,
		}
	case BooleanScalar:
		if expression.Scalar == nil {
			return nil
		}
		budget.addOutput(len(expression.Scalar.Syntax))
		scalar := *expression.Scalar
		return &SemanticExpression{PipeStage: expression.PipeStage, Operator: BooleanScalar, Scalar: &scalar}
	case BooleanValue:
		if expression.Value == nil || expression.Scalar != nil || len(expression.Children) != 0 || expression.ConditionIndex != 0 {
			valueExpressionFailure("invalid Boolean value leaf")
		}
		return &SemanticExpression{PipeStage: expression.PipeStage, Operator: BooleanValue, Value: cloneValuePredicate(expression.Value, budget)}
	case BooleanAnd, BooleanOr:
		converted := &SemanticExpression{PipeStage: expression.PipeStage, Operator: expression.Operator}
		for _, child := range expression.Children {
			budget.check(1)
			childExpression := semanticExpressionFromParseExpressionWithBudget(child, conditions, budget)
			if childExpression == nil {
				return nil
			}
			converted.Children = append(converted.Children, childExpression)
		}
		if len(converted.Children) == 0 {
			return nil
		}
		return converted
	default:
		panic(parseAbort{err: fmt.Errorf("unknown boolean operator %q", expression.Operator)})
	}
}

func semanticExpressionFromConditionsWithBudget(conditions []Condition, budget *parseBudget) *SemanticExpression {
	budget.node()
	if len(conditions) == 0 {
		return nil
	}
	var expression *SemanticExpression
	for index := range conditions {
		budget.node()
		condition := cloneConditionWithBudget(conditions[index], budget)
		leaf := &SemanticExpression{Operator: BooleanCondition, Condition: &condition}
		if expression == nil {
			expression = leaf
			continue
		}
		operator := BooleanAnd
		if conditions[index].LogicalOp == "OR" {
			operator = BooleanOr
		}
		budget.node()
		expression = combineSemanticExpressions(operator, expression, leaf)
	}
	return expression
}

func combineSemanticExpressions(operator BooleanOperator, left, right *SemanticExpression) *SemanticExpression {
	if left == nil {
		return right
	}
	if right == nil {
		return left
	}
	combined := left
	if left.Operator != operator || left.Condition != nil {
		combined = &SemanticExpression{Operator: operator, Children: []*SemanticExpression{left}}
	}
	if right.Operator == operator && right.Condition == nil {
		combined.Children = append(combined.Children, right.Children...)
	} else {
		combined.Children = append(combined.Children, right)
	}
	return combined
}

// semanticSequenceExpressionWithBudget builds a correlation's root tree: the
// AND of its positive steps' own trees, so each step keeps its grouping. A
// missing event or the final until term is excluded. Repeated-until positive
// terms have already been normalized into Steps; Runs carries multiplicity.
func semanticSequenceExpressionWithBudget(sequence *SemanticSequence, budget *parseBudget) *SemanticExpression {
	var expression *SemanticExpression
	for step := range sequence.Steps {
		budget.node()
		if sequence.Steps[step].Missing || sequence.Steps[step].Subquery == nil {
			continue
		}
		expression = combineSemanticExpressions(BooleanAnd, expression, semanticStepExpressionWithBudget(sequence.Steps[step].Subquery.Expression, step, budget))
	}
	return expression
}

// semanticStepExpressionWithBudget copies a step's tree; its condition leaves
// take the step index that the root Conditions carry.
func semanticStepExpressionWithBudget(expression *SemanticExpression, step int, budget *parseBudget) *SemanticExpression {
	budget.node()
	if expression == nil {
		return nil
	}
	copied := &SemanticExpression{PipeStage: expression.PipeStage, Operator: expression.Operator}
	if expression.Condition != nil {
		condition := cloneConditionWithBudget(*expression.Condition, budget)
		condition.SequenceStep = step
		copied.Condition = &condition
	}
	if expression.Scalar != nil {
		budget.addOutput(len(expression.Scalar.Syntax))
		scalar := *expression.Scalar
		copied.Scalar = &scalar
	}
	if expression.Operator == BooleanValue {
		if expression.Condition != nil || expression.Scalar != nil || len(expression.Children) != 0 {
			valueExpressionFailure("invalid semantic value leaf")
		}
		copied.Value = cloneValuePredicate(expression.Value, budget)
	}
	for _, child := range expression.Children {
		copied.Children = append(copied.Children, semanticStepExpressionWithBudget(child, step, budget))
	}
	return copied
}

func semanticSequenceFromParseSequenceWithBudget(sequence *SequenceInfo, budget *parseBudget) *SemanticSequence {
	budget.node()
	if sequence == nil {
		return nil
	}
	return &SemanticSequence{
		Kind:      sequence.Kind,
		MaxSpan:   sequence.MaxSpan,
		MaxSpanMS: sequence.MaxSpanMS,
		ByFields:  cloneSemanticStringsWithBudget(sequence.ByFields, budget),
		ByKeys:    cloneCorrelationKeysWithBudget(sequence.ByKeys, budget),
		Steps:     semanticSequenceStepsFromParseStepsWithBudget(sequence.Steps, budget),
		Until:     semanticSequenceStepFromParseStepWithBudget(sequence.Until, budget),
	}
}

func semanticSequenceStepsFromParseSteps(steps []SequenceStepInfo) []SemanticSequenceStep {
	return semanticSequenceStepsFromParseStepsWithBudget(steps, nil)
}

func semanticSequenceStepsFromParseStepsWithBudget(steps []SequenceStepInfo, budget *parseBudget) []SemanticSequenceStep {
	budget.check(1)
	if len(steps) == 0 {
		return nil
	}
	out := make([]SemanticSequenceStep, 0, len(steps))
	for i := range steps {
		out = append(out, *semanticSequenceStepFromParseStepWithBudget(&steps[i], budget))
	}
	return out
}

func semanticSequenceStepFromParseStep(step *SequenceStepInfo) *SemanticSequenceStep {
	return semanticSequenceStepFromParseStepWithBudget(step, nil)
}

func semanticSequenceStepFromParseStepWithBudget(step *SequenceStepInfo, budget *parseBudget) *SemanticSequenceStep {
	budget.node()
	if step == nil {
		return nil
	}
	return &SemanticSequenceStep{
		EventCategory:    step.EventCategory,
		EventCategoryAny: step.EventCategoryAny,
		ByFields:         cloneSemanticStringsWithBudget(step.ByFields, budget),
		ByKeys:           cloneCorrelationKeysWithBudget(step.ByKeys, budget),
		Runs:             step.Runs,
		Missing:          step.Missing,
		ConditionCount:   step.ConditionCount,
		Subquery:         semanticFromExtractionWithBudget(step.Subquery, budget),
	}
}

func cloneSemanticConditionsWithBudget(conditions []Condition, budget *parseBudget) []Condition {
	budget.check(1)
	if len(conditions) == 0 {
		return nil
	}
	out := make([]Condition, len(conditions))
	for i, condition := range conditions {
		budget.node()
		out[i] = cloneConditionWithBudget(condition, budget)
	}
	return out
}

func cloneConditionWithBudget(condition Condition, budget *parseBudget) Condition {
	budget.check(1)
	budget.addOutput(len(condition.Field) + len(condition.Operator) + len(condition.Value) + len(condition.EventCategory) + len(condition.LogicalOp) + len(condition.Function) + len(condition.Lineage))
	budget.addOutputExact(jsonTextBound(condition.PredicateSyntax, budget) + operandJSONBound(condition.RHS, budget))
	out := condition
	out.Alternatives = cloneSemanticStringsWithBudget(condition.Alternatives, budget)
	out.CoFields = cloneSemanticStringsWithBudget(condition.CoFields, budget)
	out.RHS = cloneOperand(condition.RHS, budget)
	return out
}

func cloneSemanticPipesWithBudget(pipes []PipeInfo, budget *parseBudget) []PipeInfo {
	budget.check(1)
	if len(pipes) == 0 {
		return nil
	}
	out := make([]PipeInfo, len(pipes))
	for i, pipe := range pipes {
		budget.addOutput(len(pipe.Name))
		out[i] = pipe
		out[i].Args = cloneSemanticStringsWithBudget(pipe.Args, budget)
	}
	return out
}

func cloneSemanticStringsWithBudget(values []string, budget *parseBudget) []string {
	budget.check(1)
	if len(values) == 0 {
		return nil
	}
	budget.check(len(values))
	bound := 16 * len(values)
	for _, value := range values {
		bound += jsonTextBound(value, budget)
	}
	budget.addOutputExact(bound)
	return append([]string(nil), values...)
}
