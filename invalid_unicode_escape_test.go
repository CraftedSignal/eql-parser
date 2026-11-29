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

func TestInvalidUnicodeEscapeAuthoredPosition(t *testing.T) {
	for _, ending := range []string{"\n", "\r\n", "\r"} {
		for _, prefix := range []string{"é", "😀"} {
			expression := ending + `  ?name regex "` + prefix + `\u{D800}" and ?tail == "ok"`
			query := "any where" + expression
			// The backslash is authored column 17, measured in Unicode runes,
			// not UTF-8 bytes or the decoder's later closing-brace position.
			want := `line 2:17: invalid Unicode character code "D800"`
			for api, parse := range map[string]func(string) (*Query, error){"parse": Parse, "parse context": func(q string) (*Query, error) { return ParseContext(context.Background(), q) }} {
				_, err := parse(query)
				if err == nil || err.Error() != want {
					t.Errorf("%s position for %q: got %v want %s", api, query, err, want)
				}
			}
			for api, parse := range map[string]func(string) (Expr, error){"expression": ParseExpression, "expression context": func(q string) (Expr, error) { return ParseExpressionContext(context.Background(), q) }} {
				_, err := parse(expression)
				if err == nil || err.Error() != want {
					t.Errorf("%s authored position: got %v want %s", api, err, want)
				}
			}
			for api, r := range unicodeEscapePublicResults(query) {
				if len(r.errors) != 1 || r.errors[0] != want {
					t.Errorf("%s authored position: got %v want %s", api, r.errors, want)
				}
			}
		}
	}
}

func TestInvalidUnicodeEscapePreservesFollowingCondition(t *testing.T) {
	for _, op := range []string{"and", "or"} {
		expression := `?name regex "é\u{D800}" ` + op + ` ?tail == "ok"`
		query := "any where " + expression
		for api, parse := range map[string]func(string) (*Query, error){"parse": Parse, "parse context": func(q string) (*Query, error) { return ParseContext(context.Background(), q) }} {
			ast, err := parse(query)
			if err == nil || ast == nil || !strings.HasSuffix(ast.String(), op+` ?tail == "ok"`) {
				t.Errorf("%s lost following AST condition: %v / %+v", api, err, ast)
			}
		}
		for api, parse := range map[string]func(string) (Expr, error){"expression": ParseExpression, "expression context": func(q string) (Expr, error) { return ParseExpressionContext(context.Background(), q) }} {
			ast, err := parse(expression)
			if err == nil || ast == nil || !strings.HasSuffix(ExprString(ast), op+` ?tail == "ok"`) {
				t.Errorf("%s lost following AST expression: %v / %+v", api, err, ast)
			}
		}
		for api, r := range unicodeEscapePublicResults(query) {
			if len(r.errors) != 1 || len(r.conditions) != 2 {
				t.Fatalf("%s recovery count: %+v", api, r)
			}
			first, tail := r.conditions[0], r.conditions[1]
			if first.Field != "name" || first.Value != "é�" || !first.IsOptional || tail.Field != "tail" || tail.Operator != "==" || tail.Value != "ok" || !tail.IsOptional || tail.Negated || tail.RHS == nil || tail.RHS.Kind != OperandString || tail.RHS.Text != "ok" || tail.LogicalOp != strings.ToUpper(op) {
				t.Errorf("%s changed recovered/following predicates: %+v", api, r.conditions)
			}
		}
		for _, r := range []*ParseResult{ExtractConditions(query), ExtractConditionsContext(context.Background(), query)} {
			if r.Expression == nil || r.Expression.Operator != BooleanOperator(op) || len(r.Expression.Children) != 2 || r.Expression.Children[0].ConditionIndex != 0 || r.Expression.Children[1].ConditionIndex != 1 {
				t.Fatalf("recovery lost parsed Boolean ownership: %+v", r.Expression)
			}
		}
		for _, r := range []*SemanticQuery{AnalyzeQuery(query), AnalyzeQueryContext(context.Background(), query)} {
			if r.Expression == nil || r.Expression.Operator != BooleanOperator(op) || len(r.Expression.Children) != 2 || r.Expression.Children[1].Condition == nil || r.Expression.Children[1].Condition.Field != "tail" || r.Expression.Children[1].Condition.Value != "ok" {
				t.Fatalf("recovery lost semantic following condition: %+v", r.Expression)
			}
		}
	}
}
