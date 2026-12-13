package eql

import (
	"context"
	"reflect"
	"testing"
)

// Elastic's EqlBase.g4 spells true/false/null literals in lowercase and its
// EqlParser feeds the original input directly to the lexer (no case folding).
// https://github.com/elastic/elasticsearch/blob/main/x-pack/plugin/eql/src/main/antlr/EqlBase.g4
func TestLiteralNamedFieldsRetainCaseAcrossPublicAPIs(t *testing.T) {
	for _, name := range []string{"TRUE", "True", "tRuE", "FALSE", "False", "fAlSe", "NULL", "Null", "nUlL"} {
		for _, optional := range []bool{false, true} {
			field := name
			if optional {
				field = "?" + field
			}
			for _, reversed := range []bool{false, true} {
				expression := field + ` == "x"`
				if reversed {
					expression = `"x" == ` + field
				}
				query := "process where " + expression
				parses := map[string]func() (Expr, error){
					"parse": func() (Expr, error) {
						q, e := Parse(query)
						if e != nil {
							return nil, e
						}
						return q.Body.(*EventQuery).Where, nil
					},
					"parse context": func() (Expr, error) {
						q, e := ParseContext(context.Background(), query)
						if e != nil {
							return nil, e
						}
						return q.Body.(*EventQuery).Where, nil
					},
					"expression":         func() (Expr, error) { return ParseExpression(expression) },
					"expression context": func() (Expr, error) { return ParseExpressionContext(context.Background(), expression) },
				}
				for api, parse := range parses {
					ast, err := parse()
					if err != nil {
						t.Errorf("%s %s: %v", api, query, err)
						continue
					}
					binary, ok := ast.(*Binary)
					if !ok {
						t.Fatalf("%s not comparison: %#v", api, ast)
					}
					operand := binary.L
					if reversed {
						operand = binary.R
					}
					f, ok := operand.(*Field)
					if !ok || f.Name() != name || f.Optional != optional {
						t.Errorf("%s changed field %s: %#v", api, query, operand)
					}
					again, err := ParseExpression(ExprString(ast))
					if err != nil || !reflect.DeepEqual(ast, again) {
						t.Errorf("%s roundtrip %s: %v", api, query, err)
					}
				}
				check := func(api string, conditions []Condition, errors []string) {
					if len(errors) != 0 || len(conditions) != 1 {
						t.Errorf("%s %s errors=%v conditions=%+v", api, query, errors, conditions)
						return
					}
					c := conditions[0]
					if c.Field != name || c.IsOptional != optional || c.Value != "x" || c.RHS == nil || c.RHS.Kind != OperandString {
						t.Errorf("%s changed field meaning %s: %+v", api, query, c)
					}
				}
				r := ExtractConditions(query)
				check("extract", r.Conditions, r.Errors)
				r = ExtractConditionsContext(context.Background(), query)
				check("extract context", r.Conditions, r.Errors)
				s := AnalyzeQuery(query)
				check("analyze", s.Conditions, s.Errors)
				s = AnalyzeQueryContext(context.Background(), query)
				check("analyze context", s.Conditions, s.Errors)
			}
		}
	}
}

func TestLiteralNamedRHSAndBooleanOwnership(t *testing.T) {
	q := `process where not (Flag == ?TRUE or Marker == 1)`
	r := ExtractConditions(q)
	s := AnalyzeQueryContext(context.Background(), q)
	for api, conditions := range map[string][]Condition{"extract": r.Conditions, "semantic": s.Conditions} {
		if len(conditions) != 2 {
			t.Errorf("%s lost Boolean branch: %+v", api, conditions)
			continue
		}
		c := conditions[0]
		if c.Field != "Flag" || !c.ValueIsField || c.Value != "TRUE" || !c.Negated || c.RHS == nil || c.RHS.Kind != OperandField || c.RHS.Text != "TRUE" || !c.RHS.Optional || !conditions[1].Negated {
			t.Errorf("%s rewrote optional RHS: %+v", api, conditions)
		}
	}
	if len(r.Errors)+len(s.Errors) != 0 || r.Expression == nil || r.Expression.Operator != BooleanValue || r.Expression.Value == nil || r.Expression.Value.Expression.Kind != ValueNot || s.Expression == nil || s.Expression.Operator != BooleanValue || s.Expression.Value == nil || s.Expression.Value.Expression.Kind != ValueNot {
		t.Errorf("Boolean ownership/errors: %+v/%+v", r, s)
	}
}

func TestLiteralCaseLexerAndKeywordAliasControls(t *testing.T) {
	for _, text := range []string{"TRUE", "False", "Null", "tRuE", "NULL_value", "true_field"} {
		if token := lex(text)[0]; token.Type != TokenIdent || token.Value != text {
			t.Errorf("identifier %s: %+v", text, token)
		}
	}
	for text, want := range map[string]TokenType{"true": TokenTrue, "false": TokenFalse, "null": TokenNull, "WHERE": TokenWhere, "AND": TokenAnd, "OR": TokenOr, "NOT": TokenNot, "IN": TokenIn} {
		if token := lex(text)[0]; token.Type != want {
			t.Errorf("literal/alias %s: %+v", text, token)
		}
	}
	for _, q := range []string{`process WHERE Flag == true AND other != null`, `process where Flag == ` + "`TRUE`", `process where ?` + "`false`" + ` != null`} {
		if _, err := Parse(q); err != nil {
			t.Errorf("valid control %s: %v", q, err)
		}
	}
}
