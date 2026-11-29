package eql

import (
	"context"
	"strings"
	"testing"
)

// Elastic rejects surrogate codes and code points beyond Unicode's maximum:
// https://github.com/elastic/elasticsearch/blob/main/x-pack/plugin/eql/src/main/java/org/elasticsearch/xpack/eql/parser/AbstractBuilder.java#L79-L105
func TestInvalidUnicodeEscapeReportsEveryAPI(t *testing.T) {
	for _, hex := range []string{"D800", "dfff", "0000D83D", "110000", "00110000", "7FFFFFFF", "FFFFFFFF"} {
		for _, template := range []string{`?name == "ESC"`, `?name : "ESC"`, `?name like~ "ESC"`, `?name regex "ESC"`, `?name regex~ ("safe","ESC")`, `?name in ("safe","ESC")`, `match(?name,"ESC")`, `concat(?name,"ESC") == "x"`} {
			expression := strings.ReplaceAll(template, "ESC", `\u{`+hex+`}`)
			query := "any where " + expression
			for api, parse := range map[string]func(string) (*Query, error){"parse": Parse, "parse context": func(q string) (*Query, error) { return ParseContext(context.Background(), q) }} {
				ast, err := parse(query)
				if err == nil || !strings.Contains(err.Error(), "invalid Unicode") || ast == nil || ast.Body == nil {
					t.Errorf("%s accepted/could not recover %s: %v", api, query, err)
				}
			}
			for api, parse := range map[string]func(string) (Expr, error){"expression": ParseExpression, "expression context": func(q string) (Expr, error) { return ParseExpressionContext(context.Background(), q) }} {
				ast, err := parse(expression)
				if err == nil || !strings.Contains(err.Error(), "invalid Unicode") || ast == nil {
					t.Errorf("%s accepted/could not recover %s: %v", api, expression, err)
				}
			}
			for api, r := range unicodeEscapePublicResults(query) {
				if !strings.Contains(strings.Join(r.errors, " "), "invalid Unicode") {
					t.Errorf("%s silently accepted %s: %v", api, query, r.errors)
				}
			}
		}
	}
}

func TestInvalidUnicodeEscapeKeepsRecovery(t *testing.T) {
	for _, literal := range []string{`"\u{D800}"`, `"\u{110000}"`, `'\u{FFFFFFFF}'`} {
		lexer := newLexer(literal)
		if len(lexer.errs) == 0 || len(lexer.tokens) != 2 || lexer.tokens[0].Type != TokenString || lexer.tokens[0].Value != "�" {
			t.Fatalf("decoded recovery changed: %s: %v / %+v", literal, lexer.errs, lexer.tokens)
		}
		for api, r := range unicodeEscapePublicResults("any where ?name regex " + literal) {
			if len(r.errors) == 0 || len(r.conditions) != 1 || !r.conditions[0].IsOptional || r.conditions[0].Value != "�" || r.conditions[0].RHS == nil || r.conditions[0].RHS.Text != "�" {
				t.Errorf("%s lost recovered operand/optional flag: %+v", api, r)
			}
		}
	}
	// Separate surrogate escapes cannot be combined into a valid character.
	lexer := newLexer(`"\u{D83D}\u{DE00}"`)
	if len(lexer.errs) != 2 || lexer.tokens[0].Value != "��" {
		t.Fatalf("surrogate pair recovery: %v / %+v", lexer.errs, lexer.tokens)
	}
}

func TestUnicodeScalarAndRawEscapeControls(t *testing.T) {
	for _, tc := range []struct{ literal, value string }{
		{`"\u{00}"`, "\x00"}, {`"\u{7F}"`, "\x7f"}, {`"\u{D7FF}"`, string(rune(0xd7ff))}, {`"\u{E000}"`, string(rune(0xe000))},
		{`"\u{FFFD}"`, "�"}, {`"\u{FFFF}"`, string(rune(0xffff))}, {`"\u{1f600}"`, "😀"}, {`"\u{10FFFF}"`, string(rune(0x10ffff))}, {`"\u{0010FFFF}"`, string(rune(0x10ffff))},
		{`"""\u{D800}"""`, `\u{D800}`}, {`?"\u{110000}"`, `\u{110000}`}, {`"\\u{FFFFFFFF}"`, `\u{FFFFFFFF}`},
		// These existing legacy/permissive forms are outside this scalar check.
		{`"\u{a}"`, "\n"}, {`"\q"`, `\q`}, {`"\u{zz}"`, `\u{zz}`},
	} {
		query := "any where ?name regex " + tc.literal
		ast, err := Parse(query)
		if err != nil {
			t.Fatalf("valid/permissive literal %s: %v", tc.literal, err)
		}
		if _, err := Parse(ast.String()); err != nil {
			t.Fatalf("canonical control: %v", err)
		}
		if _, err := ParseContext(context.Background(), query); err != nil {
			t.Fatalf("context control: %v", err)
		}
		expression := "?name regex " + tc.literal
		if _, err := ParseExpression(expression); err != nil {
			t.Fatalf("expression control: %v", err)
		}
		if _, err := ParseExpressionContext(context.Background(), expression); err != nil {
			t.Fatalf("context expression control: %v", err)
		}
		for api, r := range unicodeEscapePublicResults(query) {
			if len(r.errors) != 0 || len(r.conditions) != 1 || r.conditions[0].Value != tc.value || r.conditions[0].RHS == nil || r.conditions[0].RHS.Kind != OperandString || r.conditions[0].RHS.Text != tc.value || !r.conditions[0].IsOptional {
				t.Errorf("%s %s: %+v", api, tc.literal, r)
			}
		}
	}
}

type unicodeEscapeResult struct {
	conditions []Condition
	errors     []string
}

func unicodeEscapePublicResults(query string) map[string]unicodeEscapeResult {
	r, rc := ExtractConditions(query), ExtractConditionsContext(context.Background(), query)
	s, sc := AnalyzeQuery(query), AnalyzeQueryContext(context.Background(), query)
	return map[string]unicodeEscapeResult{"extract": {r.Conditions, r.Errors}, "extract context": {rc.Conditions, rc.Errors}, "analyze": {s.Conditions, s.Errors}, "analyze context": {sc.Conditions, sc.Errors}}
}
