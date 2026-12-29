package eql

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// MaxInputSize is the largest query Parse and ExtractConditions accept.
const MaxInputSize = 1 << 20 // 1 MiB

// maxExprDepth bounds expression nesting to keep hostile inputs from
// exhausting the stack.
const maxExprDepth = 200

// ErrEmptyQuery is returned when the input contains no tokens.
var ErrEmptyQuery = errors.New("empty query")

// ErrInputTooLarge is returned when the input exceeds MaxInputSize.
var ErrInputTooLarge = errors.New("input exceeds maximum size")

// ErrInvalidUTF8 is returned when query text contains malformed UTF-8.
var ErrInvalidUTF8 = errors.New("query contains invalid UTF-8")

// Parse parses a single EQL statement and returns its AST. The parser is
// tolerant: it recovers from many errors and still produces a partial AST,
// but any problem encountered is reported in the returned error (the AST is
// still valid to inspect). Input is parsed as-is; use NormalizeQuery first
// for content pasted from documents.
func Parse(query string) (*Query, error) {
	return ParseContext(context.Background(), query)
}

// ParseContext is Parse with cooperative cancellation and per-call budgets.
func ParseContext(ctx context.Context, query string) (q *Query, err error) {
	defer func() {
		if value := recover(); value != nil {
			q, err = &Query{}, recoveredParseError(value)
		}
	}()
	q, errs, failure := parseTolerantWithBudget(query, newParseBudget(ctx))
	if failure != nil {
		return q, failure
	}
	if len(errs) > 0 {
		return q, errors.New(strings.Join(errs, "; "))
	}
	return q, nil
}

// ParseExpression parses a standalone boolean expression (no event category,
// sequences, or pipes).
func ParseExpression(input string) (Expr, error) {
	return ParseExpressionContext(context.Background(), input)
}

// ParseExpressionContext is ParseExpression with cooperative cancellation.
func ParseExpressionContext(ctx context.Context, input string) (expression Expr, err error) {
	defer func() {
		if value := recover(); value != nil {
			expression, err = nil, recoveredParseError(value)
		}
	}()
	budget := newParseBudget(ctx)
	budget.check(0)
	if len(input) > MaxInputSize {
		return nil, ErrInputTooLarge
	}
	if !utf8.ValidString(input) {
		return nil, ErrInvalidUTF8
	}
	lex := newLexerWithBudget(input, budget)
	p := &parser{toks: lex.tokens, errs: lex.errs, budget: budget, lexical: lex.diagnostics, completeness: newParseCompleteness()}
	if p.cur().Type == TokenEOF {
		if len(p.errs) > 0 {
			return nil, errors.New(strings.Join(p.errs, "; "))
		}
		return nil, ErrEmptyQuery
	}
	e := p.parseExpression()
	if p.cur().Type != TokenEOF {
		p.errorAt(p.cur(), "unexpected trailing input")
	}
	if len(p.errs) > 0 {
		return e, errors.New(strings.Join(p.errs, "; "))
	}
	return e, nil
}

// parseTolerantWithBudget retains individual diagnostics for extraction and
// returns sentinel failures separately so error-returning APIs preserve identity.

func parseTolerantWithBudget(query string, budget *parseBudget, completeness ...*parseCompleteness) (*Query, []string, error) {
	budget.check(0)
	if len(query) > MaxInputSize {
		return &Query{}, []string{ErrInputTooLarge.Error()}, ErrInputTooLarge
	}
	if !utf8.ValidString(query) {
		return &Query{}, []string{ErrInvalidUTF8.Error()}, ErrInvalidUTF8
	}
	lex := newLexerWithBudget(query, budget)
	p := &parser{toks: lex.tokens, errs: lex.errs, budget: budget, lexical: lex.diagnostics, completeness: newParseCompleteness()}
	if len(completeness) > 0 {
		p.completeness = completeness[0]
	}
	if p.cur().Type == TokenEOF {
		if len(p.errs) > 0 {
			p.completeness.incomplete = true
			return &Query{}, p.errs, nil
		}
		p.completeness.incomplete = true
		return &Query{}, []string{ErrEmptyQuery.Error()}, ErrEmptyQuery
	}
	q := p.parseStatement()
	return q, p.errs, nil
}

type parser struct {
	budget         *parseBudget
	toks           []Token
	pos            int
	errs           []string
	depth          int
	tooDeep        bool
	lexical        []lexicalDiagnostic
	incompletePipe bool
	completeness   *parseCompleteness
}

func (p *parser) cur() Token {
	p.budget.check(1)
	// pos is maintained in [0, len(toks)-1]: next() never advances past the
	// final EOF token, so this index is always valid.
	return p.toks[p.pos]
}

func (p *parser) peekType(offset int) TokenType {
	i := p.pos + offset
	if i < len(p.toks) {
		return p.toks[i].Type
	}
	return TokenEOF
}

func (p *parser) next() Token {
	t := p.cur()
	if p.pos < len(p.toks)-1 {
		p.pos++
	}
	return t
}

func (p *parser) accept(typ TokenType) bool {
	if p.cur().Type == typ {
		p.next()
		return true
	}
	return false
}

func (p *parser) expect(typ TokenType) (Token, bool) {
	if p.cur().Type == typ {
		return p.next(), true
	}
	p.errorAt(p.cur(), "expected %s, found %s", typ, describeToken(p.cur()))
	return p.cur(), false
}

func (p *parser) errorAt(t Token, format string, args ...any) {
	p.addError(fmt.Sprintf("line %d:%d: %s", t.Line, t.Col, fmt.Sprintf(format, args...)))
}

func (p *parser) addError(message string) {
	p.budget.addOutput(len(message))
	p.errs = append(p.errs, message)
}

func describeToken(t Token) string {
	switch t.Type {
	case TokenEOF:
		return "end of query"
	case TokenIdent, TokenNumber:
		return fmt.Sprintf("%q", t.Text)
	case TokenString:
		return "string"
	default:
		return fmt.Sprintf("%q", t.Type.String())
	}
}

// ---------------------------------------------------------------------------
// Statements
// ---------------------------------------------------------------------------

func (p *parser) parseStatement() *Query {
	p.ensureCompleteness()
	p.budget.node()
	q := &Query{}
	bodyErrors, bodyStart := len(p.errs), Token{Pos: 0}
	switch {
	case p.cur().keywordIdentifier() && p.peekType(1) == TokenWhere:
		q.Body = p.parseEventQuery(false)
	default:
		switch p.cur().Type {
		case TokenSequence:
			q.Body = p.parseSequence(KindSequence)
		case TokenJoin:
			q.Body = p.parseSequence(KindJoin)
		case TokenSample:
			q.Body = p.parseSequence(KindSample)
		default:
			q.Body = p.parseEventQuery(false)
		}
	}
	p.completeness.incomplete = len(p.scopeErrors(bodyErrors, bodyStart)) > 0
	q.Pipes = p.parsePipes()
	p.completeness.incomplete = p.completeness.incomplete || p.incompletePipe
	if sequence, ok := q.Body.(*Sequence); ok && sequence.Kind == KindSample && len(q.Pipes) > 0 {
		p.addError("samples do not support pipes")
	}
	if p.tooDeep {
		// Deep-nesting bailout: discard the remainder.
		p.pos = len(p.toks) - 1
	}
	if p.cur().Type != TokenEOF {
		p.errorAt(p.cur(), "unexpected trailing input starting at %s", describeToken(p.cur()))
		p.completeness.incomplete = true
	}
	return q
}

// parseEventQuery parses `category where expr`, `any where expr`, or (when
// tolerated) a bare boolean expression. inBrackets marks sequence-term and
// lineage contexts, where a category is normally mandatory.
func (p *parser) parseEventQuery(inBrackets bool) *EventQuery {
	p.ensureCompleteness()
	p.budget.node()
	e := &EventQuery{}
	scopeStart, scopeErrors := p.cur(), len(p.errs)
	defer func() { p.completeness.recordEventErrors(e, p.scopeErrors(scopeErrors, scopeStart)) }()
	if p.cur().keywordIdentifier() && p.peekType(1) == TokenWhere {
		e.Category = p.next().Text
		p.next()
		e.Where = p.parseExpression()
		return e
	}

	// Category form requires `where` as the second token.
	switch p.cur().Type {
	case TokenAny:
		if p.peekType(1) == TokenWhere {
			p.next()
			p.next()
			e.CategoryAny = true
			e.Where = p.parseExpression()
			return e
		}
	case TokenIdent, TokenString, TokenBacktickIdent:
		if p.peekType(1) == TokenWhere {
			t := p.next()
			p.next() // where
			if t.Type == TokenIdent {
				e.Category = t.Text
			} else {
				e.Category = t.Value
			}
			e.Where = p.parseExpression()
			return e
		}
	case TokenWhere:
		if p.cur().keywordIdentifier() {
			break
		}
		// `where expr` with a missing category: tolerate.
		p.errorAt(p.cur(), "missing event category before 'where'")
		p.next()
		e.CategoryAny = true
		e.Where = p.parseExpression()
		return e
	}

	// Bare expression form (extension for stored rule fragments).
	if inBrackets {
		p.errorAt(p.cur(), "expected 'category where condition' inside brackets")
	}
	e.Bare = true
	e.Where = p.parseExpression()
	return e
}

// parseSequence parses sequence/join/sample constructs, which share a shape.
func (p *parser) parseSequence(kind SequenceKind) *Sequence {
	p.budget.node()
	s := &Sequence{Kind: kind}
	p.next() // sequence/join/sample keyword

	// Header: `by ... [with maxspan=...]` or `with maxspan=... [by ...]`.
	if p.cur().Type == TokenBy {
		s.By = p.parseByKeys()
		if p.cur().Type == TokenWith {
			s.MaxSpan = p.parseWithMaxspan(kind)
		}
	} else if p.cur().Type == TokenWith {
		s.MaxSpan = p.parseWithMaxspan(kind)
		if p.cur().Type == TokenBy {
			s.WithByOrder = true
			s.By = p.parseByKeys()
		}
	}

	// Terms.
	for {
		if p.tooDeep {
			return s
		}
		t := p.cur().Type
		if t != TokenLBrack && t != TokenMissing {
			break
		}
		// cur is '[' or '![', so parseSequenceStep always returns a step here.
		s.Steps = append(s.Steps, p.parseSequenceStep(kind))
	}

	if p.accept(TokenUntil) {
		if kind == KindSample {
			p.errorAt(p.cur(), "sample does not support until")
		}
		s.Until = p.parseSequenceStep(kind)
	}

	p.validateSequence(s)
	return s
}

// extraUntilTerms counts repeated terms before the final until term is
// removed, using the extractor's normalization eligibility.
func (p *parser) extraUntilTerms(s *Sequence) int {
	until := s.Until
	if s.Kind != KindSequence || until == nil || until.Query == nil ||
		until.Runs < 2 || until.Runs > 100 {
		return 0
	}
	p.budget.check(len(until.WithKey))
	if !strings.EqualFold(until.WithKey, "runs") {
		return 0
	}
	return until.Runs - 1
}

// Elastic applies its sequence cap after expanding runs and before removing
// the final UNTIL query. Count without expansion and stop at the limit, so
// neither large authored input nor repetition can overflow the counter.
func (p *parser) sequenceQueriesExceedLimit(s *Sequence, limit int) bool {
	count := 0
	add := func(step *SequenceStep) bool {
		p.budget.check(1)
		if step == nil {
			return false
		}
		runs := 1
		if step.Runs >= 1 && step.Runs <= 100 && strings.EqualFold(step.WithKey, "runs") {
			runs = step.Runs
		}
		if runs > limit-count {
			return true
		}
		count += runs
		return false
	}
	for _, step := range s.Steps {
		if add(step) {
			return true
		}
	}
	return add(s.Until)
}

func (p *parser) validateSequence(s *Sequence) {
	positive := 0
	missing := 0
	for _, st := range s.Steps {
		if st.Missing {
			missing++
		} else {
			positive++
		}
	}
	switch s.Kind {
	case KindSequence:
		if p.sequenceQueriesExceedLimit(s, 256) {
			p.addError("sequence cannot contain more than 256 queries")
		}
		// A single step repeated with `with runs=N` (N>=2) is a valid
		// multi-event sequence — the term matches N consecutive times.
		singleWithRuns := len(s.Steps) == 1 && s.Steps[0].Runs >= 2
		extraUntil := p.extraUntilTerms(s)
		extraUntilPositive := extraUntil
		if s.Until != nil && s.Until.Missing {
			extraUntilPositive = 0
		}
		// Only the minimum matters; never expand repeated terms or grow a
		// counter with the total authored/repeated cardinality.
		remaining := min(2, min(len(s.Steps), 2)+extraUntil)
		if len(s.Steps) == 0 || (remaining < 2 && !singleWithRuns) {
			p.addError("sequence requires at least two events")
		}
		missingBeforeUntil := missing > 0 || (s.Until != nil && s.Until.Missing && extraUntil > 0)
		if missingBeforeUntil {
			if positive == 0 && extraUntilPositive == 0 {
				p.addError("sequence with missing events requires at least one positive event")
			}
			if s.MaxSpan == "" {
				p.addError("sequence with missing events requires 'with maxspan'")
			}
		}
	case KindJoin:
		if len(s.Steps) < 2 {
			p.addError("join requires at least two events")
		}
	case KindSample:
		p.validateSampleJoinKeys(s)
		if len(s.Steps) > 5 {
			p.addError("sample cannot contain more than 5 queries")
		}
		if len(s.Steps) < 2 {
			p.addError("sample requires at least two events")
		}
		if len(s.By) == 0 {
			hasStepBy := false
			for _, st := range s.Steps {
				if len(st.By) > 0 {
					hasStepBy = true
					break
				}
			}
			if !hasStepBy {
				p.addError("sample requires join keys ('by')")
			}
		}
	}

	// Join-key arity must be consistent across all terms, including until.
	// Repetition changes event cardinality, never the number of keys per term.
	if len(s.Steps) > 0 && s.Until != nil && len(s.Steps[0].By) != len(s.Until.By) {
		p.addError(fmt.Sprintf("inconsistent join key count across %s events (until)", s.Kind))
	}
	if len(s.Steps) > 1 {
		first := len(s.By) + len(s.Steps[0].By)
		for _, st := range s.Steps[1:] {
			if len(s.By)+len(st.By) != first {
				p.addError(fmt.Sprintf("inconsistent join key count across %s events", s.Kind))
				break
			}
		}
	}
}

// validateSampleJoinKeys follows Elastic's per-term attribute-name check.
// Global and local keys share one namespace; optionality and quoting do not
// change an attribute name, but case does. Reuse of a key across terms is valid.
func (p *parser) validateSampleJoinKeys(s *Sequence) {
	global := make(map[string]bool)
	name := func(e Expr) (string, bool) {
		p.budget.check(1)
		field, ok := unwrap(e).(*Field)
		// Legacy expression keys retain their existing contract.
		if !ok {
			return "", false
		}
		bound := 0
		for _, segment := range field.Path {
			p.budget.check(1 + len(segment.Name))
			bound += len(segment.Name) + 32 // Separator or decimal index.
		}
		p.budget.reserveRenderBytes(bound)
		return field.Name(), true
	}
	for _, key := range s.By {
		n, ok := name(key)
		if !ok {
			continue
		}
		if global[n] {
			p.addError("duplicate sample join key")
			return
		}
		global[n] = true
	}
	for _, step := range s.Steps {
		p.budget.check(1)
		local := make(map[string]bool)
		for _, key := range step.By {
			n, ok := name(key)
			if !ok {
				continue
			}
			if global[n] || local[n] {
				p.addError("duplicate sample join key")
				return
			}
			local[n] = true
		}
	}
}

func (p *parser) parseSequenceStep(kind SequenceKind) *SequenceStep {
	p.ensureCompleteness()
	p.budget.node()
	st := &SequenceStep{}
	scopeStart, scopeErrors := p.cur(), len(p.errs)
	defer func() {
		if st.Query != nil {
			p.completeness.recordEventErrors(st.Query, p.scopeErrors(scopeErrors, scopeStart, p.consumedBoundary()))
		}
	}()
	switch p.cur().Type {
	case TokenMissing:
		st.Missing = true
		if kind != KindSequence {
			p.errorAt(p.cur(), "missing events (![...]) are only supported in sequence")
		}
		p.next()
	case TokenLBrack:
		p.next()
	default:
		p.errorAt(p.cur(), "expected '[' to open a %s event", kind)
		return nil
	}

	st.Query = p.parseEventQuery(true)
	if _, ok := p.expect(TokenRBrack); !ok {
		// Recovery: skip to the next plausible boundary.
		p.skipTo(TokenRBrack, TokenLBrack, TokenMissing, TokenUntil, TokenPipe)
		p.accept(TokenRBrack)
	}

	if p.cur().Type == TokenBy {
		st.By = p.parseByKeys()
	}

	// `with runs=N` (sequence only; the grammar allows any key, ES accepts
	// only "runs").
	if p.cur().Type == TokenWith && p.peekType(1) != TokenMaxspan {
		p.next()
		keyTok := p.cur()
		if keyTok.Type != TokenIdent {
			p.errorAt(keyTok, "expected modifier name after 'with'")
			return st
		}
		p.next()
		st.WithKey = keyTok.Value
		if !strings.EqualFold(keyTok.Value, "runs") {
			p.errorAt(keyTok, "unknown event modifier %q (expected 'runs')", keyTok.Value)
		} else if kind != KindSequence {
			p.errorAt(keyTok, "%s does not support 'with runs'", kind)
		}
		if _, ok := p.expect(TokenAssign); !ok {
			return st
		}
		numTok, ok := p.expect(TokenNumber)
		if !ok {
			return st
		}
		n, err := strconv.Atoi(numTok.Text)
		if err != nil {
			p.errorAt(numTok, "runs value must be an integer")
			return st
		}
		st.Runs = n
		if strings.EqualFold(keyTok.Value, "runs") && (n < 1 || n > 100) {
			p.errorAt(numTok, "runs value must be between 1 and 100")
		}
	}
	return st
}

func (p *parser) parseByKeys() []Expr {
	p.next() // by
	var keys []Expr
	for {
		if p.tooDeep {
			return keys
		}
		keys = append(keys, p.parseExpression())
		if !p.accept(TokenComma) {
			break
		}
	}
	return keys
}

func (p *parser) parseWithMaxspan(kind SequenceKind) string {
	p.next() // with
	if kind != KindSequence {
		p.errorAt(p.cur(), "%s does not support maxspan", kind)
	}
	if _, ok := p.expect(TokenMaxspan); !ok {
		p.skipTo(TokenLBrack, TokenMissing, TokenBy, TokenPipe)
		return ""
	}
	if _, ok := p.expect(TokenAssign); !ok {
		return ""
	}
	numTok, ok := p.expect(TokenNumber)
	if !ok {
		return ""
	}
	// Elastic requires a positive integer literal here. Validate the authored
	// decimal spelling without converting its magnitude: the duration helper
	// independently handles representable millisecond projections and overflow.
	p.budget.check(len(numTok.Text) + 1)
	if strings.ContainsAny(numTok.Text, ".eE") || strings.TrimLeft(numTok.Text, "0") == "" {
		p.errorAt(numTok, "maxspan requires a positive integer literal")
	}
	span := numTok.Text
	// Optional time unit written as a trailing identifier (30s lexes as
	// number 30 + identifier s).
	if p.cur().Type == TokenIdent && isTimeUnit(p.cur().Value) {
		span += p.next().Value
	} else if p.cur().Type == TokenIdent {
		p.errorAt(p.cur(), "unknown time unit %q", p.cur().Value)
		p.next()
	} else {
		p.errorAt(numTok, "maxspan duration requires a time unit (e.g. 30s)")
	}
	return span
}

func isTimeUnit(s string) bool {
	// Elasticsearch's modern maxspan spellings are exact lowercase units.
	// Check them before the legacy prefixes: in Endgame's prefix parser, "ms"
	// also matches minute after its trailing s is stripped.
	switch s {
	case "ms", "s", "m", "h", "d":
		return true
	}
	if s == "" {
		return false
	}
	_, ok := legacyMaxSpanUnit(s)
	return ok
}

// legacyMaxSpanUnit reproduces Endgame EQL's case-sensitive unit matching:
// it strips trailing s characters and accepts a prefix of one of these names.
func legacyMaxSpanUnit(unit string) (string, bool) {
	prefix := strings.TrimRight(unit, "s")
	if prefix == "" {
		prefix = "s"
	}
	for _, candidate := range []struct {
		name string
		unit string
	}{
		{"second", "second"},
		{"minute", "minute"},
		{"hour", "hour"},
		{"hr", "hour"},
		{"day", "day"},
	} {
		if strings.HasPrefix(candidate.name, prefix) {
			return candidate.unit, true
		}
	}
	return "", false
}

// MaxSpanDuration converts a maxspan value like "30s" or "2h" to
// milliseconds. Returns false when the text is not a recognized duration or
// its milliseconds do not fit in an int64.
func MaxSpanDuration(span string) (int64, bool) {
	if span == "" {
		return 0, false
	}
	i := 0
	for i < len(span) && span[i] >= '0' && span[i] <= '9' {
		i++
	}
	if i < len(span) && span[i] == '.' {
		i++
		for i < len(span) && span[i] >= '0' && span[i] <= '9' {
			i++
		}
	}
	if i < len(span) && (span[i] == 'e' || span[i] == 'E') {
		exponentStart := i
		i++
		if i < len(span) && (span[i] == '+' || span[i] == '-') {
			i++
		}
		exponentDigits := i
		for i < len(span) && span[i] >= '0' && span[i] <= '9' {
			i++
		}
		if i == exponentDigits {
			i = exponentStart
		}
	}
	unit := strings.ToLower(span[i:])
	// Explicit whole-millisecond units can be multiplied exactly. Keep the
	// decimal, sub-millisecond and unitless compatibility paths below.
	if i > 0 && unit != "" && !strings.ContainsAny(span[:i], ".eE") {
		if multiplier, ok := maxSpanMillisecondsMultiplier(unit); ok && multiplier >= 1 && math.Trunc(multiplier) == multiplier {
			factor := uint64(multiplier)
			value, err := strconv.ParseUint(span[:i], 10, 63)
			if err != nil || value > uint64(math.MaxInt64)/factor {
				return 0, false
			}
			return int64(value * factor), true
		}
	}
	num, err := strconv.ParseFloat(span[:i], 64)
	if err != nil {
		return 0, false
	}
	mult, ok := maxSpanMillisecondsMultiplier(unit)
	if !ok {
		return 0, false
	}
	ms := num * mult
	if ms >= math.MaxInt64 {
		return 0, false
	}
	return int64(ms), true
}

// maxSpanMillisecondsMultiplier includes public helper compatibility spellings
// (case-folded units, micros, nanos, and a bare number) as well as exact modern
// units and legacy Endgame prefixes used by parsed maxspan clauses.
func maxSpanMillisecondsMultiplier(unit string) (float64, bool) {
	switch unit {
	case "ms":
		return 1, true
	case "micros":
		return 0.001, true
	case "nanos":
		return 0.000001, true
	case "":
		return 1000, true
	}
	canonical, ok := legacyMaxSpanUnit(unit)
	if !ok {
		return 0, false
	}
	switch canonical {
	case "second":
		return 1000, true
	case "minute":
		return 60 * 1000, true
	case "hour":
		return 60 * 60 * 1000, true
	case "day":
		return 24 * 60 * 60 * 1000, true
	default:
		return 0, false
	}
}

func (p *parser) parsePipes() []*Pipe {
	p.ensureCompleteness()
	var pipes []*Pipe
	for p.accept(TokenPipe) {
		if p.tooDeep {
			return pipes
		}
		scopeStart, scopeErrors := p.cur(), len(p.errs)
		nameTok := p.cur()
		if nameTok.Type != TokenIdent && !nameTok.keywordIdentifier() {
			p.errorAt(nameTok, "expected pipe name after '|'")
			p.incompletePipe = true
			p.skipTo(TokenPipe)
			continue
		}
		p.next()
		p.budget.node()
		pipe := &Pipe{Name: strings.ToLower(nameTok.Value)}
		for p.cur().Type != TokenPipe && p.cur().Type != TokenEOF && !p.tooDeep {
			pipe.Args = append(pipe.Args, p.parseExpression())
			if p.accept(TokenComma) {
				if p.cur().Type == TokenPipe || p.cur().Type == TokenEOF {
					p.errorAt(p.cur(), "expected pipe argument after ','")
				}
				continue
			}
			// Legacy Endgame field-list pipes accept space-separated fields
			// (e.g. `unique pid destination_port`), not just comma-separated.
			if fieldListPipes[pipe.Name] && isFieldStart(p.cur().Type) {
				continue
			}
			break
		}
		p.validatePipe(nameTok, pipe)
		if pipe.Name == "filter" {
			p.completeness.incomplete = p.completeness.incomplete || len(p.scopeErrors(scopeErrors, scopeStart)) > 0
		}
		pipes = append(pipes, pipe)
	}
	return pipes
}

// fieldListPipes are pipes whose arguments are a list of fields, which legacy
// EQL content may separate with spaces rather than commas.
var fieldListPipes = map[string]bool{
	"unique": true, "unique_count": true, "sort": true, "count": true,
}

// isFieldStart reports whether a token can begin a field reference.
func isFieldStart(t TokenType) bool {
	return t == TokenIdent || t == TokenBacktickIdent || t == TokenOptional
}

func (p *parser) validatePipe(nameTok Token, pipe *Pipe) {
	switch pipe.Name {
	case "head", "tail":
		if len(pipe.Args) != 1 {
			p.errorAt(nameTok, "pipe %q expects exactly one argument", pipe.Name)
			return
		}
		if !validPipeInteger(pipe.Args[0], p.budget) {
			p.errorAt(nameTok, "pipe %q expects an integer argument in range 0..2147483647", pipe.Name)
		}
	case "count":
		// Endgame allowed `count field...`; zero or more args.
	case "unique", "unique_count", "sort":
		if len(pipe.Args) == 0 {
			p.errorAt(nameTok, "pipe %q expects at least one field", pipe.Name)
		}
	case "filter":
		if len(pipe.Args) != 1 {
			p.errorAt(nameTok, "pipe %q expects exactly one expression", pipe.Name)
		}
	default:
		p.errorAt(nameTok, "unknown pipe %q", pipe.Name)
	}
}

// skipTo advances until one of the given token types (or EOF) is current.
func (p *parser) skipTo(types ...TokenType) {
	for p.cur().Type != TokenEOF {
		for _, t := range types {
			if p.cur().Type == t {
				return
			}
		}
		p.next()
	}
}

// ---------------------------------------------------------------------------
// Expressions
// ---------------------------------------------------------------------------

func (p *parser) enter() bool {
	p.depth++
	if p.depth > maxExprDepth {
		if !p.tooDeep {
			p.tooDeep = true
			p.addError("expression nesting too deep")
		}
		return false
	}
	return true
}

func (p *parser) leave() { p.depth-- }

func (p *parser) parseExpression() Expr {
	if !p.enter() {
		p.depth--
		return &BadExpr{}
	}
	defer p.leave()
	return p.parseOr()
}

func (p *parser) parseOr() Expr {
	left := p.parseAnd()
	for p.cur().Type == TokenOr && !p.tooDeep {
		p.next()
		right := p.parseAnd()
		p.budget.node()
		left = &Binary{Op: "or", L: left, R: right}
	}
	return left
}

func (p *parser) parseAnd() Expr {
	left := p.parseNot()
	for p.cur().Type == TokenAnd && !p.tooDeep {
		p.next()
		right := p.parseNot()
		p.budget.node()
		left = &Binary{Op: "and", L: left, R: right}
	}
	return left
}

func (p *parser) parseNot() Expr {
	// Prefix lowercase not (and the symbolic alias) always negates an operand.
	// Infix not in is consumed by parsePredicated after its left operand.
	// In particular, uppercase IN and IN~ can begin identifier operands here.
	logicalNot := p.cur().Type == TokenNot
	if logicalNot && p.cur().keywordIdentifier() {
		// NOT(x) and NOT +/- x are reference-valid calls/arithmetic. Only
		// retain the legacy prefix alias when an adjacent operand would make
		// the identifier interpretation invalid (e.g. NOT x == 1).
		next := p.toks[minInt(p.pos+1, len(p.toks)-1)]
		logicalNot = next.fieldIdentifier() || next.Type == TokenString || next.Type == TokenNumber ||
			next.Type == TokenTrue || next.Type == TokenFalse || next.Type == TokenNull || next.Type == TokenOptional || next.Type == TokenNot
		if (next.Type == TokenIn || next.Type == TokenInTilde) && p.peekType(2) == TokenLParen {
			logicalNot = false // NOT IN (...) predicates the field named NOT.
		}
		if next.Type == TokenNot && (p.peekType(2) == TokenIn || p.peekType(2) == TokenInTilde) {
			logicalNot = false // NOT not in (...) predicates the field named NOT.
		}
	}
	if logicalNot {
		if !p.enter() {
			p.depth--
			return &BadExpr{}
		}
		defer p.leave()
		p.next()
		p.budget.node()
		return &Not{X: p.parseNot()}
	}
	return p.parseComparison()
}

func (p *parser) parsePredicated() Expr {
	v := p.parsePrimary()

	switch p.cur().Type {
	case TokenNot:
		if p.peekType(1) == TokenIn || p.peekType(1) == TokenInTilde {
			p.next()
			insensitive := p.cur().Type == TokenInTilde
			p.next()
			list := p.parseParenList()
			p.budget.node()
			return &InExpr{X: v, List: list, Negated: true, Insensitive: insensitive}
		}
	case TokenIn, TokenInTilde:
		insensitive := p.cur().Type == TokenInTilde
		p.next()
		list := p.parseParenList()
		p.budget.node()
		return &InExpr{X: v, List: list, Insensitive: insensitive}
	case TokenColon:
		p.next()
		return p.parsePatternRHS(PatternSeq, false, v)
	case TokenLike, TokenLikeTilde:
		insensitive := p.cur().Type == TokenLikeTilde
		p.next()
		return p.parsePatternRHS(PatternLike, insensitive, v)
	case TokenRegex, TokenRegexTilde:
		insensitive := p.cur().Type == TokenRegexTilde
		p.next()
		return p.parsePatternRHS(PatternRegex, insensitive, v)
	}
	return v
}

func (p *parser) parsePatternRHS(kind PatternKind, insensitive bool, x Expr) Expr {
	p.budget.node()
	pe := &PatternExpr{Kind: kind, X: x, Insensitive: insensitive}
	if p.cur().Type == TokenLParen {
		p.next()
		pe.Parenthesized = true
		for p.cur().Type != TokenRParen && p.cur().Type != TokenEOF && !p.tooDeep {
			pe.Patterns = append(pe.Patterns, p.parsePatternConstant(kind))
			if !p.accept(TokenComma) {
				break
			}
			if p.cur().Type == TokenRParen || p.cur().Type == TokenEOF {
				p.errorAt(p.cur(), "expected expression after ',' in pattern list")
			}
		}
		if _, ok := p.expect(TokenRParen); !ok {
			p.skipTo(TokenRParen, TokenPipe, TokenAnd, TokenOr, TokenRBrack)
			p.accept(TokenRParen)
		}
		if len(pe.Patterns) == 0 {
			p.addError(fmt.Sprintf("empty pattern list for %q", string(kind)))
		}
		return pe
	}
	pe.Patterns = []Expr{p.parsePatternConstant(kind)}
	return pe
}

// parsePatternConstant parses the RHS of :, like, regex — a constant per the
// grammar. Non-constants are parsed anyway (tolerance) with an error note.
func (p *parser) parsePatternConstant(kind PatternKind) Expr {
	t := p.cur()
	switch t.Type {
	case TokenString, TokenNumber, TokenTrue, TokenFalse, TokenNull:
		return p.parsePrimary()
	default:
		e := p.parseComparison()
		p.errorAt(t, "%q expects a literal value", string(kind))
		return e
	}
}

func (p *parser) parseParenList() []Expr {
	var list []Expr
	if _, ok := p.expect(TokenLParen); !ok {
		return list
	}
	for p.cur().Type != TokenRParen && p.cur().Type != TokenEOF && !p.tooDeep {
		list = append(list, p.parseExpression())
		if !p.accept(TokenComma) {
			break
		}
		if p.cur().Type == TokenRParen || p.cur().Type == TokenEOF {
			p.errorAt(p.cur(), "expected expression after ',' in list")
		}
	}
	if _, ok := p.expect(TokenRParen); !ok {
		p.skipTo(TokenRParen, TokenPipe, TokenRBrack)
		p.accept(TokenRParen)
	}
	if len(list) == 0 {
		p.addError("empty list in 'in' expression")
	}
	return list
}

func (p *parser) parseComparison() Expr {
	left := p.parseAdditive()
	op := ""
	switch p.cur().Type {
	case TokenEQ:
		op = "=="
	case TokenNEQ:
		op = "!="
	case TokenLT:
		op = "<"
	case TokenLTE:
		op = "<="
	case TokenGT:
		op = ">"
	case TokenGTE:
		op = ">="
	case TokenAssign:
		// Legacy Endgame equality; modern EQL rejects bare `=`.
		op = "=="
	default:
		return left
	}
	p.next()
	right := p.parseAdditive()
	p.budget.node()
	cmp := &Binary{Op: op, L: left, R: right}

	// Comparison chaining (a < b <= c) is invalid EQL; note it but keep
	// parsing so extraction sees both comparisons.
	switch p.cur().Type {
	case TokenEQ, TokenNEQ, TokenLT, TokenLTE, TokenGT, TokenGTE:
		p.errorAt(p.cur(), "comparison chaining is not supported; use 'and'")
		opTok := p.next()
		right2 := p.parseAdditive()
		p.budget.node()
		p.budget.node()
		return &Binary{Op: "and", L: cmp, R: &Binary{Op: opTok.Value, L: right, R: right2}}
	}
	return cmp
}

func (p *parser) parseAdditive() Expr {
	left := p.parseMultiplicative()
	for !p.tooDeep {
		var op string
		switch p.cur().Type {
		case TokenPlus:
			op = "+"
		case TokenMinus:
			op = "-"
		default:
			return left
		}
		p.next()
		right := p.parseMultiplicative()
		p.budget.node()
		left = &Binary{Op: op, L: left, R: right}
	}
	return left
}

func (p *parser) parseMultiplicative() Expr {
	left := p.parseUnary()
	for !p.tooDeep {
		var op string
		switch p.cur().Type {
		case TokenStar:
			op = "*"
		case TokenSlash:
			op = "/"
		case TokenPercent:
			op = "%"
		default:
			return left
		}
		p.next()
		right := p.parseUnary()
		p.budget.node()
		left = &Binary{Op: op, L: left, R: right}
	}
	return left
}

func (p *parser) parseUnary() Expr {
	switch p.cur().Type {
	case TokenMinus:
		if !p.enter() {
			p.depth--
			return &BadExpr{}
		}
		defer p.leave()
		p.next()
		p.budget.node()
		return &Unary{Op: "-", X: p.parseUnary()}
	case TokenPlus:
		if !p.enter() {
			p.depth--
			return &BadExpr{}
		}
		defer p.leave()
		p.next()
		p.budget.node()
		return &Unary{Op: "+", X: p.parseUnary()}
	}
	return p.parsePredicated()
}

func (p *parser) parsePrimary() Expr {
	p.budget.node()
	if p.tooDeep {
		return &BadExpr{}
	}
	t := p.cur()
	if t.keywordIdentifier() {
		if p.peekType(1) == TokenLParen {
			return p.parseCall()
		}
		if t.fieldIdentifier() {
			return p.parseField(false)
		}
	}
	switch t.Type {
	case TokenLParen:
		if !p.enter() {
			p.depth--
			p.next()
			return &BadExpr{}
		}
		defer p.leave()
		p.next()
		inner := p.parseExpression()
		if _, ok := p.expect(TokenRParen); !ok {
			p.skipTo(TokenRParen, TokenPipe, TokenRBrack, TokenLBrack)
			p.accept(TokenRParen)
		}
		return &Paren{X: inner}

	case TokenString:
		p.next()
		return &Literal{Kind: LitString, Value: t.Value, Raw: t.Raw}

	case TokenNumber:
		p.next()
		return &Literal{Kind: LitNumber, Text: t.Text}

	case TokenTrue, TokenFalse:
		p.next()
		return &Literal{Kind: LitBool, Bool: t.Type == TokenTrue}

	case TokenNull:
		p.next()
		return &Literal{Kind: LitNull}

	case TokenOptional:
		p.next()
		if !p.cur().fieldIdentifier() {
			p.errorAt(p.cur(), "expected field name after '?'")
			return &BadExpr{Near: "?"}
		}
		return p.parseField(true)

	case TokenBacktickIdent:
		return p.parseField(false)

	case TokenIdent:
		// Legacy lineage predicates: child of [...], descendant of [...],
		// event of [...].
		lower := strings.ToLower(t.Value)
		if (lower == "child" || lower == "descendant" || lower == "event") && p.peekType(1) == TokenOf {
			return p.parseLineage(lower)
		}
		// Function call only when '(' directly follows the identifier.
		if p.peekType(1) == TokenLParen {
			return p.parseCall()
		}
		return p.parseField(false)

	case TokenAny:
		// `any` as a value only appears in malformed queries; recover as a
		// field named any.
		p.next()
		p.errorAt(t, "'any' is a reserved keyword")
		return &Field{Path: []PathSeg{{Name: "any"}}}

	default:
		p.errorAt(t, "unexpected %s in expression", describeToken(t))
		p.next()
		return &BadExpr{Near: t.Text}
	}
}

func (p *parser) parseLineage(kind string) Expr {
	if !p.enter() {
		p.depth--
		return &BadExpr{}
	}
	defer p.leave()
	p.next() // child/descendant/event
	p.next() // of
	if _, ok := p.expect(TokenLBrack); !ok {
		return &BadExpr{Near: kind + " of"}
	}
	sub := p.parseEventQuery(true)
	if _, ok := p.expect(TokenRBrack); !ok {
		p.skipTo(TokenRBrack, TokenPipe)
		p.accept(TokenRBrack)
	}
	return &Lineage{Kind: kind, Sub: sub}
}

func (p *parser) parseCall() Expr {
	if !p.enter() {
		p.depth--
		return &BadExpr{}
	}
	defer p.leave()
	callStart, callErrors := p.cur(), len(p.errs)
	nameTok := p.next() // identifier
	p.next()            // (
	call := &Call{Name: nameTok.Value, Insensitive: nameTok.Tilde}
	if nameTok.keywordIdentifier() {
		call.Name = strings.TrimSuffix(nameTok.Text, "~")
		call.Insensitive = strings.HasSuffix(nameTok.Text, "~")
	}
	trailingComma := false
	for p.cur().Type != TokenRParen && p.cur().Type != TokenEOF && !p.tooDeep {
		call.Args = append(call.Args, p.parseExpression())
		if !p.accept(TokenComma) {
			break
		}
		if p.cur().Type == TokenEOF {
			p.errorAt(p.cur(), "expected expression after ',' in function call")
			break
		}
		if p.cur().Type == TokenRParen {
			trailingComma = true
		}
	}
	_, closed := p.expect(TokenRParen)
	if !closed {
		p.skipTo(TokenRParen, TokenPipe, TokenRBrack)
		p.accept(TokenRParen)
	}
	if trailingComma && closed && len(call.Args) > 0 && !p.tooDeep && len(p.scopeErrors(callErrors, callStart, p.consumedBoundary())) == 0 {
		p.ensureCompleteness()
		p.completeness.trailingCallCommaUsed = true
	}
	return call
}

// parseField parses a dotted, optionally indexed field path. The current
// token must be an identifier or backtick identifier.
func (p *parser) parseField(optional bool) Expr {
	f := &Field{Optional: optional}
	first := p.next()
	if first.Tilde {
		p.errorAt(first, "'~' is only valid on function names")
	}
	if first.Type == TokenBacktickIdent {
		f.Path = append(f.Path, PathSeg{Name: first.Value})
	} else {
		f.Path = append(f.Path, PathSeg{Name: first.Text})
	}

	for {
		switch {
		case p.cur().Type == TokenDot:
			nt := p.peekType(1)
			if nt != TokenIdent && nt != TokenBacktickIdent && !p.toks[minInt(p.pos+1, len(p.toks)-1)].isKeyword() {
				p.errorAt(p.cur(), "expected field name after '.'")
				p.next()
				return f
			}
			p.next()
			seg := p.next()
			if seg.Tilde {
				p.errorAt(seg, "'~' is only valid on function names")
			}
			name := seg.Text
			if seg.Type == TokenBacktickIdent {
				name = seg.Value
			}
			f.Path = append(f.Path, PathSeg{Name: name})

		case p.cur().Type == TokenLBrack && p.peekType(1) == TokenNumber && p.peekType(2) == TokenRBrack:
			p.next()
			numTok := p.next()
			p.next()
			idx, err := strconv.Atoi(numTok.Text)
			if err != nil {
				p.errorAt(numTok, "array index must be an integer")
				idx = 0
			}
			f.Path = append(f.Path, PathSeg{Index: idx, IsIndex: true})

		default:
			return f
		}
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
