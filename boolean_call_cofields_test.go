package eql

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// Elastic explicitly supports field-valued source and substring arguments:
// https://www.elastic.co/docs/reference/query-languages/eql/eql-function-ref#eql-fn-stringcontains
// These flat conditions are reference inventories, not executable call semantics.
func TestBooleanCallCoFieldsPublic(t *testing.T) {
	for _, tc := range []struct {
		predicate, field, value        string
		others                         []string
		optional, insensitive, negated bool
	}{
		{`stringContains(process.name,process.executable)`, "process.name", "", []string{"process.executable"}, false, false, false},
		{`stringContains(concat(process.name,process.executable),concat(user.name,process.name))`, "process.name", "", []string{"process.executable", "user.name"}, false, false, false},
		{`not stringContains~(?process.name,concat(?user.name,User.name,?user.name))`, "process.name", "", []string{"user.name", "User.name"}, true, true, true},
		{"stringContains(`a name`,concat(`another name`,\"literal.field\",`a name`))", "a name", "", []string{"another name"}, false, false, false},
		{`startsWith("prefix",concat(process.name,process.executable))`, "process.name", "prefix", []string{"process.executable"}, false, false, false},
		{`stringContains(process.name,"process.executable")`, "process.name", "process.executable", nil, false, false, false},
		{`stringContains(process.name,process.name)`, "process.name", "", nil, false, false, false},
	} {
		t.Run(tc.predicate, func(t *testing.T) {
			query := "process where " + tc.predicate
			p, pc := ExtractConditions(query), ExtractConditionsContext(context.Background(), query)
			s, sc := AnalyzeQuery(query), AnalyzeQueryContext(context.Background(), query)
			for _, api := range []struct {
				conditions []Condition
				errors     []string
			}{{p.Conditions, p.Errors}, {pc.Conditions, pc.Errors}, {s.Conditions, s.Errors}, {sc.Conditions, sc.Errors}} {
				if len(api.errors) > 0 || len(api.conditions) != 1 {
					t.Fatalf("conditions/errors: %+v", api)
				}
				c := api.conditions[0]
				if c.Field != tc.field || !reflect.DeepEqual(c.CoFields, tc.others) || c.Value != tc.value || c.ValueIsField || c.IsOptional != tc.optional || c.CaseInsensitive != tc.insensitive || c.Negated != tc.negated {
					t.Errorf("condition %+v; want field %q others %v", c, tc.field, tc.others)
				}
				data, err := json.Marshal(c)
				if err != nil {
					t.Fatal(err)
				}
				var restored Condition
				if err = json.Unmarshal(data, &restored); err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(c, restored) {
					t.Fatal("JSON changed condition")
				}
			}
			for _, api := range []*SemanticQuery{s, sc} {
				if api.Expression == nil || api.Expression.Operator != BooleanScalar || api.Expression.Scalar == nil || api.Expression.Scalar.Negated != tc.negated {
					t.Fatalf("call ceased to be opaque: %+v", api.Expression)
				}
			}
		})
	}
}

func TestBooleanCallCoFieldsScopes(t *testing.T) {
	query := `sequence with maxspan=5s [process where stringContains(process.name,process.executable)] ![file where not startsWith(file.path,file.name)] until [process where stringContains(process.name,user.name)] | filter stringContains(process.name,user.id)`
	for _, result := range []*ParseResult{ExtractConditions(query), ExtractConditionsContext(context.Background(), query), semanticUsageResult(AnalyzeQuery(query)), semanticUsageResult(AnalyzeQueryContext(context.Background(), query))} {
		if len(result.Errors) > 0 || len(result.Conditions) != 4 {
			t.Fatalf("scope extraction: %+v", result)
		}
		data, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		var round ParseResult
		if err = json.Unmarshal(data, &round); err != nil {
			t.Fatal(err)
		}
		for _, r := range []*ParseResult{result, &round} {
			for i, want := range []struct {
				field                         string
				step                          int
				missing, until, pipe, negated bool
			}{{"process.executable", 0, false, false, false, false}, {"file.name", 1, true, false, false, true}, {"user.name", 2, false, true, false, false}, {"user.id", 0, false, false, true, false}} {
				c := r.Conditions[i]
				if !reflect.DeepEqual(c.CoFields, []string{want.field}) || c.FromMissing != want.missing || c.FromUntil != want.until || (!want.pipe && c.SequenceStep != want.step) || c.Negated != want.negated || (c.PipeStage > 0) != want.pipe {
					t.Fatalf("scope condition%d: %+v", i, c)
				}
				usage := ClassifyFieldUsage(r, want.field)
				if usage.InPipes != want.pipe || usage.InUntil != want.until {
					t.Fatalf("usage %+v", usage)
				}
				if !want.pipe && !want.until && !reflect.DeepEqual(usage.Steps, []int{want.step}) {
					t.Fatalf("step usage %+v", usage)
				}
			}
		}
	}
}

func TestBooleanCallCoFieldsSemanticSubqueryCopies(t *testing.T) {
	query := `sequence [process where stringContains(a,b)] [file where stringContains(c,d)] until [process where stringContains(e,f)]`
	for _, semantic := range []*SemanticQuery{AnalyzeQuery(query), AnalyzeQueryContext(context.Background(), query)} {
		if len(semantic.Errors) > 0 || semantic.Sequence == nil || len(semantic.Sequence.Steps) != 2 || semantic.Sequence.Until == nil {
			t.Fatalf("correlation: %+v", semantic)
		}
		data, err := json.Marshal(semantic)
		if err != nil {
			t.Fatal(err)
		}
		var round SemanticQuery
		if err = json.Unmarshal(data, &round); err != nil {
			t.Fatal(err)
		}
		for _, q := range []*SemanticQuery{semantic, &round} {
			for i, sub := range []*SemanticQuery{q.Sequence.Steps[0].Subquery, q.Sequence.Steps[1].Subquery, q.Sequence.Until.Subquery} {
				if sub == nil || len(sub.Conditions) != 1 || !reflect.DeepEqual(sub.Conditions[0].CoFields, []string{[]string{"b", "d", "f"}[i]}) || sub.Expression == nil || sub.Expression.Operator != BooleanScalar {
					t.Fatalf("subquery%d: %+v", i, sub)
				}
			}
		}
		semantic.Conditions[0].CoFields[0] = "root mutation"
		if semantic.Sequence.Steps[0].Subquery.Conditions[0].CoFields[0] != "b" || round.Conditions[0].CoFields[0] != "b" {
			t.Fatal("subquery co-field storage aliases root")
		}
	}
}

func TestBooleanCallCoFieldsOwnershipAndValueControls(t *testing.T) {
	p := ExtractConditions(`process where stringContains(a,b) or stringContains(a,b)`)
	s := AnalyzeQuery(`process where stringContains(a,b) or stringContains(a,b)`)
	if len(p.Conditions) != 2 || len(s.Conditions) != 2 || len(p.Conditions[0].CoFields) != 1 {
		t.Fatalf("conditions %+v", p)
	}
	p.Conditions[0].CoFields[0] = "mutated"
	if p.Conditions[1].CoFields[0] != "b" || s.Conditions[0].CoFields[0] != "b" || s.Conditions[1].CoFields[0] != "b" {
		t.Fatal("co-field storage aliased")
	}
	for _, query := range []string{`process where stringContains("a","b")`, `process where concat(a,b) like "x"`, `process where concat(a,b) in ("x")`} {
		p, s := ExtractConditions(query), AnalyzeQuery(query)
		if len(p.Errors)+len(s.Errors) > 0 || len(p.Conditions)+len(s.Conditions) != 0 {
			t.Fatalf("invented flat predicate: %s %+v %+v", query, p, s)
		}
	}
}

func TestBooleanCallCoFieldsBudgets(t *testing.T) {
	query := `process where stringContains(concat(a,b,c),concat(d,e,f))`
	full := newParseBudget(context.Background())
	p := extractWithBudget(query, full)
	requireNoErrors(t, p)
	for _, resource := range []string{"work", "output"} {
		b := newParseBudget(context.Background())
		if resource == "work" {
			b.work = maxParseWork - full.work - 1
		} else {
			b.output = MaxOutputBytes - full.output - 1
		}
		r := extractWithBudget(query, b)
		if len(r.Errors) == 0 || !strings.Contains(strings.Join(r.Errors, " "), resource) || len(r.Conditions) > 0 || r.Expression != nil {
			t.Fatalf("%s failure leaked metadata: %+v", resource, r)
		}
	}
	fullSemantic := newParseBudget(context.Background())
	semantic := analyzeWithBudget(query, fullSemantic)
	if len(semantic.Errors) > 0 {
		t.Fatal(semantic.Errors)
	}
	for _, resource := range []string{"work", "output"} {
		b := newParseBudget(context.Background())
		if resource == "work" {
			b.work = maxParseWork - fullSemantic.work - 1
		} else {
			b.output = MaxOutputBytes - fullSemantic.output - 1
		}
		r := analyzeWithBudget(query, b)
		if len(r.Errors) == 0 || !strings.Contains(strings.Join(r.Errors, " "), resource) || len(r.Conditions) > 0 || r.Expression != nil {
			t.Fatalf("semantic %s failure leaked metadata: %+v", resource, r)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if r := ExtractConditionsContext(ctx, query); len(r.Errors) == 0 || len(r.Conditions) > 0 {
		t.Fatalf("cancellation: %+v", r)
	}
	if r := AnalyzeQueryContext(ctx, query); len(r.Errors) == 0 || len(r.Conditions) > 0 {
		t.Fatalf("semantic cancellation: %+v", r)
	}
}
