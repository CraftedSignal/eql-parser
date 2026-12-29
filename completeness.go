package eql

import "sort"

// Diagnostics keep structured source coordinates; completeness never depends on
// parsing human-readable error messages. Lexer diagnostics are source ordered.
type lexicalDiagnostic struct {
	pos     int
	message string
}

// scopeErrors owns errors raised while parsing this scope, plus lexical errors
// inside its half-open source interval. A boundary token belongs to the next
// scope, even when it shares a line with the preceding predicate.
func (p *parser) scopeErrors(first int, start Token, boundary ...Token) []string {
	end := p.cur()
	if len(boundary) > 0 {
		end = boundary[0]
	}
	lo := sort.Search(len(p.lexical), func(i int) bool { d := p.lexical[i]; return d.pos >= start.Pos })
	hi := sort.Search(len(p.lexical), func(i int) bool { d := p.lexical[i]; return d.pos >= end.Pos })
	var errors []string
	for _, message := range p.errs[first:] {
		p.budget.node()
		p.budget.addOutput(len(message))
		errors = append(errors, message)
	}
	for _, d := range p.lexical[lo:hi] {
		p.budget.node()
		p.budget.addOutput(len(d.message))
		errors = append(errors, d.message)
	}
	return errors
}

// Metadata belongs to one parse/extraction operation, never to the public AST.
type parseCompleteness struct {
	incomplete            bool
	events                map[*EventQuery][]string
	trailingCallCommaUsed bool
}

func newParseCompleteness() *parseCompleteness {
	return &parseCompleteness{events: make(map[*EventQuery][]string)}
}

func (p *parser) ensureCompleteness() {
	if p.completeness == nil {
		p.completeness = newParseCompleteness()
	}
}

// Completed bracketed scopes end at their last consumed token, so a lexical
// error in a following comment belongs to the enclosing statement, not the term.
func (p *parser) consumedBoundary() Token {
	if p.pos == 0 {
		return p.cur()
	}
	last := p.toks[p.pos-1]
	return Token{Pos: last.Pos + len(last.Text)}
}

func (c *parseCompleteness) recordEventErrors(event *EventQuery, errors []string) {
	if len(errors) == 0 {
		delete(c.events, event)
		return
	}
	c.events[event] = errors
}
