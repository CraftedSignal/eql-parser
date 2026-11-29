package eql

import (
	"context"
	"encoding/json"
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
		// These existing permissive forms are outside this scalar check.
		{`"\q"`, `\q`}, {`"\u{zz}"`, `\u{zz}`},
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

func TestUnicodeEscapeRequiresTwoThroughEightHexDigits(t *testing.T) {
	tests := []struct {
		name, payload, value string
		valid                bool
	}{
		{name: "zero digits", payload: "", value: "�"},
		{name: "one digit", payload: "A", value: "�"},
		{name: "two digits", payload: "41", value: "A", valid: true},
		{name: "eight digits", payload: "00000041", value: "A", valid: true},
		{name: "nine digits with scalar value", payload: "000000041", value: "�"},
		{name: "very long payload", payload: strings.Repeat("0", 4096) + "41", value: "�"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			literal := `"\u{` + tc.payload + `}"`
			recovered := `\u{` + tc.payload + `}`
			lexer := newLexer(literal)
			if len(lexer.tokens) != 2 || lexer.tokens[0].Type != TokenString {
				t.Fatalf("literal did not recover as one string token: %+v", lexer.tokens)
			}
			wantValue := tc.value
			if !tc.valid {
				wantValue = recovered
			}
			if lexer.tokens[0].Value != wantValue {
				t.Errorf("decoded/recovered value = %q, want %q", lexer.tokens[0].Value, wantValue)
			}
			if tc.valid && len(lexer.errs) != 0 {
				t.Fatalf("valid width reported errors: %v", lexer.errs)
			}
			if !tc.valid && (len(lexer.errs) != 1 || !strings.Contains(lexer.errs[0], "invalid Unicode")) {
				t.Fatalf("invalid width was not reported exactly once: %v", lexer.errs)
			}
			if lexer.tokens[0].Text != literal {
				t.Errorf("recovery changed authored token text: %q", lexer.tokens[0].Text)
			}

			query := `process where process.name == "\u{` + tc.payload + `}" and process.pid == 7`
			expression := `process.name == "\u{` + tc.payload + `}" and process.pid == 7`
			if tc.valid {
				if _, err := Parse(query); err != nil {
					t.Errorf("Parse rejected valid width: %v", err)
				}
				if _, err := ParseExpression(expression); err != nil {
					t.Errorf("ParseExpression rejected valid width: %v", err)
				}
				return
			}
			for api, parse := range map[string]func(string) (*Query, error){
				"Parse":        Parse,
				"ParseContext": func(q string) (*Query, error) { return ParseContext(context.Background(), q) },
			} {
				ast, err := parse(query)
				if err == nil || !strings.Contains(err.Error(), "invalid Unicode") || ast == nil || !strings.Contains(ast.String(), tc.payload) {
					t.Errorf("%s did not reject and recover invalid width: ast=%v err=%v", api, ast, err)
				}
			}
			for api, parse := range map[string]func(string) (Expr, error){
				"ParseExpression":        ParseExpression,
				"ParseExpressionContext": func(q string) (Expr, error) { return ParseExpressionContext(context.Background(), q) },
			} {
				ast, err := parse(expression)
				if err == nil || !strings.Contains(err.Error(), "invalid Unicode") || ast == nil || !strings.Contains(ExprString(ast), tc.payload) {
					t.Errorf("%s did not reject and recover invalid width: ast=%v err=%v", api, ast, err)
				}
			}
			for api, result := range unicodeEscapePublicResults(query) {
				if len(result.errors) == 0 || !strings.Contains(strings.Join(result.errors, " "), "invalid Unicode") || len(result.conditions) != 2 || result.conditions[0].Value != recovered || result.conditions[0].RHS == nil || result.conditions[0].RHS.Text != recovered || result.conditions[1].Field != "process.pid" {
					t.Errorf("%s did not reject/recover without a partial value: %+v", api, result)
				}
			}
			parsed := ExtractConditions(query)
			parsedJSON, err := json.Marshal(parsed)
			if err != nil {
				t.Fatalf("marshal ParseResult: %v", err)
			}
			var parsedRoundTrip ParseResult
			if err := json.Unmarshal(parsedJSON, &parsedRoundTrip); err != nil {
				t.Fatalf("unmarshal ParseResult: %v", err)
			}
			if len(parsedRoundTrip.Conditions) != 2 || parsedRoundTrip.Conditions[0].Value != recovered || parsedRoundTrip.Conditions[1].Field != "process.pid" {
				t.Errorf("ParseResult JSON changed recovery: %+v", parsedRoundTrip)
			}
			semantic := AnalyzeQuery(query)
			semanticJSON, err := json.Marshal(semantic)
			if err != nil {
				t.Fatalf("marshal SemanticQuery: %v", err)
			}
			var semanticRoundTrip SemanticQuery
			if err := json.Unmarshal(semanticJSON, &semanticRoundTrip); err != nil {
				t.Fatalf("unmarshal SemanticQuery: %v", err)
			}
			if len(semanticRoundTrip.Conditions) != 2 || semanticRoundTrip.Conditions[0].Value != recovered || semanticRoundTrip.Conditions[1].Field != "process.pid" {
				t.Errorf("SemanticQuery JSON changed recovery: %+v", semanticRoundTrip)
			}
		})
	}
}

func TestUnicodeEscapeWidthValidationHonorsCancellation(t *testing.T) {
	query := `process where process.name == "\u{` + strings.Repeat("0", 10000) + `41}"`
	ctx := &checkpointContext{Context: context.Background(), remaining: 40}
	result := extractWithBudget(query, newParseBudget(ctx))
	if len(result.Errors) != 1 || result.Errors[0] != context.Canceled.Error() || len(result.Conditions) != 0 {
		t.Fatalf("escape scanning ignored cancellation: %+v", result)
	}
	if ctx.remaining != 0 {
		t.Fatalf("lexer continued after cancellation: %d checkpoints", -ctx.remaining)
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
