package eql

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"testing"
)

// The source model is independent of parser ASTs and extracted conditions.
// Its evaluator works directly on assignment bits. Rendering uses explicit
// parentheses rather than implementing the parser's precedence algorithm.
// Elastic's booleanExpression grammar specifies these AND/OR/NOT operations:
// https://github.com/elastic/elasticsearch/blob/4c2ca9ea6e3ed7d649327d94297960dd3d60b594/x-pack/plugin/eql/src/main/antlr/EqlBase.g4#L80-L85
// Rows contain present, non-null strings only; this does not assert Boolean
// complement laws for Elasticsearch null/missing values or temporal execution.
type generatedBooleanSource struct {
	op          string
	field       int
	left, right *generatedBooleanSource
}

func (s *generatedBooleanSource) matches(bits int) bool {
	switch s.op {
	case "leaf":
		return bits&(1<<s.field) != 0
	case "not":
		return !s.left.matches(bits)
	case "and":
		return s.left.matches(bits) && s.right.matches(bits)
	case "or":
		return s.left.matches(bits) || s.right.matches(bits)
	default:
		panic("unknown generated source operator")
	}
}

func (s *generatedBooleanSource) render() string {
	switch s.op {
	case "leaf":
		return fmt.Sprintf(`f%d == "yes"`, s.field)
	case "not":
		return "not (" + s.left.render() + ")"
	case "and", "or":
		return "(" + s.left.render() + " " + s.op + " " + s.right.render() + ")"
	default:
		panic("unknown generated source operator")
	}
}

func generateBooleanSource(rng *rand.Rand, depth int) *generatedBooleanSource {
	if depth == 0 || rng.Intn(4) == 0 {
		return &generatedBooleanSource{op: "leaf", field: rng.Intn(4)}
	}
	op := []string{"and", "or", "not"}[rng.Intn(3)]
	source := &generatedBooleanSource{op: op, left: generateBooleanSource(rng, depth-1)}
	if op != "not" {
		source.right = generateBooleanSource(rng, depth-1)
	}
	return source
}

func TestGeneratedBooleanSemanticOracle(t *testing.T) {
	const seed = int64(12022026)
	rng := rand.New(rand.NewSource(seed))
	for i := 0; i < 128; i++ {
		sources := []*generatedBooleanSource{generateBooleanSource(rng, 4)}
		categories := []string{"process"}
		query := "process where " + sources[0].render()
		if i%4 == 0 {
			// Reuse field identities between terms deliberately: merging scopes
			// or assigning a term the preceding tree must change its truth rows.
			query = "sequence"
			count := 2 + rng.Intn(3)
			for j := 1; j < count; j++ {
				sources = append(sources, generateBooleanSource(rng, 4))
			}
			categories = make([]string, len(sources))
			for j, source := range sources {
				categories[j] = []string{"process", "network", "file", "registry"}[j]
				query += " [" + categories[j] + " where " + source.render() + "]"
			}
		}
		t.Run(fmt.Sprintf("seed%d/case%d", seed, i), func(t *testing.T) {
			ast, err := Parse(query)
			if err != nil {
				t.Fatalf("Parse rejected source model: %v\n%s", err, query)
			}
			for _, input := range []string{query, ast.String()} {
				parsed, semantic := ExtractConditions(input), AnalyzeQuery(input)
				if len(parsed.Errors)+len(semantic.Errors) != 0 {
					t.Fatalf("API errors: %v / %v\n%s", parsed.Errors, semantic.Errors, input)
				}
				for _, pair := range []struct {
					parsed   *ParseResult
					semantic *SemanticQuery
				}{
					{parsed, semantic}, {generatedBooleanJSON(t, parsed), generatedBooleanJSON(t, semantic)},
				} {
					if len(sources) == 1 {
						if pair.parsed.Sequence != nil || pair.semantic.Sequence != nil {
							t.Fatal("fabricated sequence")
						}
						assertGeneratedBooleanScope(t, sources[0], categories[0], pair.parsed, pair.semantic)
						continue
					}
					p, s := pair.parsed.Sequence, pair.semantic.Sequence
					if p == nil || s == nil || len(p.Steps) != len(sources) || len(s.Steps) != len(sources) || pair.parsed.Expression != nil {
						t.Fatalf("sequence terms missing or extraction root flattened: p=%+v s=%+v pRoot=%+v sRoot=%+v", p, s, pair.parsed.Expression, pair.semantic.Expression)
					}
					for j, source := range sources {
						if p.Steps[j].EventCategory != categories[j] || s.Steps[j].EventCategory != categories[j] {
							t.Fatal("sequence category moved between terms")
						}
						assertGeneratedBooleanScope(t, source, categories[j], p.Steps[j].Subquery, s.Steps[j].Subquery)
					}
				}
			}
		})
	}
}

func generatedBooleanJSON[T any](t *testing.T, value *T) *T {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var decoded T
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	return &decoded
}

func assertGeneratedBooleanScope(t *testing.T, source *generatedBooleanSource, category string, parsed *ParseResult, semantic *SemanticQuery) {
	t.Helper()
	if parsed == nil || semantic == nil || len(parsed.Errors)+len(semantic.Errors) != 0 {
		t.Fatal("missing/errorful independent scope")
	}
	for _, expression := range []*SemanticExpression{eventOracleParseTree(t, parsed.Expression, parsed.Conditions), semantic.Expression} {
		if err := generatedBooleanVocabulary(expression, category); err != nil {
			t.Fatal(err)
		}
		for bits := 0; bits < 16; bits++ {
			event := generatedBooleanEvent(bits)
			if got, want := eventOracleMatches(t, expression, event), source.matches(bits); got != want {
				t.Fatalf("Boolean structure changed: assignment=%04b got=%t want=%t source=%s", bits, got, want, source.render())
			}
		}
	}
}

// Fail closed before the truth interpreter: unsupported operands/flags must
// never be silently interpreted as the literal equality source vocabulary.
func generatedBooleanVocabulary(e *SemanticExpression, category string) error {
	if e != nil && e.Operator == BooleanValue && e.PipeStage == 0 && e.Scalar == nil && e.Condition == nil && len(e.Children) == 0 && e.Value != nil {
		return generatedBooleanValueVocabulary(e.Value.Expression)
	}
	if e == nil || e.PipeStage != 0 || e.Scalar != nil || e.Value != nil {
		return fmt.Errorf("unsupported generated Boolean node: %+v", e)
	}
	if e.Operator == BooleanAnd || e.Operator == BooleanOr {
		if e.Condition != nil || len(e.Children) < 2 {
			return fmt.Errorf("malformed generated group")
		}
		for _, child := range e.Children {
			if err := generatedBooleanVocabulary(child, category); err != nil {
				return err
			}
		}
		return nil
	}
	c := e.Condition
	if e.Operator != BooleanCondition || c == nil || len(e.Children) != 0 || c.Operator != "==" || c.EventCategory != category || c.EventCategoryAny || c.SequenceStep != 0 || c.FromUntil || c.FromMissing || c.PipeStage != 0 || c.CaseInsensitive || c.IsOptional || c.Function != "" || c.ValueIsField || len(c.CoFields) != 0 || c.Lineage != "" {
		return fmt.Errorf("unsupported generated condition: %+v", c)
	}
	if c.Field != "f0" && c.Field != "f1" && c.Field != "f2" && c.Field != "f3" {
		return fmt.Errorf("unknown source field %q", c.Field)
	}
	if c.Value != "yes" || c.RHS == nil || c.RHS.Optional {
		return fmt.Errorf("unsupported literal operand")
	}
	if len(c.Alternatives) == 0 {
		if c.RHS.Kind != OperandString || c.RHS.Text != "yes" || len(c.RHS.Items) != 0 {
			return fmt.Errorf("unsupported equality operand")
		}
	} else {
		if c.RHS.Kind != OperandList || c.RHS.Text != "" || len(c.RHS.Items) != len(c.Alternatives) {
			return fmt.Errorf("alternatives lost typed operands")
		}
		for i, alternative := range c.Alternatives {
			item := c.RHS.Items[i]
			if alternative != "yes" || item.Kind != OperandString || item.Text != alternative || item.Optional || len(item.Items) != 0 {
				return fmt.Errorf("unsupported alternative")
			}
		}
	}
	return nil
}

func generatedBooleanValueVocabulary(v *ValueExpression) error {
	if v == nil || !eventOracleValuePayload(v) {
		return fmt.Errorf("missing value")
	}
	switch v.Kind {
	case ValueGroup, ValueNot:
		if len(v.Children) == 1 {
			return generatedBooleanValueVocabulary(v.Children[0])
		}
	case ValueBinary:
		if len(v.Children) != 2 {
			break
		}
		if v.Operator == "and" || v.Operator == "or" {
			if err := generatedBooleanValueVocabulary(v.Children[0]); err != nil {
				return err
			}
			return generatedBooleanValueVocabulary(v.Children[1])
		}
		f, rhs := v.Children[0], v.Children[1]
		if v.Operator == "==" && f != nil && eventOracleValuePayload(f) && f.Kind == ValueField && !f.Optional && len(f.FieldPath) == 1 && !f.FieldPath[0].IsIndex && (f.FieldPath[0].Name == "f0" || f.FieldPath[0].Name == "f1" || f.FieldPath[0].Name == "f2" || f.FieldPath[0].Name == "f3") && rhs != nil && eventOracleValuePayload(rhs) && rhs.Kind == ValueLiteral && rhs.Literal != nil && reflect.DeepEqual(*rhs.Literal, Operand{Kind: OperandString, Text: "yes"}) {
			return nil
		}
	}
	return fmt.Errorf("unsupported generated value: %+v", v)
}

func TestGeneratedBooleanOracleRejectsMutations(t *testing.T) {
	for _, tc := range []struct {
		name, original, mutated string
		sequence                bool
	}{
		{"connector", `process where f0 == "yes" or f1 == "yes"`, `process where f0 == "yes" and f1 == "yes"`, false},
		{"grouping", `process where f0 == "yes" or f1 == "yes" and f2 == "yes"`, `process where (f0 == "yes" or f1 == "yes") and f2 == "yes"`, false},
		{"negation scope", `process where not(f0 == "yes" and f1 == "yes")`, `process where not f0 == "yes" and not f1 == "yes"`, false},
		{"sequence predicate", `sequence [process where f0 == "yes" or f1 == "yes"] [network where f2 == "yes"]`, `sequence [process where f0 == "yes" and f1 == "yes"] [network where f2 == "yes"]`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original, mutated := ExtractConditions(tc.original), ExtractConditions(tc.mutated)
			if len(original.Errors)+len(mutated.Errors) != 0 {
				t.Fatal(original.Errors, mutated.Errors)
			}
			var expected []ExpectedCondition
			for _, c := range original.Conditions {
				expected = append(expected, ExpectedCondition{Field: c.Field, Operator: c.Operator, Value: c.Value, Alternatives: c.Alternatives, Negated: c.Negated, SequenceStep: c.SequenceStep})
			}
			if diff := diffConditions(expected, mutated.Conditions); diff != "" {
				t.Fatalf("old flat gate unexpectedly distinguishes mutation: %s", diff)
			}
			if tc.sequence {
				original = original.Sequence.Steps[0].Subquery
				mutated = mutated.Sequence.Steps[0].Subquery
			}
			if reflect.DeepEqual(original.Expression, mutated.Expression) {
				t.Fatal("mutation did not change Boolean structure")
			}
			differs := false
			for bits := 0; bits < 16; bits++ {
				event := generatedBooleanEvent(bits)
				left := eventOracleParseTree(t, original.Expression, original.Conditions)
				right := eventOracleParseTree(t, mutated.Expression, mutated.Conditions)
				if eventOracleMatches(t, left, event) != eventOracleMatches(t, right, event) {
					differs = true
				}
			}
			if !differs {
				t.Fatal("new semantic gate failed to reject structural mutation")
			}
		})
	}
}

func generatedBooleanEvent(bits int) map[string]*string {
	event := map[string]*string{}
	for field := 0; field < 4; field++ {
		value := "no"
		if bits&(1<<field) != 0 {
			value = "yes"
		}
		event[fmt.Sprintf("f%d", field)] = &value
	}
	return event
}

func TestGeneratedCorpusGateRejectsParserErrors(t *testing.T) {
	expected := []ExpectedCondition{{Field: "f0", Operator: "==", Value: "yes"}}
	malformed := ExtractConditions(`process where f0 == "yes" and`)
	if diff := diffConditions(expected, malformed.Conditions); diff != "" {
		t.Fatalf("old gate did not reproduce blind spot: %s", diff)
	}
	if diff := diffGeneratedCase(GeneratedCase{Expected: expected}, malformed); diff == "" {
		t.Fatal("errorful partial extraction passed generated oracle")
	}
}

func TestGeneratedBooleanVocabularyFailsClosed(t *testing.T) {
	baseline := AnalyzeQuery(`process where f0 == "yes"`).Expression
	if err := generatedBooleanVocabulary(baseline, "process"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*SemanticExpression)
	}{
		{"operator", func(e *SemanticExpression) { e.Condition.Operator = ":" }},
		{"case", func(e *SemanticExpression) { e.Condition.CaseInsensitive = true }},
		{"optional", func(e *SemanticExpression) { e.Condition.IsOptional = true }},
		{"typed operand", func(e *SemanticExpression) { e.Condition.RHS.Kind = OperandNumber }},
		{"field operand", func(e *SemanticExpression) { e.Condition.ValueIsField = true }},
		{"function", func(e *SemanticExpression) { e.Condition.Function = "length" }},
		{"scope", func(e *SemanticExpression) { e.Condition.EventCategory = "network" }},
		{"pipe", func(e *SemanticExpression) { e.PipeStage = 1 }},
		{"unknown field", func(e *SemanticExpression) { e.Condition.Field = "other" }},
		{"mixed node", func(e *SemanticExpression) { e.Scalar = &ScalarPredicate{Syntax: "true"} }},
		{"unknown node", func(e *SemanticExpression) { e.Operator = "unknown" }},
		{"untyped alternatives", func(e *SemanticExpression) { e.Condition.Alternatives = []string{"yes"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mutated := generatedBooleanJSON(t, baseline)
			tc.mutate(mutated)
			if err := generatedBooleanVocabulary(mutated, "process"); err == nil {
				t.Fatal("unsupported semantics normalized as equality")
			}
		})
	}
}
