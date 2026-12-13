package main

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	sigma "github.com/craftedsignal/sigma-parser"

	eql "github.com/craftedsignal/eql-parser"
)

// This file implements a bidirectional Sigma <-> EQL translator. Neither
// parser package emits text (both are parse-only), so — following the SPL/KQL
// precedent — all translation and serialization lives here in the generator
// command, keeping the eql-parser core dependency-free.
//
// Canonical comparisons below check parser/serializer structure only. They are
// not an execution oracle. Wildcard lowering has independent language fixtures;
// authored regexes are excluded because Sigma and EQL use different dialects.

// translateability classifies how fully a rule can cross the Sigma/EQL divide.
type translateability string

const (
	transField     translateability = "field"       // pure field conditions — fully translatable
	transKeyword   translateability = "keyword"     // free-text keyword search — no EQL analog
	transAggregate translateability = "aggregation" // count()/near — partial (conditions only)
	transComplex   translateability = "complex"     // unsupported Boolean/expression constructs
	transRegex     translateability = "unsupported_regex_dialect"
	transBinary    translateability = "unsupported_binary_operand"
	transExpansion translateability = "requires_processing_pipeline"
	transWildcard  translateability = "invalid_wildcard_tokens"
	transEmpty     translateability = "empty" // nothing to translate
)

// canonCond is the shared canonical form both dialects fold into for
// comparison. Op is one of: eq, contains, startswith, endswith, matches,
// cidrmatch, gt, ge, lt, le, exists_true, exists_false, fieldref.
type canonCond struct {
	Field   string
	Op      string
	Value   string
	Negated bool
	CI      bool // case-insensitive match
}

func (c canonCond) key() string {
	return fmt.Sprintf("%v|%s|%s|%s|%v", c.Negated, c.Field, c.Op, c.Value, c.CI)
}

// ---------------------------------------------------------------------------
// Sigma -> EQL
// ---------------------------------------------------------------------------

// SigmaToEQL translates a parsed Sigma rule into an EQL query string, plus a
// classification of how completely it could be translated. Field conditions
// translate fully, following the rule's boolean tree (sig.Expression) so its
// grouping survives; keyword, aggregation and "N of" constructs are reported
// so the caller never mistakes a lossy translation for a faithful one.
func SigmaToEQL(sig *sigma.ParseResult) (query string, class translateability) {
	if sig == nil || len(sig.Conditions) == 0 {
		return "", transEmpty
	}
	for _, c := range sig.Conditions {
		if reason := sigmaUnsupported(c); reason != "" {
			return "", reason
		}
		if c.Field == "" || c.Operator == "keyword" {
			// A keyword/free-text term: EQL cannot express it.
			return "", transKeyword
		}
	}
	where, ok := sigmaExprToEQL(sig.Expression)
	if !ok {
		return "", transComplex
	}
	if len(sig.Commands) > 0 {
		return "any where " + where, transAggregate
	}
	return "any where " + where, transField
}

// sigmaExprToEQL renders a Sigma detection tree as an EQL boolean expression,
// parenthesizing nested groups. ok is false for a part EQL cannot express,
// such as an "N of" threshold.
func sigmaExprToEQL(e *sigma.Expression) (string, bool) {
	if e == nil {
		return "", false
	}
	switch e.Kind {
	case sigma.ExpressionCondition:
		return sigmaCondToEQL(*e.Condition)
	case sigma.ExpressionNot:
		inner, ok := sigmaExprToEQL(e.Children[0])
		return "not (" + inner + ")", ok
	case sigma.ExpressionAnd, sigma.ExpressionOr:
		parts := make([]string, len(e.Children))
		for i, child := range e.Children {
			part, ok := sigmaExprToEQL(child)
			if !ok {
				return "", false
			}
			if child.Kind == sigma.ExpressionAnd || child.Kind == sigma.ExpressionOr {
				part = "(" + part + ")"
			}
			parts[i] = part
		}
		return strings.Join(parts, " "+string(e.Kind)+" "), true
	}
	return "", false
}

// sigmaCondToEQL renders one Sigma condition as an EQL boolean leaf. ok is
// false for terms with no EQL representation (keyword search).
func sigmaCondToEQL(c sigma.Condition) (string, bool) {
	if c.Field == "" || c.Operator == "keyword" {
		return "", false
	}
	if sigmaUnsupported(c) != "" {
		return "", false
	}
	if c.WildcardValue != nil {
		pattern, ok := sigmaWildcardLucene(c.WildcardValue)
		if !ok {
			return "", false
		}
		leaf := regexLeaf(eqlFieldName(c.Field), []string{pattern}, !c.CaseSensitive)
		if c.Negated {
			leaf = "not (" + leaf + ")"
		}
		return leaf, true
	}
	field := eqlFieldName(c.Field)
	ci := !c.CaseSensitive // Sigma matches case-insensitively unless |cased
	values := c.Alternatives
	if len(values) == 0 {
		values = []string{c.Value}
	}

	var leaf string
	switch strings.ToLower(c.Operator) {
	case "=", "":
		leaf = eqLeaf(field, values, ci)
	case "contains":
		leaf = patternLeaf(field, values, "*", "*", ci)
	case "startswith":
		leaf = patternLeaf(field, values, "", "*", ci)
	case "endswith":
		leaf = patternLeaf(field, values, "*", "", ci)
	case "matches":
		leaf = regexLeaf(field, values, ci)
	case "cidrmatch":
		leaf = cidrLeaf(field, values)
	case ">", ">=", "<", "<=":
		leaf = field + " " + c.Operator + " " + numLiteral(c.Value)
	case "exists":
		if isTrue(c.Value) {
			leaf = field + " != null"
		} else {
			leaf = field + " == null"
		}
	case "fieldref":
		leaf = field + " == " + eqlFieldName(c.Value)
	default:
		return "", false
	}
	if c.Negated {
		leaf = "not (" + leaf + ")"
	}
	return leaf, true
}

// sigmaUnsupported fails closed before emitting any part of a rule.
func sigmaUnsupported(c sigma.Condition) translateability {
	if c.RequiresExpansion {
		return transExpansion
	}
	if c.BinaryValue != nil {
		return transBinary
	}
	if c.WildcardValue != nil {
		if _, ok := sigmaWildcardLucene(c.WildcardValue); !ok {
			return transWildcard
		}
	} else if strings.EqualFold(c.Operator, "matches") {
		return transRegex
	}
	return ""
}

// sigmaWildcardLucene emits only Lucene literal, any-character and repetition
// syntax. The union explicitly includes every Java line terminator so Elastic's
// Java Pattern script fallback and Lucene automaton agree on character width.
// Both consume the whole value; PCRE anchors and flags
// must not be copied. Escape optional ALL operators as well as basic operators.
func sigmaWildcardLucene(value *sigma.WildcardOperand) (string, bool) {
	if value == nil {
		return "", false
	}
	var out strings.Builder
	for _, token := range value.Tokens {
		switch token.Kind {
		case "literal":
			if !utf8.ValidString(token.Value) {
				return "", false
			}
			for _, r := range token.Value {
				if strings.ContainsRune(`.?+*|{}[]()"\#@&<>~^$-`, r) {
					out.WriteByte('\\')
				}
				out.WriteRune(r)
			}
		case "star", "any":
			if token.Value != "" {
				return "", false
			}
			out.WriteString("(.|\n|\r|\u0085|\u2028|\u2029)")
			if token.Kind == "star" {
				out.WriteByte('*')
			}
		default:
			return "", false
		}
	}
	return out.String(), true
}

// eqLeaf renders equality (case-insensitive `:` or case-sensitive `==`/list),
// honoring embedded wildcards.
func eqLeaf(field string, values []string, ci bool) string {
	if ci {
		return field + " : " + quoteList(values)
	}
	if anyWildcard(values) {
		return field + " like " + quoteList(values)
	}
	if len(values) == 1 {
		return field + " == " + eqlQuote(values[0])
	}
	return field + " in (" + strings.Join(quoteEach(values), ", ") + ")"
}

// patternLeaf wraps each value with the given prefix/suffix wildcards and
// emits a `:` (CI) or `like` (CS) match.
func patternLeaf(field string, values []string, pre, suf string, ci bool) string {
	wrapped := make([]string, len(values))
	for i, v := range values {
		wrapped[i] = pre + v + suf
	}
	op := " like "
	if ci {
		op = " : "
	}
	return field + op + quoteList(wrapped)
}

func regexLeaf(field string, values []string, ci bool) string {
	op := " regex "
	if ci {
		op = " regex~ "
	}
	return field + op + quoteList(values)
}

func cidrLeaf(field string, values []string) string {
	args := append([]string{field}, quoteEach(values)...)
	return "cidrMatch(" + strings.Join(args, ", ") + ")"
}

// ---------------------------------------------------------------------------
// EQL -> Sigma
// ---------------------------------------------------------------------------

// eqlSigmaRule is the minimal Sigma document we emit.
type eqlSigmaRule struct {
	Title     string            `yaml:"title"`
	Status    string            `yaml:"status"`
	Logsource map[string]string `yaml:"logsource"`
	Detection map[string]any    `yaml:"detection"`
}

// EQLToSigmaDetection builds a Sigma detection map from an EQL result. Returns
// ok=false when the query is a correlation (sequence/join/sample) or uses only
// constructs Sigma cannot represent - Sigma has no ordered-sequence analog.
//
// Each EQL condition becomes one or more Sigma selections OR'd together (a
// value list with mixed wildcard shapes is split into a selection per shape),
// and the condition follows the query's boolean tree (res.Expression) - with
// negation and existence handled in the condition expression so nothing is
// silently mistranslated.
func EQLToSigmaDetection(res *eql.ParseResult) (map[string]any, translateability, bool) {
	if res == nil {
		return nil, transEmpty, false
	}
	if res.Sequence != nil {
		// Ordered/unordered multi-event correlation has no classic-Sigma form.
		return nil, translateability("correlation"), false
	}
	if len(res.Conditions) == 0 {
		return nil, transEmpty, false
	}

	// Lucene automaton regexes cannot be copied into Sigma PCRE search syntax.
	for _, c := range res.Conditions {
		if c.Operator == "regex" || c.Operator == "match" {
			return nil, transRegex, false
		}
	}
	b := &sigmaConditionBuilder{res: res, det: map[string]any{}, class: transField}
	condition, ok := b.term(res.Expression)
	if !ok {
		return nil, transKeyword, false
	}
	if len(b.det) == 0 {
		return nil, b.class, false
	}
	b.det["condition"] = condition
	return b.det, b.class, true
}

// sigmaConditionBuilder writes an EQL boolean tree as a Sigma condition,
// adding the selections it names to det.
type sigmaConditionBuilder struct {
	res   *eql.ParseResult
	det   map[string]any
	class translateability
	next  int
}

// term renders e as a Sigma condition. A filter-pipe condition renders as ""
// and is left out: the pipe only ANDs it onto the query.
func (b *sigmaConditionBuilder) term(e *eql.ConditionExpression) (string, bool) {
	if e == nil {
		return "", true
	}
	switch e.Operator {
	case eql.BooleanCondition:
		c := b.res.Conditions[e.ConditionIndex]
		if c.PipeStage > 0 {
			b.class = transAggregate
			return "", true
		}
		return b.selection(c, c.Negated)
	case eql.BooleanScalar:
		// The tree keeps calls, quoted field paths and computed comparisons
		// opaque. A predicate call such as cidrMatch(a, ...) or a comparison
		// on a quoted field translates through the one condition it extracts
		// to; a computed one (length(a) > 5, a + b > 1, lineage) has no Sigma form.
		sub := eql.ExtractConditions("any where " + e.Scalar.Syntax)
		if len(sub.Errors) > 0 || len(sub.Conditions) != 1 {
			return "", false
		}
		c := sub.Conditions[0]
		if c.Function != "" && c.Function != c.Operator || len(c.CoFields) > 0 || c.Lineage != "" {
			return "", false
		}
		return b.selection(c, e.Scalar.Negated)
	case eql.BooleanValue:
		if e.PipeStage > 0 {
			b.class = transAggregate
			return "", true
		}
		if e.Value == nil {
			return "", false
		}
		term, ok := b.valueTerm(e.Value.Expression)
		if !ok {
			return "", false
		}
		if e.Value.Negated {
			term = "not (" + term + ")"
		}
		return term, true
	case eql.BooleanAnd, eql.BooleanOr:
		// Only explicit Boolean groups may recurse into child selections.
	default:
		return "", false
	}
	var parts []string
	for _, child := range e.Children {
		part, ok := b.term(child)
		if !ok {
			return "", false
		}
		if part == "" {
			continue
		}
		if child.Operator == eql.BooleanAnd || child.Operator == eql.BooleanOr {
			part = "(" + part + ")"
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, " "+string(e.Operator)+" "), true
}

// valueTerm translates only typed grouped predicates built from the same
// field/literal atomic domain as selection; unsupported children reject all.
func (b *sigmaConditionBuilder) valueTerm(v *eql.ValueExpression) (string, bool) {
	if v == nil {
		return "", false
	}
	if v.Kind == eql.ValueGroup || v.Kind == eql.ValueNot {
		if len(v.Children) != 1 {
			return "", false
		}
		part, ok := b.valueTerm(v.Children[0])
		if !ok {
			return "", false
		}
		if v.Kind == eql.ValueNot {
			return "not (" + part + ")", true
		}
		return "(" + part + ")", true
	}
	if v.Kind == eql.ValueBinary && (v.Operator == "and" || v.Operator == "or") {
		if len(v.Children) != 2 {
			return "", false
		}
		left, ok := b.valueTerm(v.Children[0])
		if !ok {
			return "", false
		}
		right, ok := b.valueTerm(v.Children[1])
		if !ok {
			return "", false
		}
		return "(" + left + " " + v.Operator + " " + right + ")", true
	}
	if v.Kind != eql.ValueBinary && v.Kind != eql.ValueMembership && v.Kind != eql.ValuePattern && v.Kind != eql.ValueCall {
		return "", false
	}
	if len(v.Children) < 2 {
		return "", false
	}
	unwrapGroup := func(node *eql.ValueExpression) *eql.ValueExpression {
		for node != nil && node.Kind == eql.ValueGroup {
			if len(node.Children) != 1 {
				return nil
			}
			node = node.Children[0]
		}
		return node
	}
	operands := append([]*eql.ValueExpression(nil), v.Children...)
	for i := range operands {
		operands[i] = unwrapGroup(operands[i])
	}
	op := v.Operator
	if v.Kind == eql.ValueBinary && len(operands) == 2 && operands[0] != nil && operands[0].Kind != eql.ValueField && operands[1] != nil && operands[1].Kind == eql.ValueField {
		operands[0], operands[1] = operands[1], operands[0]
		switch op {
		case "<":
			op = ">"
		case "<=":
			op = ">="
		case ">":
			op = "<"
		case ">=":
			op = "<="
		}
	}
	f := operands[0]
	if f == nil || f.Kind != eql.ValueField || len(f.FieldPath) == 0 {
		return "", false
	}
	names := make([]string, len(f.FieldPath))
	for i, segment := range f.FieldPath {
		if segment.IsIndex || segment.Name == "" {
			return "", false
		}
		names[i] = segment.Name
	}
	c := eql.Condition{Field: strings.Join(names, "."), Operator: op, CaseInsensitive: v.Insensitive}
	if v.Kind == eql.ValueCall {
		switch strings.ToLower(v.Name) {
		case "cidrmatch":
			c.Operator = "cidrMatch"
		case "startswith":
			c.Operator = "startsWith"
		case "endswith":
			c.Operator = "endsWith"
		case "stringcontains":
			c.Operator = "stringContains"
		case "wildcard":
			c.Operator = "wildcard"
		case "match":
			c.Operator = "match"
		default:
			return "", false
		}
	}
	if v.Kind == eql.ValuePattern && v.Operator == ":" {
		c.CaseInsensitive = true
	}
	if v.Kind == eql.ValueMembership {
		c.Operator = "in"
	}
	if v.Kind == eql.ValueBinary && len(v.Children) != 2 {
		return "", false
	}
	for _, item := range operands[1:] {
		if item != nil && v.Kind == eql.ValueBinary && item.Kind == eql.ValueField && len(item.FieldPath) > 0 {
			parts := make([]string, len(item.FieldPath))
			for i, segment := range item.FieldPath {
				if segment.IsIndex || segment.Name == "" {
					return "", false
				}
				parts[i] = segment.Name
			}
			c.ValueIsField = true
			c.Alternatives = append(c.Alternatives, strings.Join(parts, "."))
			continue
		}
		if item != nil && item.Kind == eql.ValueUnary && (item.Operator == "-" || item.Operator == "+") && len(item.Children) == 1 && item.Children[0] != nil && item.Children[0].Kind == eql.ValueLiteral && item.Children[0].Literal != nil && item.Children[0].Literal.Kind == eql.OperandNumber {
			c.Alternatives = append(c.Alternatives, item.Operator+item.Children[0].Literal.Text)
			continue
		}
		if item == nil || item.Kind != eql.ValueLiteral || item.Literal == nil {
			return "", false
		}
		lit := item.Literal
		if lit.Kind != eql.OperandString && lit.Kind != eql.OperandNumber && lit.Kind != eql.OperandBool && lit.Kind != eql.OperandNull {
			return "", false
		}
		text := lit.Text
		if lit.Kind == eql.OperandNull {
			text = "null"
		}
		c.Alternatives = append(c.Alternatives, text)
	}
	c.Value = c.Alternatives[0]
	if len(c.Alternatives) == 1 {
		c.Alternatives = nil
	}
	return b.selection(c, v.Negated)
}

// selection adds c's units as selections OR'd together and returns their term.
func (b *sigmaConditionBuilder) selection(c eql.Condition, negated bool) (string, bool) {
	units, ok := eqlCondToSigmaUnits(c)
	if !ok || len(units) == 0 {
		return "", false
	}
	names := make([]string, len(units))
	for j, u := range units {
		names[j] = fmt.Sprintf("sel%d_%d", b.next, j)
		b.det[names[j]] = u
	}
	b.next++
	term := strings.Join(names, " or ")
	if len(names) > 1 {
		term = "(" + term + ")"
	}
	if negated {
		term = "not " + term
	}
	return term, true
}

// eqlCondToSigmaUnits renders one EQL condition as a set of Sigma selection
// maps that are OR'd together. Negation is handled by the caller via the
// condition expression, so units built here are always positive matches.
func eqlCondToSigmaUnits(c eql.Condition) ([]map[string]any, bool) {
	field := c.Field
	values := c.Alternatives
	if len(values) == 0 {
		values = []string{c.Value}
	}

	// Existence checks.
	if c.Value == "null" && len(c.Alternatives) == 0 {
		switch c.Operator {
		case "!=":
			return []map[string]any{{field: "*"}}, true // exists
		case "==":
			return []map[string]any{{field: nil}}, true // absent
		}
	}
	// Field-to-field reference.
	if c.ValueIsField {
		return []map[string]any{{field + "|fieldref": c.Value}}, true
	}

	casedSuffix := ""
	if !c.CaseInsensitive {
		casedSuffix = "|cased"
	}

	switch c.Operator {
	case ">", ">=", "<", "<=":
		mod := map[string]string{">": "|gt", ">=": "|gte", "<": "|lt", "<=": "|lte"}[c.Operator]
		return []map[string]any{{field + mod: c.Value}}, true
	case "cidrMatch", "cidrmatch":
		return []map[string]any{{field + "|cidr": listOrScalar(values)}}, true
	case "regex", "match":
		// Sigma's re is case-sensitive unless it carries the i sub-modifier,
		// and cased applies to string values only.
		re := "|re"
		if c.CaseInsensitive {
			re = "|re|i"
		}
		return []map[string]any{{field + re: listOrScalar(values)}}, true
	case "startsWith":
		return []map[string]any{{field + "|startswith" + casedSuffix: listOrScalar(values)}}, true
	case "endsWith":
		return []map[string]any{{field + "|endswith" + casedSuffix: listOrScalar(values)}}, true
	case "stringContains":
		return []map[string]any{{field + "|contains" + casedSuffix: listOrScalar(values)}}, true
	case "==", "=", ":", "in", "like", "wildcard":
		return shapeGroupedUnits(field, values, casedSuffix), true
	default:
		return nil, false
	}
}

// shapeGroupedUnits splits a value list into one Sigma selection per wildcard
// shape (plain / contains / startswith / endswith / exists), so a mixed list
// like ("a*", "*b*", "c") round-trips exactly instead of being forced to a
// single modifier.
func shapeGroupedUnits(field string, values []string, casedSuffix string) []map[string]any {
	type group struct {
		mod  string
		vals []string
	}
	var order []string
	groups := map[string]*group{}
	add := func(mod, v string) {
		g, ok := groups[mod]
		if !ok {
			g = &group{mod: mod}
			groups[mod] = g
			order = append(order, mod)
		}
		g.vals = append(g.vals, v)
	}
	for _, v := range values {
		body := strings.Trim(v, "*")
		if body == "" && strings.Contains(v, "*") {
			add("__exists__", "*")
			continue
		}
		pre := strings.HasPrefix(v, "*")
		suf := strings.HasSuffix(v, "*")
		switch {
		case pre && suf:
			add("|contains"+casedSuffix, body)
		case pre:
			add("|endswith"+casedSuffix, body)
		case suf:
			add("|startswith"+casedSuffix, body)
		default:
			add(casedSuffix, v)
		}
	}
	var units []map[string]any
	for _, mod := range order {
		if mod == "__exists__" {
			units = append(units, map[string]any{field: "*"})
			continue
		}
		units = append(units, map[string]any{field + mod: listOrScalar(groups[mod].vals)})
	}
	return units
}

// ---------------------------------------------------------------------------
// Canonical folding for round-trip comparison
// ---------------------------------------------------------------------------

// canonFromSigma folds a Sigma condition into canonical conditions.
func canonFromSigma(c sigma.Condition) []canonCond {
	if c.Field == "" || c.Operator == "keyword" {
		return nil
	}
	if c.WildcardValue != nil {
		pattern, ok := sigmaWildcardLucene(c.WildcardValue)
		if !ok {
			return nil
		}
		return []canonCond{{Field: lc(c.Field), Op: "lucene", Value: pattern, Negated: c.Negated, CI: !c.CaseSensitive}}
	}
	ci := !c.CaseSensitive
	values := c.Alternatives
	if len(values) == 0 {
		values = []string{c.Value}
	}
	var op string
	switch strings.ToLower(c.Operator) {
	case "=", "":
		return wildcardCanon(c.Field, values, c.Negated, ci)
	case "contains", "startswith", "endswith":
		// Build the full wildcard pattern the modifier implies and analyze it
		// uniformly, so a value carrying its own wildcards (endswith '\wmi*')
		// or an empty value (contains '') canonicalizes like the EQL side.
		return patternCanon(c.Field, strings.ToLower(c.Operator), values, c.Negated, ci)
	case "matches":
		op = "matches"
	case "cidrmatch":
		op = "cidrmatch"
	case ">":
		op = "gt"
	case ">=":
		op = "ge"
	case "<":
		op = "lt"
	case "<=":
		op = "le"
	case "exists":
		if isTrue(c.Value) {
			return []canonCond{{Field: lc(c.Field), Op: "exists_true", Negated: c.Negated}}
		}
		return []canonCond{{Field: lc(c.Field), Op: "exists_false", Negated: c.Negated}}
	case "fieldref":
		return []canonCond{{Field: lc(c.Field), Op: "fieldref", Value: lc(c.Value), Negated: c.Negated}}
	default:
		return nil
	}
	return valueCanon(c.Field, op, values, c.Negated, ci)
}

// canonFromEQL folds an EQL condition into canonical conditions.
func canonFromEQL(c eql.Condition) []canonCond {
	ci := c.CaseInsensitive
	// Field-to-field comparison is a Sigma fieldref, not a value match.
	if c.ValueIsField {
		return []canonCond{{Field: lc(c.Field), Op: "fieldref", Value: lc(c.Value), Negated: c.Negated}}
	}
	// Null existence checks take priority — they are not value matches.
	if c.Value == "null" && len(c.Alternatives) == 0 {
		switch c.Operator {
		case "==", "=":
			return []canonCond{{Field: lc(c.Field), Op: "exists_false", Negated: c.Negated}}
		case "!=":
			return []canonCond{{Field: lc(c.Field), Op: "exists_true", Negated: c.Negated}}
		}
	}
	values := c.Alternatives
	if len(values) == 0 {
		values = []string{c.Value}
	}
	switch c.Operator {
	case "==", "=", ":", "in", "like", "wildcard":
		return wildcardCanon(c.Field, values, c.Negated, ci)
	case "regex", "match":
		out := make([]canonCond, 0, len(values))
		for _, v := range values {
			out = append(out, canonCond{Field: lc(c.Field), Op: "lucene", Value: v, Negated: c.Negated, CI: ci})
		}
		return out
	case "cidrMatch", "cidrmatch":
		return valueCanon(c.Field, "cidrmatch", values, c.Negated, ci)
	case "startsWith":
		return patternCanon(c.Field, "startswith", values, c.Negated, ci)
	case "endsWith":
		return patternCanon(c.Field, "endswith", values, c.Negated, ci)
	case "stringContains":
		return patternCanon(c.Field, "contains", values, c.Negated, ci)
	case ">":
		return valueCanon(c.Field, "gt", values, c.Negated, ci)
	case ">=":
		return valueCanon(c.Field, "ge", values, c.Negated, ci)
	case "<":
		return valueCanon(c.Field, "lt", values, c.Negated, ci)
	case "<=":
		return valueCanon(c.Field, "le", values, c.Negated, ci)
	case "!=":
		// field != v  ==  not (field == v)
		return wildcardCanon(c.Field, values, !c.Negated, ci)
	default:
		return nil
	}
}

// textOps are the match operators for which case-sensitivity is meaningful.
var textOps = map[string]bool{
	"eq": true, "contains": true, "startswith": true, "endswith": true, "matches": true,
}

// stripEdgeWildcards removes the wildcards a positional operator already
// implies (a `contains` value needn't be written `*x*`), so the two dialects'
// values compare equal regardless of redundant edge stars.
func stripEdgeWildcards(op, v string) string {
	switch op {
	case "contains":
		return strings.Trim(v, "*")
	case "startswith":
		return strings.TrimRight(v, "*")
	case "endswith":
		return strings.TrimLeft(v, "*")
	default:
		return v
	}
}

// wildcardCanon turns equality-like values into eq/contains/startswith/
// endswith canonical conditions based on wildcard placement. A value that is
// only wildcards (e.g. "*") means "field exists" rather than a text match.
func wildcardCanon(field string, values []string, negated, ci bool) []canonCond {
	var out []canonCond
	for _, v := range values {
		if v == "null" {
			continue
		}
		body := strings.Trim(v, "*")
		if isAllStars(v) {
			// All-'*' value: field exists / has any value.
			out = append(out, canonCond{Field: lc(field), Op: "exists_true", Negated: negated})
			continue
		}
		pre := strings.HasPrefix(v, "*")
		suf := strings.HasSuffix(v, "*")
		op := "eq"
		switch {
		case pre && suf && len(v) > 1:
			op = "contains"
		case pre:
			op = "endswith"
		case suf:
			op = "startswith"
		}
		body = stripEdgeWildcards(op, v)
		out = append(out, canonCond{Field: lc(field), Op: op, Value: canonValue(body, ci), Negated: negated, CI: ci})
	}
	return out
}

// patternCanon canonicalizes a positional string match (contains / startswith
// / endswith) by materializing the full wildcard pattern the operator implies
// and running it through wildcardCanon, so values that carry their own
// wildcards or are empty collapse to the same shape on both dialects.
func patternCanon(field, op string, values []string, negated, ci bool) []canonCond {
	patterns := make([]string, len(values))
	for i, v := range values {
		switch op {
		case "contains":
			patterns[i] = "*" + v + "*"
		case "startswith":
			patterns[i] = v + "*"
		case "endswith":
			patterns[i] = "*" + v
		default:
			patterns[i] = v
		}
	}
	return wildcardCanon(field, patterns, negated, ci)
}

func valueCanon(field, op string, values []string, negated, ci bool) []canonCond {
	// Case-sensitivity only matters for text matches; force it off elsewhere
	// (cidrmatch, numeric comparisons) so the two dialects agree.
	if !textOps[op] {
		ci = false
	}
	var out []canonCond
	for _, v := range values {
		// A text match whose value is only '*' wildcards means "field exists".
		// A '?' is a real single-character match, so it is NOT existence.
		if textOps[op] && isAllStars(v) {
			out = append(out, canonCond{Field: lc(field), Op: "exists_true", Negated: negated})
			continue
		}
		v = stripEdgeWildcards(op, v)
		out = append(out, canonCond{Field: lc(field), Op: op, Value: canonValue(v, ci), Negated: negated, CI: ci})
	}
	return out
}

// compareCanon returns conditions in want missing from got, and vice versa.
func compareCanon(want, got []canonCond) (missing, extra []canonCond) {
	return diffCanon(want, got), diffCanon(got, want)
}

func diffCanon(a, b []canonCond) []canonCond {
	set := map[string]bool{}
	for _, c := range b {
		set[c.key()] = true
	}
	var out []canonCond
	seen := map[string]bool{}
	for _, c := range a {
		if !set[c.key()] && !seen[c.key()] {
			seen[c.key()] = true
			out = append(out, c)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// small helpers
// ---------------------------------------------------------------------------

func lc(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// canonValue normalizes a match value so the two dialects compare equal:
// backslashes collapsed (Sigma vs EQL escaping), typographic dashes folded to
// ASCII (EQL's NormalizeQuery rewrites them), and case folded for
// case-insensitive matches.
func canonValue(v string, ci bool) string {
	v = strings.ReplaceAll(v, "\\\\", "\\")
	v = typographicFolder.Replace(v)
	if ci {
		v = strings.ToLower(v)
	}
	return v
}

// typographicFolder maps the characters EQL's NormalizeQuery rewrites back to
// their ASCII forms, so a Sigma value and its EQL round-trip compare equal.
var typographicFolder = strings.NewReplacer(
	"–", "-", "—", "-", "−", "-", // en/em dash, minus sign
	"’", "'", "‘", "'", "‚", "'", "‛", "'", // curly single quotes
	"“", `"`, "”", `"`, "„", `"`, "‟", `"`, // curly double quotes
)

// isAllStars reports whether a value consists only of '*' characters (one or
// more), i.e. a wildcard that matches any non-null value — Sigma/EQL existence.
func isAllStars(v string) bool {
	if v == "" {
		return false
	}
	return strings.Trim(v, "*") == ""
}

func eqlFieldName(f string) string {
	// EQL field names may contain dots already; a Sigma field with spaces or
	// hyphens needs backticks to be a valid EQL identifier path.
	if f == "" {
		return f
	}
	needsQuote := false
	for i := 0; i < len(f); i++ {
		ch := f[i]
		if ch == '_' || ch == '.' || (ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') {
			continue
		}
		needsQuote = true
		break
	}
	if needsQuote {
		return "`" + strings.ReplaceAll(f, "`", "``") + "`"
	}
	return f
}

func anyWildcard(values []string) bool {
	for _, v := range values {
		if strings.ContainsAny(v, "*?") {
			return true
		}
	}
	return false
}

func quoteList(values []string) string {
	if len(values) == 1 {
		return eqlQuote(values[0])
	}
	return "(" + strings.Join(quoteEach(values), ", ") + ")"
}

func quoteEach(values []string) []string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = eqlQuote(v)
	}
	return out
}

// eqlQuote renders a string as an EQL double-quoted literal. Unlike
// strconv.Quote it writes non-ASCII runes literally (EQL has no \uXXXX escape;
// its unicode escape is \u{...}), so values survive re-parsing intact.
func eqlQuote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(&b, `\u{%x}`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func numLiteral(v string) string {
	if _, err := strconv.ParseFloat(v, 64); err == nil {
		return v
	}
	return strconv.Quote(v)
}

func isTrue(v string) bool { return strings.EqualFold(strings.TrimSpace(v), "true") }

func listOrScalar(values []string) any {
	if len(values) == 1 {
		return values[0]
	}
	out := make([]any, len(values))
	for i, v := range values {
		out[i] = v
	}
	return out
}

// sortedCanon returns a stable, deduped rendering for reporting.
func sortedCanon(cs []canonCond) []string {
	var out []string
	seen := map[string]bool{}
	for _, c := range cs {
		if seen[c.key()] {
			continue
		}
		seen[c.key()] = true
		out = append(out, c.key())
	}
	sort.Strings(out)
	return out
}

// reportUnsupported prints stable, explicit exclusion reasons for offline runs.
func reportUnsupported(direction string, counts map[translateability]int) {
	keys := make([]string, 0, len(counts))
	for reason := range counts {
		keys = append(keys, string(reason))
	}
	sort.Strings(keys)
	for _, reason := range keys {
		fmt.Printf("%s skipped: %s=%d\n", direction, reason, counts[translateability(reason)])
	}
}
