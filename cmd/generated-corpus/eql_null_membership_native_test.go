package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	eql "github.com/craftedsignal/eql-parser"
)

type nullFixture struct {
	Query    string   `json:"query"`
	Identity string   `json:"identity"`
	IDs      []string `json:"ids"`
}

// identity is built exclusively from typed public nodes, never fixture text.
func nullValueIdentity(v *eql.ValueExpression) (string, error) {
	if v == nil {
		return "", fmt.Errorf("missing value")
	}
	switch v.Kind {
	case eql.ValueGroup, eql.ValueNot:
		if !reflect.DeepEqual(v, &eql.ValueExpression{Kind: v.Kind, Children: v.Children}) || len(v.Children) != 1 {
			return "", fmt.Errorf("invalid wrapper")
		}
		x, e := nullValueIdentity(v.Children[0])
		if e != nil {
			return "", e
		}
		return string(v.Kind) + "(" + x + ")", nil
	case eql.ValueBinary:
		if !reflect.DeepEqual(v, &eql.ValueExpression{Kind: v.Kind, Operator: v.Operator, Children: v.Children}) || len(v.Children) != 2 {
			return "", fmt.Errorf("invalid binary")
		}
		if v.Operator == "and" || v.Operator == "or" {
			a, e := nullValueIdentity(v.Children[0])
			if e != nil {
				return "", e
			}
			b, e := nullValueIdentity(v.Children[1])
			if e != nil {
				return "", e
			}
			return v.Operator + "(" + a + "," + b + ")", nil
		}
		if v.Operator != "==" {
			return "", fmt.Errorf("operator")
		}
		return nullValueAtom("eq", v.Children)
	case eql.ValueMembership:
		if !reflect.DeepEqual(v, &eql.ValueExpression{Kind: v.Kind, Children: v.Children}) {
			return "", fmt.Errorf("invalid membership")
		}
		return nullValueAtom("in", v.Children)
	}
	return "", fmt.Errorf("unsupported kind %s", v.Kind)
}
func nullValueAtom(op string, children []*eql.ValueExpression) (string, error) {
	if len(children) < 2 || op == "eq" && len(children) != 2 || !reflect.DeepEqual(children[0], &eql.ValueExpression{Kind: eql.ValueField, FieldPath: []eql.ValueFieldSegment{{Name: "a"}}}) {
		return "", fmt.Errorf("field or arity")
	}
	var values []string
	for _, v := range children[1:] {
		if v == nil || v.Kind != eql.ValueLiteral || v.Literal == nil || !reflect.DeepEqual(v, &eql.ValueExpression{Kind: eql.ValueLiteral, Literal: v.Literal}) {
			return "", fmt.Errorf("literal")
		}
		s, e := nullOperand(*v.Literal)
		if e != nil {
			return "", e
		}
		values = append(values, s)
	}
	return op + "[" + strings.Join(values, ",") + "]", nil
}
func nullOperand(v eql.Operand) (string, error) {
	if reflect.DeepEqual(v, eql.Operand{Kind: eql.OperandNull}) {
		return "null", nil
	}
	if v.Kind == eql.OperandString && reflect.DeepEqual(v, eql.Operand{Kind: eql.OperandString, Text: v.Text}) {
		return "string:" + strconv.Quote(v.Text), nil
	}
	return "", fmt.Errorf("unsupported operand")
}
func nullTreeIdentity(e *eql.SemanticExpression) (string, error) {
	if e == nil || e.PipeStage != 0 || e.Scalar != nil {
		return "", fmt.Errorf("invalid tree")
	}
	if e.Operator == eql.BooleanValue {
		if e.Condition != nil || len(e.Children) != 0 || e.Value == nil || e.Value.Negated {
			return "", fmt.Errorf("invalid value")
		}
		return nullValueIdentity(e.Value.Expression)
	}
	if e.Value != nil {
		return "", fmt.Errorf("extra value")
	}
	if e.Operator == eql.BooleanAnd || e.Operator == eql.BooleanOr {
		if e.Condition != nil || len(e.Children) != 2 {
			return "", fmt.Errorf("invalid group")
		}
		a, err := nullTreeIdentity(e.Children[0])
		if err != nil {
			return "", err
		}
		b, err := nullTreeIdentity(e.Children[1])
		if err != nil {
			return "", err
		}
		return string(e.Operator) + "(" + a + "," + b + ")", nil
	}
	c := e.Condition
	if e.Operator != eql.BooleanCondition || c == nil || len(e.Children) != 0 || c.Field != "a" || c.EventCategory != "process" || c.EventCategoryAny || c.SequenceStep != 0 || c.FromUntil || c.FromMissing || c.PipeStage != 0 || c.CaseInsensitive || c.IsOptional || c.Function != "" || c.ValueIsField || len(c.CoFields) != 0 || c.Lineage != "" || c.RHS == nil {
		return "", fmt.Errorf("invalid condition")
	}
	var op string
	var items []eql.Operand
	switch c.Operator {
	case "in":
		op = "in"
		if c.RHS.Kind != eql.OperandList || c.RHS.Text != "" || c.RHS.Optional || len(c.RHS.Items) == 0 {
			return "", fmt.Errorf("invalid list")
		}
		items = c.RHS.Items
	case "==":
		op = "eq"
		items = []eql.Operand{*c.RHS}
	default:
		return "", fmt.Errorf("operator")
	}
	values := make([]string, 0, len(items))
	legacy := make([]string, 0, len(items))
	for _, item := range items {
		s, err := nullOperand(item)
		if err != nil {
			return "", err
		}
		values = append(values, s)
		if item.Kind == eql.OperandNull {
			legacy = append(legacy, "null")
		} else {
			legacy = append(legacy, item.Text)
		}
	}
	if c.Value != legacy[0] || (len(legacy) == 1 && len(c.Alternatives) != 0) || (len(legacy) > 1 && !reflect.DeepEqual(c.Alternatives, legacy)) {
		return "", fmt.Errorf("contradictory legacy payload")
	}
	out := op + "[" + strings.Join(values, ",") + "]"
	if c.Negated {
		out = "not(" + out + ")"
	}
	return out, nil
}
func nullExtractTree(e *eql.ConditionExpression, cs []eql.Condition) (*eql.SemanticExpression, error) {
	if e == nil {
		return nil, fmt.Errorf("missing extraction")
	}
	// Validate the raw union before conversion can discard its index or payloads.
	switch e.Operator {
	case eql.BooleanCondition:
		if e.Scalar != nil || e.Value != nil || len(e.Children) != 0 {
			return nil, fmt.Errorf("invalid condition payload")
		}
	case eql.BooleanValue:
		if e.ConditionIndex != 0 || e.Scalar != nil || e.Value == nil || len(e.Children) != 0 {
			return nil, fmt.Errorf("invalid value payload")
		}
	case eql.BooleanAnd, eql.BooleanOr:
		if e.ConditionIndex != 0 || e.Scalar != nil || e.Value != nil || len(e.Children) != 2 {
			return nil, fmt.Errorf("invalid group payload")
		}
	default:
		return nil, fmt.Errorf("unsupported extraction operator")
	}
	out := &eql.SemanticExpression{Operator: e.Operator, PipeStage: e.PipeStage, Scalar: e.Scalar, Value: e.Value}
	if e.Operator == eql.BooleanCondition {
		if e.ConditionIndex < 0 || e.ConditionIndex >= len(cs) {
			return nil, fmt.Errorf("index")
		}
		out.Condition = &cs[e.ConditionIndex]
	}
	for _, child := range e.Children {
		c, err := nullExtractTree(child, cs)
		if err != nil {
			return nil, err
		}
		out.Children = append(out.Children, c)
	}
	return out, nil
}
func nullResidual(e *eql.SemanticExpression) (string, error) {
	shape, err := nullTreeIdentity(e)
	if err != nil {
		return "", err
	}
	switch shape {
	case "in[null]", "in[null,null]", "not(in[null])", "and(in[null],eq[string:\"yes\"])", "not(group(and(in[null],eq[string:\"yes\"])))", "and(not(in[null]),not(eq[string:\"yes\"]))":
		return "EMPTY", nil
	case "in[string:\"yes\",null]", "in[null,string:\"yes\",null,string:\"yes\"]", "or(in[null],eq[string:\"yes\"])", "or(eq[string:\"yes\"],in[null])":
		return "TERMS", nil
	case "not(in[string:\"yes\",null])", "not(in[null,string:\"yes\",null,string:\"yes\"])", "not(group(or(in[null],eq[string:\"yes\"])))", "or(not(in[null]),not(eq[string:\"yes\"]))":
		return "COMPLEMENT", nil
	}
	return "", fmt.Errorf("unsupported template %s", shape)
}

func nullScope(p *eql.ParseResult, s *eql.SemanticQuery) error {
	if p == nil || s == nil || len(p.Errors)+len(s.Errors) != 0 || p.ExpressionIncomplete || s.ExpressionIncomplete || p.Sequence != nil || s.Sequence != nil || len(p.Pipes) != 0 || len(s.Pipes) != 0 || p.EventCategoryAny || s.EventCategoryAny || !reflect.DeepEqual(p.EventCategories, []string{"process"}) || !reflect.DeepEqual(s.EventCategories, []string{"process"}) || !reflect.DeepEqual(p.Conditions, s.Conditions) {
		return fmt.Errorf("unsupported scope")
	}
	var countValue func(*eql.ValueExpression) int
	countValue = func(v *eql.ValueExpression) int {
		if v == nil {
			return 0
		}
		if v.Kind == eql.ValueMembership || v.Kind == eql.ValueBinary && v.Operator == "==" {
			return 1
		}
		n := 0
		for _, child := range v.Children {
			n += countValue(child)
		}
		return n
	}
	var countTree func(*eql.SemanticExpression) int
	countTree = func(e *eql.SemanticExpression) int {
		if e == nil {
			return 0
		}
		if e.Operator == eql.BooleanCondition {
			return 1
		}
		if e.Operator == eql.BooleanValue && e.Value != nil {
			return countValue(e.Value.Expression)
		}
		n := 0
		for _, child := range e.Children {
			n += countTree(child)
		}
		return n
	}
	if countTree(s.Expression) != len(s.Conditions) {
		return fmt.Errorf("orphan or missing condition")
	}
	for i := range s.Conditions {
		if _, err := nullTreeIdentity(&eql.SemanticExpression{Operator: eql.BooleanCondition, Condition: &s.Conditions[i]}); err != nil {
			return err
		}
	}
	return nil
}
func TestEQLNullMembershipNativeResiduals(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/eql-null-membership-optimizer.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []nullFixture
	if err = json.Unmarshal(raw, &fixtures); err != nil {
		t.Fatal(err)
	}
	java, jok := os.LookupEnv("EQL_WILDCARD_JAVA")
	jar, lok := os.LookupEnv("EQL_WILDCARD_LUCENE_JAR")
	if !jok && !lok {
		t.Skip("optional Java/Lucene validation")
	}
	if !jok || !lok || !filepath.IsAbs(java) || !filepath.IsAbs(jar) {
		t.Fatal("set both absolute native paths")
	}
	info, err := os.Stat(jar)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 5<<20 {
		t.Fatal("invalid Lucene jar")
	}
	data, err := os.ReadFile(jar)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != "3a5426c7082a16adfe39a55502eecf4e69547e62d3dcf292c730e228fbaad2fd" {
		t.Fatal("unexpected Lucene hash")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, java, "--class-path", jar, "testdata/NullMembershipNativeCheck.java")
	cmd.WaitDelay = 2 * time.Second
	output, stderr := &nativeOracleOutput{}, &nativeOracleOutput{}
	cmd.Stdout = output
	cmd.Stderr = stderr
	if err = cmd.Run(); err != nil {
		t.Fatalf("native residuals: %v: stdout=%s stderr=%s", err, output.String(), stderr.String())
	}
	var results map[string][]string
	if err = json.Unmarshal(output.Bytes(), &results); err != nil {
		t.Fatalf("native JSON: %v: %s", err, output.String())
	}
	if len(results) != 3 {
		t.Fatal("invalid native keys")
	}
	for _, fixture := range fixtures {
		ast, err := eql.Parse(fixture.Query)
		if err != nil {
			t.Fatal(err)
		}
		for _, input := range []string{fixture.Query, ast.String()} {
			p, s := eql.ExtractConditions(input), eql.AnalyzeQuery(input)
			for i := 0; i < 2; i++ {
				if i == 1 {
					pd, _ := json.Marshal(p)
					sd, _ := json.Marshal(s)
					var pp eql.ParseResult
					var ss eql.SemanticQuery
					if json.Unmarshal(pd, &pp) != nil || json.Unmarshal(sd, &ss) != nil {
						t.Fatal("JSON roundtrip")
					}
					p, s = &pp, &ss
				}
				if err := nullScope(p, s); err != nil {
					t.Fatalf("%s: %v", input, err)
				}
				pe, err := nullExtractTree(p.Expression, p.Conditions)
				if err != nil {
					t.Fatal(err)
				}
				for _, e := range []*eql.SemanticExpression{pe, s.Expression} {
					identity, err := nullTreeIdentity(e)
					if err != nil || identity != fixture.Identity {
						t.Fatalf("%s: identity=%s error=%v want=%s", input, identity, err, fixture.Identity)
					}
					key, err := nullResidual(e)
					if err != nil {
						t.Fatal(err)
					}
					got, ok := results[key]
					if !ok {
						t.Fatalf("missing native residual %s", key)
					}
					got = append([]string{}, got...)
					want := append([]string{}, fixture.IDs...)
					sort.Strings(got)
					sort.Strings(want)
					if !reflect.DeepEqual(got, want) {
						t.Fatalf("%s: got %v want %v", input, got, want)
					}
				}
			}
		}
	}
}

func TestEQLNullMembershipTypedIdentity(t *testing.T) {
	data, err := os.ReadFile("../../testdata/eql-null-membership-optimizer.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []nullFixture
	if err = json.Unmarshal(data, &fixtures); err != nil {
		t.Fatal(err)
	}
	for _, fixture := range fixtures {
		ast, err := eql.Parse(fixture.Query)
		if err != nil {
			t.Fatal(err)
		}
		for _, query := range []string{fixture.Query, ast.String()} {
			p, s := eql.ExtractConditions(query), eql.AnalyzeQuery(query)
			for i := 0; i < 2; i++ {
				if i == 1 {
					a, _ := json.Marshal(p)
					b, _ := json.Marshal(s)
					var pp eql.ParseResult
					var ss eql.SemanticQuery
					if json.Unmarshal(a, &pp) != nil || json.Unmarshal(b, &ss) != nil {
						t.Fatal("JSON")
					}
					p, s = &pp, &ss
				}
				if err := nullScope(p, s); err != nil {
					t.Fatalf("%s: %v", query, err)
				}
				pe, err := nullExtractTree(p.Expression, p.Conditions)
				if err != nil {
					t.Fatal(err)
				}
				for _, e := range []*eql.SemanticExpression{pe, s.Expression} {
					got, err := nullTreeIdentity(e)
					if err != nil || got != fixture.Identity {
						t.Fatalf("%s: %s (%v), want %s", query, got, err, fixture.Identity)
					}
					if _, err = nullResidual(e); err != nil {
						t.Fatalf("%s: %v", query, err)
					}
				}
			}
		}
	}
}

func TestEQLNullMembershipResidualRejectsUnsupported(t *testing.T) {
	for _, query := range []string{
		`process where b in (null)`, `process where a in ("null")`, `process where a in ("yes", null, "other")`,
		`process where a in~ (null)`, `process where a == null`, `process where a in (1, null)`,
		`process where not (a in (null) and length(a) == 1)`,
	} {
		s := eql.AnalyzeQuery(query)
		if len(s.Errors) > 0 {
			t.Fatalf("invalid control %s: %v", query, s.Errors)
		}
		if _, err := nullResidual(s.Expression); err == nil {
			t.Errorf("accepted %s", query)
		}
	}
	for _, mutate := range []func(*eql.SemanticExpression){
		func(e *eql.SemanticExpression) { e.PipeStage = 1 },
		func(e *eql.SemanticExpression) { e.Condition.Operator = "!=" },
		func(e *eql.SemanticExpression) { e.Condition.RHS.Items[0].Kind = eql.OperandString },
		func(e *eql.SemanticExpression) { e.Children = []*eql.SemanticExpression{{}} },
		func(e *eql.SemanticExpression) { e.Condition.Function = "x" },
		func(e *eql.SemanticExpression) { e.Condition.Value = "contradiction" },
		func(e *eql.SemanticExpression) { e.Value = &eql.ValuePredicate{} },
	} {
		e := eql.AnalyzeQuery(`process where a in (null)`).Expression
		mutate(e)
		if _, err := nullResidual(e); err == nil {
			t.Errorf("accepted mutation %+v", e)
		}
	}
	for _, tc := range []struct{ q, want string }{
		{`process where a in (null) or a == "yes"`, "TERMS"},
		{`process where a in (null) and a == "yes"`, "EMPTY"},
		{`process where not a in ("yes", null)`, "COMPLEMENT"},
		{`process where a in ("yes", null)`, "TERMS"},
	} {
		got, err := nullResidual(eql.AnalyzeQuery(tc.q).Expression)
		if err != nil || got != tc.want {
			t.Fatalf("%s: %s %v", tc.q, got, err)
		}
	}
}

func TestEQLNullMembershipScopeAndQuotedNullControls(t *testing.T) {
	query := `process where a in ("null", null)`
	p, s := eql.ExtractConditions(query), eql.AnalyzeQuery(query)
	if err := nullScope(p, s); err != nil {
		t.Fatal(err)
	}
	for _, e := range []*eql.SemanticExpression{s.Expression, func() *eql.SemanticExpression {
		x, err := nullExtractTree(p.Expression, p.Conditions)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}()} {
		got, err := nullTreeIdentity(e)
		if err != nil || got != "in[string:\"null\",null]" {
			t.Fatalf("quoted null identity: %s %v", got, err)
		}
		if _, err = nullResidual(e); err == nil {
			t.Fatal("quoted null entered native domain")
		}
	}
	for _, q := range []string{`sequence [process where a in (null)] [file where a == "yes"]`, `process where a in (null) | filter a == "yes"`, `process where a in (null) and`} {
		p, s := eql.ExtractConditions(q), eql.AnalyzeQuery(q)
		if err := nullScope(p, s); err == nil {
			t.Errorf("accepted scope %s", q)
		}
	}
	p, s = eql.ExtractConditions(`process where a in (null)`), eql.AnalyzeQuery(`process where a in (null)`)
	p.ExpressionIncomplete = true
	if err := nullScope(p, s); err == nil {
		t.Error("accepted incomplete extraction")
	}
	p, s = eql.ExtractConditions(`process where a in (null)`), eql.AnalyzeQuery(`process where a in (null)`)
	p.Conditions = append(p.Conditions, p.Conditions[0])
	s.Conditions = append(s.Conditions, s.Conditions[0])
	if err := nullScope(p, s); err == nil {
		t.Error("accepted extra payload")
	}
}

func TestEQLNullMembershipIdentityDelimiterControls(t *testing.T) {
	for _, text := range []string{"yes,null", "yes]", "yes)", "yes,eq[string:yes]"} {
		for _, query := range []string{
			fmt.Sprintf(`process where a in (%q)`, text),
			fmt.Sprintf(`process where not (a in (%q) or a == "yes")`, text),
		} {
			p, s := eql.ExtractConditions(query), eql.AnalyzeQuery(query)
			if len(p.Errors) != 0 || len(s.Errors) != 0 {
				t.Fatalf("invalid control %q: %v %v", query, p.Errors, s.Errors)
			}
			raw, err := nullExtractTree(p.Expression, p.Conditions)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range []*eql.SemanticExpression{raw, s.Expression} {
				if _, err := nullResidual(e); err == nil {
					t.Errorf("accepted unsupported %s", query)
				}
			}
		}
	}
	for _, query := range []string{`process where a in ("yes", null)`, `process where not (a in (null) or a == "yes")`} {
		p, s := eql.ExtractConditions(query), eql.AnalyzeQuery(query)
		raw, err := nullExtractTree(p.Expression, p.Conditions)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range []*eql.SemanticExpression{raw, s.Expression} {
			if _, err := nullResidual(e); err != nil {
				t.Errorf("rejected supported %s: %v", query, err)
			}
		}
	}
}

func TestEQLNullMembershipRawExclusivePayload(t *testing.T) {
	for _, query := range []string{`process where a in (null) and a == "yes"`, `process where not (a in (null) or a == "yes")`} {
		p := eql.ExtractConditions(query)
		if p.Expression == nil || p.Expression.Operator == eql.BooleanCondition {
			t.Fatalf("unexpected tree %s", query)
		}
		p.Expression.ConditionIndex = 1
		if _, err := nullExtractTree(p.Expression, p.Conditions); err == nil {
			t.Errorf("accepted noncondition index: %s", query)
		}
	}
	p := eql.ExtractConditions(`process where a in (null)`)
	p.Expression.Value = &eql.ValuePredicate{}
	if _, err := nullExtractTree(p.Expression, p.Conditions); err == nil {
		t.Error("accepted condition value")
	}
}
