package eql

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// MaxParseTime supplies a cooperative deadline for extraction and semantic
// analysis. Checks run throughout lexing, parsing, and tree traversal, and
// before/after bounded normalization and rendering; this is not hard preemption.
var MaxParseTime = 5 * time.Second

// Condition is one field predicate extracted from an EQL query.
type Condition struct {
	EventCategoryAny bool     `json:"event_category_any,omitempty"` // true only for the unrestricted any keyword, never literal "any"
	Field            string   `json:"field"`
	Operator         string   `json:"operator"` // "==", "!=", "<", "<=", ">", ">=", ":", "like", "regex", "in", or a function name ("wildcard", "cidrmatch", ...)
	Value            string   `json:"value"`
	Negated          bool     `json:"negated"`
	CaseInsensitive  bool     `json:"case_insensitive,omitempty"` // : operator, ~ variants
	LogicalOp        string   `json:"logical_op"`                 // "AND" or "OR" connecting to the previous condition
	Alternatives     []string `json:"alternatives,omitempty"`     // all values for list operators and merged same-field ORs
	EventCategory    string   `json:"event_category,omitempty"`   // category of the event filter this came from ("any" or "" for bare)
	SequenceStep     int      `json:"sequence_step"`              // 0-based step index; 0 for non-sequence queries
	FromUntil        bool     `json:"from_until,omitempty"`       // condition came from an until clause
	FromMissing      bool     `json:"from_missing,omitempty"`     // condition came from a ![ missing-event clause
	PipeStage        int      `json:"pipe_stage"`                 // 0 = main query, N = Nth pipe (1-based, filter pipes)
	IsOptional       bool     `json:"is_optional,omitempty"`      // field carried the ? optional marker
	Function         string   `json:"function,omitempty"`         // function wrapping the field, e.g. "length" in length(f) > 5
	ValueIsField     bool     `json:"value_is_field,omitempty"`   // Value names another field (field-to-field comparison)
	CoFields         []string `json:"co_fields,omitempty"`        // other fields in the same predicate (e.g. b in "a + b > 10" or stringContains(a,b))
	Lineage          string   `json:"lineage,omitempty"`          // "child", "descendant", "event" for legacy lineage subqueries
	RHS              *Operand `json:"rhs,omitempty"`              // typed normalized value side, when known
	PredicateSyntax  string   `json:"predicate_syntax,omitempty"` // complete canonical atomic predicate
}

// SequenceStepInfo describes a normalized term of a sequence/join/sample.
// A repeated until can add a positive term; Parse retains authored placement.
// Subquery holds a self-contained recursive extraction of the step's event
// filter (`[category where ...]`), the EQL analog of a join subsearch — its
// conditions are step-relative (SequenceStep 0) and independently inspectable.
type SequenceStepInfo struct {
	EventCategoryAny bool             `json:"event_category_any,omitempty"`
	EventCategory    string           `json:"event_category"`
	ByFields         []string         `json:"by_fields,omitempty"`
	ByKeys           []CorrelationKey `json:"by_keys,omitempty"`
	Runs             int              `json:"runs,omitempty"`
	Missing          bool             `json:"missing,omitempty"`
	// ConditionCount counts flat condition records emitted for this term before
	// OR-alternative merging. It does not index final Subquery.Conditions.
	ConditionCount int          `json:"condition_count"`
	Subquery       *ParseResult `json:"subquery,omitempty"`
}

// SequenceInfo describes the correlation structure of a sequence, join, or
// sample query — the EQL analog of join metadata in the other parsers.
type SequenceInfo struct {
	Kind      string             `json:"kind"` // "sequence", "join", "sample"
	MaxSpan   string             `json:"max_span,omitempty"`
	MaxSpanMS int64              `json:"max_span_ms,omitempty"`
	ByFields  []string           `json:"by_fields,omitempty"` // global join keys
	ByKeys    []CorrelationKey   `json:"by_keys,omitempty"`
	Steps     []SequenceStepInfo `json:"steps"`
	Until     *SequenceStepInfo  `json:"until,omitempty"`
}

// PipeInfo is one post-processing pipe with rendered arguments.
type PipeInfo struct {
	Name string   `json:"name"`
	Args []string `json:"args,omitempty"`
}

// ParseResult contains everything extracted from a query.
type ParseResult struct {
	// EventCategoryAny describes a root event filter; correlation terms carry their own flag.
	EventCategoryAny bool `json:"event_category_any,omitempty"`
	// TrailingCallCommaUsed records a complete, undamaged nonempty call with a legacy trailing comma. False is inconclusive.
	TrailingCallCommaUsed bool                 `json:"trailing_call_comma_used,omitempty"`
	Conditions            []Condition          `json:"conditions"`
	ExpressionIncomplete  bool                 `json:"expression_incomplete,omitempty"`
	Expression            *ConditionExpression `json:"expression,omitempty"`
	EventCategories       []string             `json:"event_categories,omitempty"` // unique categories in source order
	Sequence              *SequenceInfo        `json:"sequence,omitempty"`         // set for sequence/join/sample queries
	Pipes                 []PipeInfo           `json:"pipes,omitempty"`
	Commands              []string             `json:"commands,omitempty"`    // construct kind + pipe names, in order
	Fields                []string             `json:"fields,omitempty"`      // every field referenced anywhere (source order, deduped)
	BodyFields            []string             `json:"body_fields,omitempty"` // fields referenced in a single event body, excluding pipes
	JoinKeys              []string             `json:"join_keys,omitempty"`   // every by-clause field (global + per-step)
	Errors                []string             `json:"errors,omitempty"`
	astExpression         bool
	pipeFields            []pipeFieldInventory
}

// pipeFieldInventory is trusted only while its public descriptor still matches.
// A known record with no fields is distinct from missing (e.g. JSON) metadata.
type pipeFieldInventory struct {
	known  bool
	name   string
	args   []string
	fields []string
}

// FieldUsage classifies how a field participates in a query.
type FieldUsage struct {
	IsJoinKey bool  `json:"is_join_key"`
	Steps     []int `json:"steps,omitempty"` // sequence steps referencing the field
	InPipes   bool  `json:"in_pipes"`
	InUntil   bool  `json:"in_until"`
}

// ExtractConditions synchronously extracts an EQL query with a cooperative
// MaxParseTime deadline and per-call resource limits.
// Resource-limit or cancellation failures return no partial conditions.
func ExtractConditions(query string) *ParseResult {
	return ExtractConditionsContext(context.Background(), query)
}

// ExtractConditionsContext supports caller cancellation. All phases share a
// deadline and resource budget; no background parse survives the return.
func ExtractConditionsContext(ctx context.Context, query string) *ParseResult {
	ctx, cancel := context.WithTimeout(ctx, MaxParseTime)
	defer cancel()
	return extractWithBudget(query, newParseBudget(ctx))
}

func extractWithBudget(query string, budget *parseBudget) (res *ParseResult) {
	defer func() {
		if value := recover(); value != nil {
			message := fmt.Sprintf("parser panic: %v", value)
			if aborted, ok := value.(parseAbort); ok {
				message = aborted.err.Error()
			}
			res = &ParseResult{Conditions: []Condition{}, Errors: []string{message}, ExpressionIncomplete: true}
		}
	}()
	budget.check(0)
	res = &ParseResult{Conditions: []Condition{}}
	if len(query) > MaxInputSize {
		res.ExpressionIncomplete = true
		res.Errors = []string{ErrInputTooLarge.Error()}
		return res
	}
	if !utf8.ValidString(query) {
		res.ExpressionIncomplete = true
		res.Errors = []string{ErrInvalidUTF8.Error()}
		return res
	}
	// Normalization has a fixed number of linear passes over bounded text.
	budget.check(2 * len(query))
	normalized := normalizeQueryWithBudget(query, budget)
	budget.check(0)
	if strings.TrimSpace(normalized) == "" {
		res.ExpressionIncomplete = true
		res.Errors = []string{ErrEmptyQuery.Error()}
		return res
	}
	completeness := newParseCompleteness()
	ast, errs, _ := parseTolerantWithBudget(normalized, budget, completeness)
	res.Errors = errs
	res.ExpressionIncomplete = ast == nil || completeness.incomplete
	res.TrailingCallCommaUsed = completeness.trailingCallCommaUsed
	ex := newExtractorWithBudget(res, budget)
	ex.completeness = completeness
	ex.extractQuery(ast)
	rawConditions := res.Conditions
	res.astExpression = ast != nil
	var rawExpression *ConditionExpression
	if !res.ExpressionIncomplete {
		rawExpression = buildConditionExpressionWithBudget(ast, rawConditions, budget, ex.leaves)
	}
	var conditionIndexMap []int
	res.Conditions, conditionIndexMap = mergeOrAlternativesWithIndexMapBudget(res.Conditions, budget, ex.mergeGroups)
	if !res.ExpressionIncomplete {
		res.Expression = remapConditionExpressionWithBudget(rawExpression, conditionIndexMap, budget)
	}
	budget.check(0)
	return res
}

// newExtractor builds a walker that accumulates into res.
func newExtractor(res *ParseResult) *extractor {
	return newExtractorWithBudget(res, nil)
}

func newExtractorWithBudget(res *ParseResult, budget *parseBudget) *extractor {
	return &extractor{
		budget:    budget,
		leaves:    map[Expr]conditionRange{},
		res:       res,
		fieldSeen: map[string]struct{}{},
		joinSeen:  map[string]struct{}{},
		catSeen:   map[string]struct{}{},
	}
}

// extractSubquery runs a fresh, self-contained extraction over a single event
// filter, returning its own ParseResult. Conditions are step-relative
// (SequenceStep 0). Used to populate SequenceStepInfo.Subquery so consumers
// can recurse into correlation terms the way they would a join subsearch.
func extractSubquery(e *EventQuery) *ParseResult {
	return extractSubqueryWithBudget(e, nil)
}

func extractSubqueryWithBudget(e *EventQuery, budget *parseBudget, metadata ...*parseCompleteness) *ParseResult {
	sub := &ParseResult{Conditions: []Condition{}}
	if e == nil {
		return sub
	}
	var completeness *parseCompleteness
	if len(metadata) > 0 {
		completeness = metadata[0]
	}
	if completeness != nil {
		sub.Errors = cloneSemanticStringsWithBudget(completeness.events[e], budget)
		sub.ExpressionIncomplete = len(sub.Errors) > 0
	}
	sub.EventCategoryAny = e.CategoryAny
	ex := newExtractorWithBudget(sub, budget)
	ex.completeness = completeness
	ex.enterEventQuery(e, 0, false, false, "")
	sub.BodyFields = cloneSemanticStringsWithBudget(sub.Fields, budget)
	sub.astExpression = true
	var rawExpression *ConditionExpression
	if !sub.ExpressionIncomplete {
		rawExpression = buildConditionExpressionWithBudget(&Query{Body: e}, sub.Conditions, budget, ex.leaves)
	}
	var indexMap []int
	sub.Conditions, indexMap = mergeOrAlternativesWithIndexMapBudget(sub.Conditions, budget, ex.mergeGroups)
	if !sub.ExpressionIncomplete {
		sub.Expression = remapConditionExpressionWithBudget(rawExpression, indexMap, budget)
	}
	return sub
}

// extractor walks the AST accumulating results. Context fields describe
// where in the query the walk currently is.
type extractor struct {
	completeness *parseCompleteness
	budget       *parseBudget
	res          *ParseResult

	categoryAny bool
	category    string
	step        int
	fromUntil   bool
	missing     bool
	pipeStage   int
	lineage     string
	negated     bool
	logicalOp   string // connective for the next emitted condition

	mergeGroup     int
	nextMergeGroup int
	mergeGroups    []int
	leaves         map[Expr]conditionRange
	atom           Expr

	fieldSeen map[string]struct{}
	joinSeen  map[string]struct{}
	catSeen   map[string]struct{}
}

func (ex *extractor) extractQuery(q *Query) {
	ex.budget.check(1)
	if q == nil {
		return
	}
	switch body := q.Body.(type) {
	case *EventQuery:
		ex.res.EventCategoryAny = body.CategoryAny
		ex.enterEventQuery(body, 0, false, false, "")
		ex.res.BodyFields = cloneSemanticStringsWithBudget(ex.res.Fields, ex.budget)
	case *Sequence:
		ex.extractSequence(body)
	}

	for i, p := range q.Pipes {
		info := PipeInfo{Name: p.Name}
		fields := pipeFieldInventory{known: true, name: p.Name}
		for _, a := range p.Args {
			text := ExprString(a)
			ex.budget.addOutput(len(text))
			info.Args = append(info.Args, text)
			ex.collectFields(a, &fields)
		}
		// Reserve the private record and Args backing before retaining snapshots.
		ex.budget.addOutput(0)
		for range info.Args {
			ex.budget.addOutput(0)
		}
		fields.args = slices.Clone(info.Args)
		ex.res.pipeFields = append(ex.res.pipeFields, fields)
		ex.res.Pipes = append(ex.res.Pipes, info)
		ex.budget.addOutput(len(p.Name))
		ex.res.Commands = append(ex.res.Commands, p.Name)

		if p.Name == "filter" && len(p.Args) > 0 {
			ex.pipeStage = i + 1
			ex.category = ""
			ex.step = 0
			ex.logicalOp = ""
			for _, a := range p.Args {
				ex.walkExpr(a)
			}
			ex.pipeStage = 0
		}
	}
}

func (ex *extractor) enterEventQuery(e *EventQuery, step int, fromUntil, missing bool, seedOp string) {
	ex.budget.check(1)
	if e == nil {
		return
	}
	cat := e.Category
	if e.CategoryAny {
		cat = "any"
	}
	if cat != "" {
		if _, ok := ex.catSeen[cat]; !ok {
			ex.budget.addOutput(len(cat))
			ex.catSeen[cat] = struct{}{}
			ex.res.EventCategories = append(ex.res.EventCategories, cat)
		}
	}
	prevAny := ex.categoryAny
	ex.categoryAny = e.CategoryAny
	prevCat, prevStep, prevUntil, prevMissing := ex.category, ex.step, ex.fromUntil, ex.missing
	ex.category, ex.step, ex.fromUntil, ex.missing = cat, step, fromUntil, missing
	ex.logicalOp = seedOp
	if e.Where != nil {
		ex.collectFields(e.Where, nil)
		ex.walkExpr(e.Where)
	}
	ex.categoryAny = prevAny
	ex.category, ex.step, ex.fromUntil, ex.missing = prevCat, prevStep, prevUntil, prevMissing
}

func (ex *extractor) extractSequence(s *Sequence) {
	ex.budget.check(1)
	if s == nil {
		return
	}
	info := &SequenceInfo{Kind: string(s.Kind), MaxSpan: s.MaxSpan}
	if ms, ok := MaxSpanDuration(s.MaxSpan); ok {
		info.MaxSpanMS = ms
	}
	ex.budget.addOutput(len(string(s.Kind)) + len(s.MaxSpan))
	ex.res.Commands = append(ex.res.Commands, string(s.Kind))

	for _, by := range s.By {
		info.ByKeys = append(info.ByKeys, correlationKeyFromExpr(by, ex.budget))
		info.ByFields = append(info.ByFields, ex.registerJoinKey(by)...)
	}

	for i, st := range s.Steps {
		info.Steps = append(info.Steps, ex.extractSequenceTerm(st, i, false, st.Runs))
	}

	if s.Until != nil {
		untilRuns := 0 // Preserve the existing absent/explicit-one convention.
		// Elastic expands repeated terms before taking the final term as until.
		// Keep repetition compact, without mutating the authored AST. The
		// repeated copy retains its missing-event role when UNTIL is missing.
		if len(ex.res.Errors) == 0 && s.Kind == KindSequence &&
			s.Until.Query != nil && s.Until.Runs >= 2 && s.Until.Runs <= 100 {
			ex.budget.check(len(s.Until.WithKey))
			if strings.EqualFold(s.Until.WithKey, "runs") {
				info.Steps = append(info.Steps, ex.extractSequenceTerm(s.Until, len(info.Steps), false, s.Until.Runs-1))
				untilRuns = 1
			}
		}
		untilInfo := ex.extractSequenceTerm(s.Until, len(info.Steps), true, untilRuns)
		info.Until = &untilInfo
	}

	ex.res.Sequence = info
}

// extractSequenceTerm gives each normalized term its own subquery and keys.
// runs is explicit so normalization never edits the parser-owned AST.
func (ex *extractor) extractSequenceTerm(st *SequenceStep, index int, fromUntil bool, runs int) SequenceStepInfo {
	category := ""
	if st.Query != nil {
		category = st.Query.Category
		if st.Query.CategoryAny {
			category = "any"
		}
	}
	// Keep the ordinary positive-term charge before nested materialization or
	// append, including the new positive copy. Final until descriptors retain
	// their historical accounting; all nested work shares the request budget.
	if !fromUntil {
		ex.budget.addOutput(len(category))
	}
	info := SequenceStepInfo{Missing: st.Missing, Runs: runs, EventCategory: category}
	if st.Query != nil {
		info.EventCategoryAny = st.Query.CategoryAny
	}
	for _, by := range st.By {
		info.ByKeys = append(info.ByKeys, correlationKeyFromExpr(by, ex.budget))
		info.ByFields = append(info.ByFields, ex.registerJoinKey(by)...)
	}
	before := len(ex.res.Conditions)
	if st.Query != nil {
		// Preserve existing malformed-until partial-result context: an until
		// descriptor may be Missing, but its flat conditions carry FromUntil.
		ex.enterEventQuery(st.Query, index, fromUntil, st.Missing && !fromUntil, "")
		info.Subquery = extractSubqueryWithBudget(st.Query, ex.budget, ex.completeness)
	}
	info.ConditionCount = len(ex.res.Conditions) - before
	return info
}

// registerJoinKey records the fields of a by-clause expression and returns
// their names (or the rendered expression when it contains no field).
func (ex *extractor) registerJoinKey(e Expr) []string {
	fields := collectFieldNodesWithBudget(e, ex.budget)
	if len(fields) == 0 {
		txt := ExprString(e)
		if txt == "" {
			return nil
		}
		return []string{txt}
	}
	var names []string
	for _, f := range fields {
		name := f.Name()
		names = append(names, name)
		ex.addField(f)
		if _, ok := ex.joinSeen[name]; !ok {
			ex.budget.addOutput(len(name))
			ex.joinSeen[name] = struct{}{}
			ex.res.JoinKeys = append(ex.res.JoinKeys, name)
		}
	}
	return names
}

// ---------------------------------------------------------------------------
// Expression walking
// ---------------------------------------------------------------------------

type conditionRange struct{ start, end int }

func (ex *extractor) walkExpr(e Expr) {
	ex.budget.check(1)
	previousAtom := ex.atom
	ex.atom = e
	defer func() { ex.atom = previousAtom }()
	start := len(ex.res.Conditions)
	defer func() { ex.budget.check(1); ex.leaves[e] = conditionRange{start, len(ex.res.Conditions)} }()
	// This atomic family has an authoritative structured value leaf. Preserve
	// AST field discovery, but do not emit executable-looking first-field hints.
	if valuePredicateAtom(e, ex.budget) {
		return
	}
	previousGroup := ex.mergeGroup
	if ex.mergeGroup == 0 && !ex.negated {
		if binary, ok := unwrap(e).(*Binary); ok && binary.Op == "or" && safeAlternativeTree(e, ex.budget) {
			ex.nextMergeGroup++
			ex.mergeGroup = ex.nextMergeGroup
		}
	}
	defer func() { ex.mergeGroup = previousGroup }()
	switch v := e.(type) {
	case *Binary:
		switch v.Op {
		case "and", "or":
			op := strings.ToUpper(v.Op)
			if ex.negated {
				// De Morgan: not (a or b) == not a and not b.
				if op == "OR" {
					op = "AND"
				} else {
					op = "OR"
				}
			}
			ex.walkExpr(v.L)
			ex.logicalOp = op
			ex.walkExpr(v.R)
		case "==", "!=", "<", "<=", ">", ">=":
			ex.emitComparison(v.Op, v.L, v.R)
		default:
			// Arithmetic in boolean position: no condition to extract.
		}

	case *Not:
		ex.negated = !ex.negated
		ex.walkExpr(v.X)
		ex.negated = !ex.negated

	case *Paren:
		ex.walkExpr(v.X)

	case *Unary:
		ex.walkExpr(v.X)

	case *InExpr:
		ex.emitList("in", v.X, v.List, v.Negated, v.Insensitive, true)

	case *PatternExpr:
		insensitive := v.Insensitive || v.Kind == PatternSeq
		ex.emitList(string(v.Kind), v.X, v.Patterns, false, insensitive, v.Parenthesized || len(v.Patterns) != 1)

	case *Call:
		ex.emitCall(v)

	case *Field:
		// Bare boolean field: `process where process.interactive`.
		ex.emit(Condition{
			Field:      v.Name(),
			Operator:   "==",
			Value:      "true",
			IsOptional: v.Optional,
			RHS:        &Operand{Kind: OperandBool, Text: "true"},
		})

	case *Lineage:
		prev := ex.lineage
		ex.lineage = v.Kind
		ex.enterEventQuery(v.Sub, ex.step, ex.fromUntil, ex.missing, ex.logicalOp)
		ex.lineage = prev

	case *Literal, *BadExpr, nil:
		// Nothing to extract.
	}
}

// emitComparison handles ==, !=, <, <=, >, >= with a field on either side.
// It records the primary field, and any other fields participating in the
// same comparison (arithmetic operands, extra function arguments) as CoFields
// so nothing is silently dropped from the condition-level view.
func (ex *extractor) emitComparison(op string, l, r Expr) {
	lf, lfn := primaryFieldWithBudget(l, ex.budget)
	rf, rfn := primaryFieldWithBudget(r, ex.budget)

	switch {
	case lf != nil && rf != nil:
		ex.emit(Condition{
			Field:        lf.Name(),
			Operator:     op,
			Value:        rf.Name(),
			ValueIsField: true,
			IsOptional:   lf.Optional,
			Function:     lfn,
			CoFields:     coFieldsWithBudget(l, r, lf.Name(), rf.Name(), ex.budget),
			RHS:          operandFromExpr(r, ex.budget),
		})
	case lf != nil:
		ex.emit(Condition{
			Field:      lf.Name(),
			Operator:   op,
			Value:      valueText(r),
			IsOptional: lf.Optional,
			Function:   lfn,
			CoFields:   coFieldsWithBudget(l, r, lf.Name(), "", ex.budget),
			RHS:        operandFromExpr(r, ex.budget),
		})
	case rf != nil:
		ex.emit(Condition{
			Field:      rf.Name(),
			Operator:   mirrorOp(op),
			Value:      valueText(l),
			IsOptional: rf.Optional,
			Function:   rfn,
			CoFields:   coFieldsWithBudget(l, r, rf.Name(), "", ex.budget),
			RHS:        operandFromExpr(l, ex.budget),
		})
	}
}

// coFields returns every field referenced across both sides of a comparison
// except the primary field and (when the RHS is itself a field) the value
// field, in source order with duplicates removed.

func coFieldsWithBudget(l, r Expr, primary, value string, budget *parseBudget) []string {
	nodes := append(collectFieldNodesWithBudget(l, budget), collectFieldNodesWithBudget(r, budget)...)
	var out []string
	seen := map[string]struct{}{primary: {}}
	if value != "" {
		seen[value] = struct{}{}
	}
	for _, f := range nodes {
		budget.check(1)
		name := f.Name()
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	return out
}

// emitList handles in/:/like/regex including their list forms.
func (ex *extractor) emitList(op string, x Expr, values []Expr, negated, insensitive, asList bool) {
	f, fn := primaryFieldWithBudget(x, ex.budget)
	if f == nil {
		return
	}
	var texts []string
	for _, v := range values {
		ex.budget.check(1)
		texts = append(texts, valueText(v))
	}
	var rhs *Operand
	if !asList && len(values) == 1 {
		rhs = operandFromExpr(values[0], ex.budget)
	} else {
		rhs = listOperand(values, ex.budget)
	}
	cond := Condition{
		Field:           f.Name(),
		Operator:        op,
		Negated:         negated,
		CaseInsensitive: insensitive,
		IsOptional:      f.Optional,
		Function:        fn,
		RHS:             rhs,
	}
	if len(texts) > 0 {
		cond.Value = texts[0]
	}
	if len(texts) > 1 {
		cond.Alternatives = texts
	}
	ex.emit(cond)
}

// booleanFunctions maps lowercase EQL predicate-style function names to
// their canonical operator spelling. The first field argument becomes the
// condition field; remaining literal arguments become values.
var booleanFunctions = map[string]string{
	"wildcard":       "wildcard",
	"match":          "match",
	"matchlite":      "matchLite",
	"cidrmatch":      "cidrMatch",
	"startswith":     "startsWith",
	"endswith":       "endsWith",
	"stringcontains": "stringContains",
	"between":        "between",
	"arraycontains":  "arrayContains",
	"arraysearch":    "arraySearch",
}

// emitCall extracts a condition from a function call in boolean position,
// e.g. wildcard(process.name, "*.exe", "*.dll").
func (ex *extractor) emitCall(c *Call) {
	canonical := canonicalFunction(c.Name)

	f, _ := primaryFieldWithBudget(c, ex.budget)
	if f == nil {
		return
	}

	var literals []string
	for _, a := range c.Args {
		ex.budget.check(1)
		if lit, ok := unwrap(a).(*Literal); ok {
			literals = append(literals, literalText(lit))
		}
	}

	cond := Condition{
		Field:           f.Name(),
		Operator:        canonical,
		CaseInsensitive: c.Insensitive,
		IsOptional:      f.Optional,
		Function:        canonical,
		CoFields:        coFieldsWithBudget(c, nil, f.Name(), "", ex.budget),
	}
	if len(literals) > 0 {
		cond.Value = literals[0]
		if len(literals) > 1 {
			cond.Alternatives = literals
		}
	}
	ex.emit(cond)
}

func (ex *extractor) emit(c Condition) {
	if c.Field == "" {
		return
	}
	if c.Operator == "" {
		c.Operator = "=="
	}
	c.Negated = c.Negated != ex.negated // XOR with walk-context negation
	c.EventCategory = ex.category
	c.EventCategoryAny = ex.categoryAny
	c.SequenceStep = ex.step
	c.FromUntil = ex.fromUntil
	c.FromMissing = ex.missing
	c.PipeStage = ex.pipeStage
	c.LogicalOp = ex.logicalOp
	c.Lineage = ex.lineage
	if ex.atom != nil {
		c.PredicateSyntax = canonicalExprWithBudget(ex.atom, ex.budget)
	}
	ex.logicalOp = ""
	ex.budget.condition()
	textBound := 96 + jsonTextBound(c.Field, ex.budget) + jsonTextBound(c.Operator, ex.budget) + jsonTextBound(c.Value, ex.budget) + jsonTextBound(c.EventCategory, ex.budget) + jsonTextBound(c.LogicalOp, ex.budget) + jsonTextBound(c.Function, ex.budget) + jsonTextBound(c.Lineage, ex.budget)
	if c.EventCategoryAny {
		textBound += len(`,"event_category_any":true`)
	}
	for _, text := range c.Alternatives {
		textBound += 4 + jsonTextBound(text, ex.budget)
	}
	for _, text := range c.CoFields {
		textBound += 4 + jsonTextBound(text, ex.budget)
	}
	textBound += jsonTextBound(c.PredicateSyntax, ex.budget) + operandJSONBound(c.RHS, ex.budget)
	ex.budget.addOutputExact(textBound)
	ex.res.Conditions = append(ex.res.Conditions, c)
	ex.mergeGroups = append(ex.mergeGroups, ex.mergeGroup)
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// primaryField returns the first field referenced in an expression, along
// with the name of the innermost function wrapping it ("" when the field is
// used directly).
func primaryField(e Expr) (*Field, string) {
	return primaryFieldWithBudget(e, nil)
}

func primaryFieldWithBudget(e Expr, budget *parseBudget) (field *Field, function string) {
	visitFreeEventFields(e, budget, true, func(f *Field, fn string) bool { field, function = f, fn; return false })
	return field, function
}

func canonicalFunction(name string) string {
	if c, ok := booleanFunctions[strings.ToLower(name)]; ok {
		return c
	}
	return strings.ToLower(name)
}

// collectFieldNodes returns every Field node in an expression, in source
// order.

func collectFieldNodesWithBudget(e Expr, budget *parseBudget) []*Field {
	var out []*Field
	visitFreeEventFields(e, budget, false, func(f *Field, _ string) bool { out = append(out, f); return true })
	return out
}

// collectFields registers every field of an expression into the result's
// Fields list (deduped, source order).
func (ex *extractor) collectFields(e Expr, pipe *pipeFieldInventory) {
	for _, f := range collectFieldNodesWithBudget(e, ex.budget) {
		if pipe != nil {
			if name := pipeFieldNameWithBudget(f, ex.budget); name != "" {
				pipe.fields = append(pipe.fields, name)
			}
		}
		ex.addField(f)
	}
}

// Preflight the decoded name before allocation, then charge its one private
// retained string and entry. Public Fields discovery retains its own name.
func pipeFieldNameWithBudget(f *Field, budget *parseBudget) string {
	size := 0
	for i, segment := range f.Path {
		budget.check(1)
		if segment.IsIndex {
			var digits [20]byte
			size += 2 + len(strconv.AppendInt(digits[:0], int64(segment.Index), 10))
			continue
		}
		budget.check(len(segment.Name))
		size += len(segment.Name)
		if i > 0 {
			size++
		}
	}
	if size == 0 {
		return ""
	}
	// Parsed paths are bounded by the shared input/node limits, so this sum
	// and the existing output charge cannot overflow an int.
	budget.addOutput(size)
	return f.Name()
}

func (r *ParseResult) pipeHasField(index int, field string) bool {
	if field == "" || index >= len(r.pipeFields) || index >= len(r.Pipes) {
		return false
	}
	known, current := r.pipeFields[index], r.Pipes[index]
	return known.known && known.name == current.Name && slices.Equal(known.args, current.Args) && slices.Contains(known.fields, field)
}

func (ex *extractor) addField(f *Field) {
	name := f.Name()
	if name == "" {
		return
	}
	if _, ok := ex.fieldSeen[name]; ok {
		return
	}
	ex.budget.addOutput(len(name))
	ex.fieldSeen[name] = struct{}{}
	ex.res.Fields = append(ex.res.Fields, name)
}

// unwrap strips Paren and Unary(+) wrappers.
func unwrap(e Expr) Expr {
	for {
		switch v := e.(type) {
		case *Paren:
			e = v.X
		default:
			return e
		}
	}
}

// valueText renders the value side of a condition: decoded text for string
// literals, raw notation for numbers, canonical EQL for anything else.
func valueText(e Expr) string {
	switch v := unwrap(e).(type) {
	case *Literal:
		return literalText(v)
	case *Unary:
		if lit, ok := unwrap(v.X).(*Literal); ok && lit.Kind == LitNumber {
			return v.Op + lit.Text
		}
	}
	return ExprString(unwrap(e))
}

func literalText(l *Literal) string {
	switch l.Kind {
	case LitString:
		return l.Value
	case LitNumber:
		return l.Text
	case LitBool:
		if l.Bool {
			return "true"
		}
		return "false"
	default:
		return "null"
	}
}

// mirrorOp flips a comparison operator for value-op-field order.
func mirrorOp(op string) string {
	switch op {
	case "<":
		return ">"
	case "<=":
		return ">="
	case ">":
		return "<"
	case ">=":
		return "<="
	default:
		return op // == and != are symmetric
	}
}

// mergeableOperators are operators for which `f OP a OR f OP b` is equivalent
// to a membership test over {a, b}, so OR-runs can fold into Alternatives.
// Ordering comparisons (<, <=, >, >=) are deliberately excluded: `f > a OR
// f > b` is not a membership test, and folding it would drop a bound.
var mergeableOperators = map[string]bool{
	"==": true, ":": true, "in": true, "like": true, "regex": true,
	"wildcard": true, "cidrMatch": true, "startsWith": true, "endsWith": true,
	"stringContains": true, "match": true,
}

// mergeOrAlternatives folds runs of OR-connected conditions on the same
// field/operator into a single condition with Alternatives, mirroring the
// other parsers' behavior for `f == "a" or f == "b"`.

func mergeOrAlternativesWithIndexMapBudget(conds []Condition, budget *parseBudget, groups []int) ([]Condition, []int) {
	if len(conds) < 2 {
		return conds, nil
	}
	budget.addOutput(len(conds) * 8)
	out := make([]Condition, 0, len(conds))
	indexMap := make([]int, len(conds))
	for i := range indexMap {
		indexMap[i] = -1
	}
	for i := 0; i < len(conds); i++ {
		budget.check(1)
		c := conds[i]
		if i+1 < len(conds) && canMergeConditionAlternative(c, conds[i+1]) && groups[i] != 0 && groups[i] == groups[i+1] {
			alternatives := conditionAlternatives(c)
			var operands []Operand
			if c.RHS != nil {
				operands = conditionOperandItems(c)
			}
			syntaxes := []string{c.PredicateSyntax}
			j := i + 1
			for j < len(conds) && groups[j] == groups[i] && canMergeConditionAlternative(c, conds[j]) {
				budget.check(1)
				alternatives = append(alternatives, conditionAlternatives(conds[j])...)
				if operands != nil {
					operands = append(operands, conditionOperandItems(conds[j])...)
				}
				syntaxes = append(syntaxes, conds[j].PredicateSyntax)
				j++
			}
			if len(alternatives) > 1 {
				if operands != nil {
					c.RHS = &Operand{Kind: OperandList}
					c.RHS.Items, c.Alternatives = uniqueOperandAlternatives(operands, budget)
				} else {
					c.Alternatives = deduplicateConditionValues(alternatives)
				}
				if c.PredicateSyntax != "" {
					joinedLen := 4 * (len(syntaxes) - 1)
					for _, syntax := range syntaxes {
						budget.check(1)
						joinedLen += len(syntax)
					}
					budget.reserveRenderBytes(joinedLen)
					c.PredicateSyntax = strings.Join(syntaxes, " or ")
					budget.addOutputExact(jsonTextBound(c.PredicateSyntax, budget))
				}
				mergedIndex := len(out)
				out = append(out, c)
				for rawIndex := i; rawIndex < j; rawIndex++ {
					indexMap[rawIndex] = mergedIndex
				}
				i = j - 1
				continue
			}
		}
		indexMap[i] = len(out)
		out = append(out, c)
	}
	return out, indexMap
}

// safeAlternativeTree proves that every sibling in this positive OR group
// is a direct-field atom with literal values. Unsupported atoms are barriers.
func safeAlternativeTree(e Expr, budget *parseBudget) bool {
	budget.check(1)
	switch v := unwrap(e).(type) {
	case *Binary:
		if v.Op == "or" {
			return safeAlternativeTree(v.L, budget) && safeAlternativeTree(v.R, budget)
		}
		if !mergeableOperators[v.Op] {
			return false
		}
		left, leftField := unwrap(v.L).(*Field)
		right, rightField := unwrap(v.R).(*Field)
		lf := leftField && flatFieldIdentity(left, budget)
		rf := rightField && flatFieldIdentity(right, budget)
		return lf && literalOperand(v.R) || rf && literalOperand(v.L)
	case *InExpr:
		field, ok := unwrap(v.X).(*Field)
		if !ok || !flatFieldIdentity(field, budget) || v.Negated {
			return false
		}
		for _, item := range v.List {
			budget.check(1)
			if !literalOperand(item) {
				return false
			}
		}
		return true
	case *PatternExpr:
		field, ok := unwrap(v.X).(*Field)
		if !ok || !flatFieldIdentity(field, budget) {
			return false
		}
		for _, item := range v.Patterns {
			budget.check(1)
			if !literalOperand(item) {
				return false
			}
		}
		return true
	default:
		return false
	}
}
func literalOperand(e Expr) bool {
	switch v := unwrap(e).(type) {
	case *Literal:
		return true
	case *Unary:
		l, ok := unwrap(v.X).(*Literal)
		return ok && l.Kind == LitNumber
	}
	return false
}

func canMergeConditionAlternative(a, b Condition) bool {
	return strings.EqualFold(b.LogicalOp, "OR") &&
		mergeableOperators[b.Operator] &&
		a.Field == b.Field &&
		a.Operator == b.Operator &&
		!a.Negated &&
		!b.Negated &&
		a.CaseInsensitive == b.CaseInsensitive &&
		a.Function == "" && b.Function == "" &&
		a.IsOptional == b.IsOptional &&
		slices.Equal(a.CoFields, b.CoFields) &&
		a.FromMissing == b.FromMissing &&
		a.EventCategory == b.EventCategory &&
		a.EventCategoryAny == b.EventCategoryAny &&
		a.SequenceStep == b.SequenceStep &&
		a.PipeStage == b.PipeStage &&
		a.FromUntil == b.FromUntil &&
		a.Lineage == b.Lineage &&
		!a.ValueIsField && !b.ValueIsField
}

func conditionAlternatives(cond Condition) []string {
	if len(cond.Alternatives) > 0 {
		return append([]string(nil), cond.Alternatives...)
	}
	return []string{cond.Value}
}

func conditionOperandItems(cond Condition) []Operand {
	if cond.RHS == nil {
		return nil
	}
	if cond.RHS.Kind == OperandList {
		return append([]Operand(nil), cond.RHS.Items...)
	}
	return []Operand{*cond.RHS}
}

func uniqueOperandAlternatives(items []Operand, budget *parseBudget) ([]Operand, []string) {
	budget.check(len(items))
	budget.addOutputExact(96 * len(items))
	seen := make(map[string]bool, len(items))
	operands := make([]Operand, 0, len(items))
	values := make([]string, 0, len(items))
	for _, item := range items {
		budget.check(1)
		key := string(item.Kind) + ":" + strconv.Itoa(len(item.Text)) + ":" + item.Text
		if seen[key] {
			continue
		}
		seen[key] = true
		operands = append(operands, item)
		values = append(values, operandLegacyText(item))
	}
	return operands, values
}

func operandLegacyText(item Operand) string {
	if item.Kind == OperandNull {
		return "null"
	}
	return item.Text
}

func deduplicateConditionValues(values []string) []string {
	seen := make(map[string]bool, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		if !seen[value] {
			seen[value] = true
			result = append(result, value)
		}
	}
	return result
}

// FieldProvenance indicates where a field originates relative to a query's
// correlation structure. The string values match the sibling parsers'
// provenance vocabulary (main/joined/join_key/ambiguous) so a platform
// adapter can treat EQL uniformly with KQL/SPL; ProvenanceUnknown is an EQL
// addition for a field absent from the result.
type FieldProvenance string

const (
	// ProvenanceMain is a field filtering the primary event stream (a
	// non-sequence query, the first sequence step, or a filter pipe).
	ProvenanceMain FieldProvenance = "main"
	// ProvenanceJoined is a field from a correlated event — a later sequence
	// step or an until clause.
	ProvenanceJoined FieldProvenance = "joined"
	// ProvenanceJoinKey is a field used as a correlation key (a `by` clause).
	ProvenanceJoinKey FieldProvenance = "join_key"
	// ProvenanceAmbiguous is a field used in more than one distinct role.
	ProvenanceAmbiguous FieldProvenance = "ambiguous"
	// ProvenanceUnknown is returned for a field not present in the result.
	ProvenanceUnknown FieldProvenance = "unknown"
)

// ClassifyFieldProvenance reports the role a field plays in the parsed query,
// using the same vocabulary as the sibling parsers: a correlation key
// (join_key), a primary-stream filter (main), a correlated-event filter
// (joined), or several roles at once (ambiguous). A field the query never
// references is ProvenanceUnknown. Single-event bodies use BodyFields;
// correlation event terms use their self-contained Subquery.Fields inventories. Bounded metadata exhaustion
// returns ProvenanceUnknown. Pipe roles require unmodified AST metadata
// from extraction; manual or JSON-restored Pipes alone do not establish roles.
func ClassifyFieldProvenance(r *ParseResult, field string) FieldProvenance {
	if r == nil || field == "" || !fieldUsageWithinBudget(r, field) {
		return ProvenanceUnknown
	}

	isJoinKey := false
	for _, k := range r.JoinKeys {
		if k == field {
			isJoinKey = true
			break
		}
	}

	inMain, inJoined := contains(singleEventBodyFields(r), field), false
	present := isJoinKey || inMain
	visitCorrelationFieldScopes(r, field, func(step int, until bool) {
		present = true
		if until || step > 0 {
			inJoined = true
		} else {
			inMain = true
		}
	})
	for _, c := range r.Conditions {
		if c.Field != field && (!c.ValueIsField || c.Value != field) && !contains(c.CoFields, field) {
			continue
		}
		present = true
		// A later sequence step or an until clause is the "joined" side of
		// the correlation; step 0, non-sequence, and pipe filters are main.
		if c.SequenceStep > 0 || c.FromUntil {
			inJoined = true
		} else {
			inMain = true
		}
	}
	for i := range r.Pipes {
		if r.pipeHasField(i, field) {
			inMain = true
			present = true
		}
	}

	roles := 0
	for _, b := range []bool{isJoinKey, inMain, inJoined} {
		if b {
			roles++
		}
	}
	switch {
	case !present:
		return ProvenanceUnknown
	case roles > 1:
		return ProvenanceAmbiguous
	case isJoinKey:
		return ProvenanceJoinKey
	case inJoined:
		return ProvenanceJoined
	default:
		return ProvenanceMain
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// fieldInText reports whether a rendered pipe argument references field as a
// whole dotted path (not merely a substring of a larger identifier).
func fieldInText(arg, field string) bool {
	if field == "" {
		return false
	}
	from := 0
	for from <= len(arg)-len(field) {
		rel := strings.Index(arg[from:], field)
		if rel < 0 {
			return false
		}
		i := from + rel
		before := i == 0 || !isIdentByte(arg[i-1])
		after := i+len(field) >= len(arg) || !isIdentByte(arg[i+len(field)])
		if before && after {
			return true
		}
		from = i + 1
	}
	return false
}

func isIdentByte(b byte) bool {
	return b == '_' || b == '.' || b == '@' || (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// DeduplicateConditions removes duplicate conditions, keeping the first
// occurrence of each. Identity covers every predicate and context field except
// LogicalOp, which connects a condition to its predecessor. The returned
// conditions own their slice and operand metadata.
func DeduplicateConditions(conds []Condition) []Condition {
	seen := make(map[string]struct{}, len(conds))
	out := make([]Condition, 0, len(conds))
	for _, c := range conds {
		key := conditionDedupKey(c)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, cloneConditionWithBudget(c, nil))
	}
	return out
}

func conditionDedupKey(c Condition) string {
	var b strings.Builder
	for _, value := range []string{c.Field, c.Operator, c.Value, c.EventCategory, c.Function, c.Lineage, c.PredicateSyntax} {
		writeIdentityString(&b, value)
	}
	for _, value := range []bool{c.EventCategoryAny, c.Negated, c.CaseInsensitive, c.FromUntil, c.FromMissing, c.IsOptional, c.ValueIsField} {
		if value {
			b.WriteByte('1')
		} else {
			b.WriteByte('0')
		}
	}
	writeIdentityString(&b, strconv.Itoa(c.SequenceStep))
	writeIdentityString(&b, strconv.Itoa(c.PipeStage))
	writeIdentityStrings(&b, c.Alternatives)
	writeIdentityStrings(&b, c.CoFields)
	writeOperandIdentity(&b, c.RHS)
	return b.String()
}

func writeIdentityString(b *strings.Builder, value string) {
	b.WriteString(strconv.Itoa(len(value)))
	b.WriteByte(':')
	b.WriteString(value)
}

func writeIdentityStrings(b *strings.Builder, values []string) {
	writeIdentityString(b, strconv.Itoa(len(values)))
	for _, value := range values {
		writeIdentityString(b, value)
	}
}

func writeOperandIdentity(b *strings.Builder, value *Operand) {
	if value == nil {
		b.WriteByte('0')
		return
	}
	b.WriteByte('1')
	writeIdentityString(b, string(value.Kind))
	writeIdentityString(b, value.Text)
	if value.Optional {
		b.WriteByte('1')
	} else {
		b.WriteByte('0')
	}
	writeIdentityString(b, strconv.Itoa(len(value.Items)))
	for i := range value.Items {
		writeOperandIdentity(b, &value.Items[i])
	}
}

// statisticalPipes are post-processing commands that aggregate or reduce the
// result set rather than filter it.
var statisticalPipes = map[string]bool{
	"count": true, "unique": true, "unique_count": true,
}

// IsStatisticalQuery reports whether the query aggregates or correlates rather
// than simply filtering: it uses a counting/uniquing pipe, or is a
// sequence/sample (stateful correlation). Mirrors the sibling helper.
func IsStatisticalQuery(r *ParseResult) bool {
	if r == nil {
		return false
	}
	for _, cmd := range r.Commands {
		if statisticalPipes[cmd] {
			return true
		}
	}
	if r.Sequence != nil && (r.Sequence.Kind == "sequence" || r.Sequence.Kind == "sample") {
		return true
	}
	return false
}

// complexOperators are matching operators whose semantics go beyond simple
// equality/ordering (wildcards, regex, CIDR, substring functions).
var complexOperators = map[string]bool{
	":": true, "like": true, "regex": true, "wildcard": true, "match": true,
	"matchLite": true, "cidrMatch": true, "between": true, "in": true,
	"startsWith": true, "endsWith": true, "stringContains": true,
}

// HasComplexWhereConditions detects pattern/list/function predicates in complete
// expressions and legacy conditions/filter pipes. Unvalidated, malformed or
// over-budget metadata is conservatively complex; nil/empty results are not.
func HasComplexWhereConditions(r *ParseResult) bool {
	return hasComplexPredicates(r)
}

// HasUnmappedComputedFields reports whether the query defines computed fields
// that are not backed by a source field. EQL has no computed-field construct
// (no eval/extend/project), so this is always false; it exists for uniform
// API parity with the sibling parsers.
func HasUnmappedComputedFields(r *ParseResult) bool {
	return false
}

// eventCodeFields are the fields that carry a Windows/Sysmon event identifier.
var eventCodeFields = map[string]bool{
	"event.code": true, "event.id": true, "winlog.event_id": true,
	"winlog.event_data.eventid": true, "event_id": true, "eventid": true,
	"eventcode": true, "event_code": true,
}

// GetEventTypeFromConditions derives a canonical event-type string (e.g.
// "windows_4688", "sysmon_1") from an event-code condition, so EQL rules
// classify identically to the Sigma/SPL/KQL rules for the same telemetry.
// It retains the first non-negated code/list value heuristic, not a proof of
// one event type for all matching rows. Only positive literal/glob/list hints
// on canonical provider fields select Sysmon; regex/field-valued hints do not.
// Provider evidence must match the selected code's event/pipe/lineage scope.
// The code aliases remain case-insensitive for legacy metadata compatibility.
// Bounded inference returns "" when no code is found or its budget is exceeded.
func GetEventTypeFromConditions(r *ParseResult) string {
	return eventTypeHeuristic(r)
}

// GroupByFields returns the query's correlation keys (the `by` clause fields),
// under the name the sibling parsers use for their grouping axis. It is an
// alias for the JoinKeys field, provided for uniform adapter code.
func (r *ParseResult) GroupByFields() []string {
	if r == nil {
		return nil
	}
	return r.JoinKeys
}

// ClassifyFieldUsage reports how a field participates in the parsed query.
// Single-event bodies include BodyFields; correlation event terms include
// their self-contained Subquery.Fields inventory. Bounded metadata exhaustion
// returns no positive roles.
// Pipe roles require unmodified AST metadata from extraction; manual or
// JSON-restored Pipes alone do not establish roles.
func ClassifyFieldUsage(r *ParseResult, field string) FieldUsage {
	var u FieldUsage
	if r == nil || field == "" || !fieldUsageWithinBudget(r, field) {
		return u
	}
	for _, k := range r.JoinKeys {
		if k == field {
			u.IsJoinKey = true
			break
		}
	}
	stepSeen := map[int]struct{}{}
	if contains(singleEventBodyFields(r), field) {
		stepSeen[0] = struct{}{}
		u.Steps = append(u.Steps, 0)
	}
	visitCorrelationFieldScopes(r, field, func(step int, until bool) {
		if until {
			u.InUntil = true
			return
		}
		stepSeen[step] = struct{}{}
		u.Steps = append(u.Steps, step)
	})
	for _, c := range r.Conditions {
		if c.Field != field && (!c.ValueIsField || c.Value != field) && !contains(c.CoFields, field) {
			continue
		}
		if c.PipeStage > 0 {
			u.InPipes = true
			continue
		}
		if c.FromUntil {
			u.InUntil = true
			continue
		}
		if _, ok := stepSeen[c.SequenceStep]; !ok {
			stepSeen[c.SequenceStep] = struct{}{}
			u.Steps = append(u.Steps, c.SequenceStep)
		}
	}
	for i := range r.Pipes {
		if r.pipeHasField(i, field) {
			u.InPipes = true
		}
	}
	return u
}
