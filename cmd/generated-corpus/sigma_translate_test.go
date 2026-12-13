package main

import (
	"reflect"
	"strings"
	"testing"

	eql "github.com/craftedsignal/eql-parser"
	sigma "github.com/craftedsignal/sigma-parser"
)

func sigmaRuleText(detection string) string {
	return "title: t\nlogsource:\n  product: generic\ndetection:\n" + detection
}

// eqlShape renders an EQL boolean tree with field names as leaves; "!" marks
// a negated leaf.
func eqlShape(res *eql.ParseResult, e *eql.ConditionExpression) string {
	switch e.Operator {
	case eql.BooleanCondition:
		c := res.Conditions[e.ConditionIndex]
		if c.Negated {
			return "!" + c.Field
		}
		return c.Field
	case eql.BooleanScalar:
		return "scalar(" + e.Scalar.Syntax + ")"
	case eql.BooleanValue:
		var shape func(*eql.ValueExpression) string
		shape = func(v *eql.ValueExpression) string {
			switch v.Kind {
			case eql.ValueNot:
				return "not(" + shape(v.Children[0]) + ")"
			case eql.ValueGroup:
				return shape(v.Children[0])
			case eql.ValueBinary:
				if v.Operator == "and" || v.Operator == "or" {
					return v.Operator + "(" + shape(v.Children[0]) + "," + shape(v.Children[1]) + ")"
				}
				return shape(v.Children[0])
			case eql.ValueField:
				return v.FieldPath[0].Name
			case eql.ValuePattern, eql.ValueMembership:
				return shape(v.Children[0])
			}
			return "?"
		}
		return shape(e.Value.Expression)
	}
	parts := make([]string, len(e.Children))
	for i, child := range e.Children {
		parts[i] = eqlShape(res, child)
	}
	return string(e.Operator) + "(" + strings.Join(parts, ",") + ")"
}

// sigmaShape renders a Sigma boolean tree the same way.
func sigmaShape(e *sigma.Expression) string {
	switch e.Kind {
	case sigma.ExpressionCondition:
		if e.Condition.Negated {
			return "!" + e.Condition.Field
		}
		return e.Condition.Field
	case sigma.ExpressionNot:
		if e.Children[0].Kind == sigma.ExpressionCondition {
			return "!" + sigmaShape(e.Children[0])
		}
		return "not(" + sigmaShape(e.Children[0]) + ")"
	}
	parts := make([]string, len(e.Children))
	for i, child := range e.Children {
		parts[i] = sigmaShape(child)
	}
	return string(e.Kind) + "(" + strings.Join(parts, ",") + ")"
}

// Sigma -> EQL keeps the rule's grouping and negation.
func TestSigmaToEQLKeepsBooleanStructure(t *testing.T) {
	const selections = "  sel1:\n    a: x\n  sel2:\n    b: y\n  sel3:\n    c: z\n"
	for _, tc := range []struct{ condition, want string }{
		{"(sel1 or sel2) and sel3", "and(or(a,b),c)"},
		{"sel1 or sel2 and sel3", "or(a,and(b,c))"},
		{"not (sel1 and sel2)", "not(and(a,b))"},
		{"1 of sel* and not sel3", "and(or(a,b,c),!c)"},
	} {
		sig := sigma.ExtractConditions(sigmaRuleText(selections + "  condition: " + tc.condition + "\n"))
		query, class := SigmaToEQL(sig)
		if class != transField {
			t.Fatalf("%s: class %q, query %s", tc.condition, class, query)
		}
		res := eql.ExtractConditions(query)
		if len(res.Errors) != 0 {
			t.Fatalf("%s: %s: errors %q", tc.condition, query, res.Errors)
		}
		if got := eqlShape(res, res.Expression); got != tc.want {
			t.Errorf("%s: %s means %s, want %s", tc.condition, query, got, tc.want)
		}
	}
}

// "2 of" has no EQL form, so it is classified instead of written as an OR.
func TestSigmaToEQLThresholdIsNotTranslated(t *testing.T) {
	sig := sigma.ExtractConditions(sigmaRuleText("  sel1:\n    a: x\n  sel2:\n    b: y\n  sel3:\n    c: z\n  condition: 2 of sel*\n"))
	if query, class := SigmaToEQL(sig); class != transComplex {
		t.Errorf("2 of sel*: class %q, query %s; want %q", class, query, transComplex)
	}
}

// translateEQL runs EQL -> Sigma and parses the Sigma rule it writes.
func translateEQL(t *testing.T, query string) (*sigma.ParseResult, translateability, bool) {
	t.Helper()
	res := eql.ExtractConditions(query)
	if len(res.Errors) != 0 {
		t.Fatalf("%s: errors %q", query, res.Errors)
	}
	det, class, ok := EQLToSigmaDetection(res)
	if !ok {
		return nil, class, false
	}
	yml, err := marshalSigma("t", det)
	if err != nil {
		t.Fatalf("%s: marshal: %v", query, err)
	}
	sig := sigma.ExtractConditions(yml)
	if len(sig.Errors) != 0 {
		t.Fatalf("%s: Sigma rule rejected: %q\n%s", query, sig.Errors, yml)
	}
	return sig, class, true
}

// EQL -> Sigma keeps the query's and/or structure instead of ANDing every
// condition.
func TestEQLToSigmaKeepsBooleanStructure(t *testing.T) {
	for _, tc := range []struct {
		query, want string
		class       translateability
	}{
		{`any where a == "x" or b == "y"`, "or(a,b)", transField},
		{`any where not (a == "x" and b == "y")`, "not(and(a,b))", transField},
		{`any where (a == "x" or b == "y") and c == "z"`, "and(or(a,b),c)", transField},
		{`any where cidrMatch(d, "10.0.0.0/8") or a == "x"`, "or(d,a)", transField},
		{`process where a == "x" or b == "y" | filter count > 25`, "or(a,b)", transAggregate},
	} {
		sig, class, ok := translateEQL(t, tc.query)
		if !ok || class != tc.class {
			t.Fatalf("%s: ok=%v class=%q, want class %q", tc.query, ok, class, tc.class)
		}
		if got := sigmaShape(sig.Expression); got != tc.want {
			t.Errorf("%s: Sigma rule means %s, want %s", tc.query, got, tc.want)
		}
	}
}

// Regex dialects have different anchoring, flags and reserved characters.
func TestEQLToSigmaRegexExcluded(t *testing.T) {
	for _, query := range []string{`any where a regex "x.*"`, `any where a regex~ "x.*"`} {
		_, class, ok := EQLToSigmaDetection(eql.ExtractConditions(query))
		if ok || class != transRegex {
			t.Fatalf("%s: class=%s ok=%v", query, class, ok)
		}
	}
}

// A function around the field, another field or a lineage changes what is
// compared; Sigma has no modifier for it, so the query is not translated. A
// predicate function such as startsWith, or a comparison on a quoted field,
// still is.
func TestEQLToSigmaRejectsFunctionWrappedFields(t *testing.T) {
	for _, query := range []string{
		`any where length(a) > 5`,
		`any where startsWith(a, "x") == false`,
		`any where a + b > 1`,
		`process where a == "x" and descendant of [process where b == "y"]`,
	} {
		if _, class, ok := translateEQL(t, query); ok {
			t.Errorf("%s: translated (class %q), want no translation", query, class)
		}
	}
	sig, _, ok := translateEQL(t, `any where startsWith(a, "x")`)
	if !ok || len(sig.Conditions) != 1 || sig.Conditions[0].Operator != "startswith" || !sig.Conditions[0].CaseSensitive {
		t.Errorf("startsWith(a, \"x\"): ok=%v Sigma %+v, want a|startswith|cased", ok, sig)
	}
	sig, _, ok = translateEQL(t, "any where `a/b` == \"x\" or c == \"y\"")
	if !ok || sigmaShape(sig.Expression) != "or(a/b,c)" {
		t.Errorf("`a/b` == \"x\" or c == \"y\": ok=%v Sigma %+v, want or(a/b,c)", ok, sig)
	}
}

func TestGroupedNotTypedTranslationDomain(t *testing.T) {
	for _, q := range []string{
		`any where not (startsWith(a, "x") and b == "yes")`,
		`any where not (a : "x" or b like "y*")`,
		`any where not (a == b or b > -1)`,
	} {
		_, _, ok := translateEQL(t, q)
		if !ok {
			t.Errorf("previously supported atoms rejected: %s", q)
		}
	}
	for _, q := range []string{
		`any where not (length(a) > 1 and b == "yes")`,
		`any where not (a + 1 == 2 or b == "yes")`,
	} {
		_, _, ok := translateEQL(t, q)
		if ok {
			t.Errorf("unsupported atom accepted: %s", q)
		}
	}
}

func TestGroupedNotTranslationRetainsAtomicParity(t *testing.T) {
	for _, atom := range []string{`match(a, "x")`, `STARTSWITH(a, "x")`, `endswith(a, "x")`, `STRINGCONTAINS(a, "x")`, `"x" == a`, `10 < a`, `(a) == ("x")`} {
		direct := eql.ExtractConditions("any where " + atom)
		grouped := eql.ExtractConditions("any where not (" + atom + ` and b == "yes")`)
		directDet, directClass, directOK := EQLToSigmaDetection(direct)
		groupedDet, groupedClass, groupedOK := EQLToSigmaDetection(grouped)
		if directOK != groupedOK || directClass != groupedClass {
			t.Errorf("%s: direct=%v/%s group=%v/%s", atom, directOK, directClass, groupedOK, groupedClass)
			continue
		}
		if !directOK {
			continue
		}
		if !reflect.DeepEqual(directDet["sel0_0"], groupedDet["sel0_0"]) {
			t.Errorf("%s: atomic selection changed: %v vs %v", atom, directDet["sel0_0"], groupedDet["sel0_0"])
		}
	}
	b := &sigmaConditionBuilder{det: map[string]any{}, class: transField}
	v := eql.AnalyzeQuery(`any where not (match(a, "x") and b == "yes")`).Expression.Value.Expression
	if _, ok := b.valueTerm(v); !ok {
		t.Fatal("typed match atom lost lower-level selection support")
	}
	direct := &sigmaConditionBuilder{det: map[string]any{}, class: transField}
	condition := eql.ExtractConditions(`any where match(a, "x")`).Conditions[0]
	if _, ok := direct.selection(condition, false); !ok || !reflect.DeepEqual(direct.det["sel0_0"], b.det["sel0_0"]) {
		t.Fatalf("match selection changed: %v vs %v", direct.det, b.det)
	}
}
