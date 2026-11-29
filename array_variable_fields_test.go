package eql

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// Endgame binds the second argument only while evaluating the third:
// https://eql.readthedocs.io/en/latest/query-guide/functions.html#arraySearch
func TestArrayVariableFreeFieldsPublic(t *testing.T) {
	for _, tc := range []struct {
		predicate  string
		fields, co []string
	}{
		{`arraySearch(my_array,item,item.user=="root")`, []string{"my_array"}, nil},
		{`arrayCount(my_array,item,item.user=="root")>0`, []string{"my_array"}, nil},
		{`arraySearch(my_array,item,item.user==user.name)`, []string{"my_array", "user.name"}, []string{"user.name"}},
		{`arraySearch(my_array,item,arraySearch(item.props,p,p.level==threshold))`, []string{"my_array", "threshold"}, []string{"threshold"}},
		{`arraySearch(my_array,item,arraySearch(item.props,item,item.user==outside) and item.user==other)`, []string{"my_array", "outside", "other"}, []string{"outside", "other"}},
		{`arraySearch(my_array,item,arraySearch(item.props,p,p.level==threshold) and p.level==outside)`, []string{"my_array", "threshold", "p.level", "outside"}, []string{"threshold", "p.level", "outside"}},
		{`arraySearch(item,item,item.user==itemized.user and item.user==Item.user)`, []string{"item", "itemized.user", "Item.user"}, []string{"itemized.user", "Item.user"}},
		{"arraySearch(my_array,item,item.user==`item.user`)", []string{"my_array", "item.user"}, []string{"item.user"}},
		{`arraySearch(my_array,item,item.user=="root") and item.user=="event"`, []string{"my_array", "item.user"}, nil},
		{`stringContains(concat(arrayCount(my_array,item,item.user=="root"),global),other)`, []string{"my_array", "global", "other"}, []string{"global", "other"}},
	} {
		t.Run(tc.predicate, func(t *testing.T) {
			query := "process where " + tc.predicate
			for _, v := range []any{ExtractConditions(query), ExtractConditionsContext(context.Background(), query), AnalyzeQuery(query), AnalyzeQueryContext(context.Background(), query)} {
				data, err := json.Marshal(v)
				if err != nil {
					t.Fatal(err)
				}
				var r struct {
					Conditions     []Condition
					Fields, Errors []string
				}
				if err = json.Unmarshal(data, &r); err != nil {
					t.Fatal(err)
				}
				if len(r.Errors) > 0 || !reflect.DeepEqual(r.Fields, tc.fields) || len(r.Conditions) == 0 || !reflect.DeepEqual(r.Conditions[0].CoFields, tc.co) {
					t.Fatalf("metadata: %+v wantfields%v co%v", r, tc.fields, tc.co)
				}
				for _, name := range []string{"p", "p.level", "item.props"} {
					if contains(tc.fields, name) {
						continue
					}
					if got := ClassifyFieldUsage(&ParseResult{Conditions: r.Conditions}, name); len(got.Steps) > 0 {
						t.Fatalf("local %s acquired event role %+v", name, got)
					}
				}
			}
		})
	}
}

func TestArrayVariableScopeRolesAndPipes(t *testing.T) {
	query := `sequence with maxspan=5s [process where not arraySearch(a,x,x.v==b)] ![file where arraySearch(c,y,y.v==d)] until [process where arraySearch(e,z,z.v==f)] | filter arraySearch(g,q,q.v==h)`
	for _, v := range []any{ExtractConditions(query), ExtractConditionsContext(context.Background(), query), AnalyzeQuery(query), AnalyzeQueryContext(context.Background(), query)} {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		var r ParseResult
		if err = json.Unmarshal(data, &r); err != nil {
			t.Fatal(err)
		}
		if len(r.Errors) > 0 || !reflect.DeepEqual(r.Fields, []string{"a", "b", "c", "d", "e", "f", "g", "h"}) || len(r.Conditions) != 4 {
			t.Fatalf("scope metadata %+v", r)
		}
		for i, c := range r.Conditions {
			if !reflect.DeepEqual(c.CoFields, []string{[]string{"b", "d", "f", "h"}[i]}) {
				t.Fatal(c)
			}
		}
		if !r.Conditions[0].Negated || !r.Conditions[1].FromMissing || !r.Conditions[2].FromUntil || r.Conditions[3].PipeStage != 1 {
			t.Fatalf("scopeflags %+v", r.Conditions)
		}
		for _, local := range []string{"x", "x.v", "y.v", "z.v", "q.v"} {
			if got := ClassifyFieldUsage(&r, local); !reflect.DeepEqual(got, FieldUsage{}) {
				t.Fatalf("localrole %s %+v", local, got)
			}
		}
		if got := ClassifyFieldUsage(&r, "b"); !reflect.DeepEqual(got.Steps, []int{0}) {
			t.Fatal(got)
		}
		if got := ClassifyFieldUsage(&r, "f"); !got.InUntil {
			t.Fatal(got)
		}
		if got := ClassifyFieldUsage(&r, "h"); !got.InPipes {
			t.Fatal(got)
		}
	}
	// Sort arguments and permissively parsed computed keys use the same visitor;
	// preserving these expressions does not certify backend key-type validity.
	for _, result := range []*ParseResult{ExtractConditions(`process where true | sort arrayCount(items,item,item.v==threshold)`), ExtractConditionsContext(context.Background(), `process where true | sort arrayCount(items,item,item.v==threshold)`)} {
		requireNoErrors(t, result)
		if !reflect.DeepEqual(result.Fields, []string{"items", "threshold"}) || !ClassifyFieldUsage(result, "threshold").InPipes || ClassifyFieldUsage(result, "item.v").InPipes {
			t.Fatalf("pipe fields %+v", result)
		}
	}
	query = `sequence by arrayCount(items,item,item.v==threshold) [process where true] [file where true]`
	for _, result := range []*ParseResult{ExtractConditions(query), ExtractConditionsContext(context.Background(), query), semanticUsageResult(AnalyzeQuery(query)), semanticUsageResult(AnalyzeQueryContext(context.Background(), query))} {
		requireNoErrors(t, result)
		if !reflect.DeepEqual(result.JoinKeys, []string{"items", "threshold"}) {
			t.Fatalf("computed key fields %+v", result)
		}
	}
}

func TestArrayVariableScopeRecognitionAndPrimary(t *testing.T) {
	for _, predicate := range []string{`arraysearch(items,item,item.v==outside)`, `arraySearch~(items,item,item.v==outside)`, `arraySearch(items,?item,item.v==outside)`, `arraySearch(items,item.v,item.v==outside)`, `arraySearch(items,item[0],item.v==outside)`, `arraySearch(items,(item),item.v==outside)`, `arraySearch(items,item,item.v==outside,extra)`} {
		r := ExtractConditions("process where " + predicate)
		requireNoErrors(t, r)
		// These are not proven reference binding signatures. No local scope may be
		// fabricated from a case variant, optional/path/index declaration or arity.
		if len(r.Fields) < 3 || r.Fields[1] != "item" && r.Fields[1] != "item.v" && r.Fields[1] != "item[0]" {
			t.Fatalf("invented scope %s: %v", predicate, r.Fields)
		}
	}
	local := &Field{Path: []PathSeg{{Name: "item"}}}
	global := &Field{Path: []PathSeg{{Name: "outside"}}}
	call := &Call{Name: "arraySearch", Args: []Expr{&Literal{Kind: LitNull}, local, &Binary{Op: "==", L: local, R: global}}}
	field, fn := primaryFieldWithBudget(call, newParseBudget(context.Background()))
	if field != global || fn != "arraySearch" {
		t.Fatalf("primary selected local declaration: %+v %s", field, fn)
	}
	// Shared nodes are evaluated under their occurrence's lexical environment.
	call.Args = []Expr{local, local, local}
	nodes := collectFieldNodesWithBudget(call, newParseBudget(context.Background()))
	if len(nodes) != 1 || nodes[0] != local {
		t.Fatalf("shared source/body scope: %+v", nodes)
	}
}

func TestArrayVariableTraversalBudgetsAndGraphs(t *testing.T) {
	query := `process where arraySearch(items,item,arraySearch(item.children,item,item.v==outside))`
	for _, semantic := range []bool{false, true} {
		full := newParseBudget(context.Background())
		if semantic {
			r := analyzeWithBudget(query, full)
			if len(r.Errors) > 0 {
				t.Fatal(r.Errors)
			}
		} else {
			requireNoErrors(t, extractWithBudget(query, full))
		}
		for _, resource := range []string{"work", "output"} {
			b := newParseBudget(context.Background())
			if resource == "work" {
				b.work = maxParseWork - full.work - 1
			} else {
				b.output = MaxOutputBytes - full.output - 1
			}
			if semantic {
				r := analyzeWithBudget(query, b)
				if len(r.Errors) == 0 || len(r.Conditions) > 0 || r.Expression != nil {
					t.Fatalf("semantic limit partial %+v", r)
				}
			} else {
				r := extractWithBudget(query, b)
				if len(r.Errors) == 0 || len(r.Conditions) > 0 || r.Expression != nil {
					t.Fatalf("extraction limit partial %+v", r)
				}
			}
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if r := ExtractConditionsContext(ctx, query); len(r.Errors) == 0 || len(r.Conditions) > 0 {
		t.Fatal(r)
	}
	if r := AnalyzeQueryContext(ctx, query); len(r.Errors) == 0 || len(r.Conditions) > 0 {
		t.Fatal(r)
	}
	cycle := &Call{Name: "unknown"}
	cycle.Args = []Expr{cycle}
	wide := &Call{Name: "unknown", Args: make([]Expr, 2*MaxParseNodes+1)}
	for _, graph := range []Expr{cycle, wide} {
		func() {
			defer func() {
				v := recover()
				a, ok := v.(parseAbort)
				if !ok || !strings.Contains(a.err.Error(), "field") {
					t.Fatalf("unbounded/malformed traversal: %v", v)
				}
			}()
			collectFieldNodesWithBudget(graph, nil)
			t.Fatal("malformed graph certified")
		}()
	}
}

func TestArrayVariableSyntaxAndSubqueryOwnership(t *testing.T) {
	const query = `process where not arraySearch(items,item,item.user=="root")`
	const syntax = `arraySearch(items, item, item.user == "root")`
	p, s := ExtractConditions(query), AnalyzeQuery(query)
	requireNoErrors(t, p)
	if len(s.Errors) > 0 || p.Conditions[0].PredicateSyntax != syntax || !p.Conditions[0].Negated || p.Expression == nil || p.Expression.Scalar == nil || p.Expression.Scalar.Syntax != syntax || s.Expression == nil || s.Expression.Scalar == nil || s.Expression.Scalar.Syntax != syntax || !s.Expression.Scalar.Negated {
		t.Fatalf("opaque syntax changed: %+v %+v", p, s)
	}
	parsed, err := Parse(query)
	if err != nil {
		t.Fatal(err)
	}
	if got := parsed.String(); got != `process where not arraySearch(items, item, item.user == "root")` {
		t.Fatalf("AST syntax changed: %s", got)
	}
	semantic := AnalyzeQuery(`sequence [process where arraySearch(items,item,item.user==outside)] [file where true]`)
	if len(semantic.Errors) > 0 || semantic.Sequence == nil || semantic.Sequence.Steps[0].Subquery == nil {
		t.Fatal(semantic)
	}
	sub := semantic.Sequence.Steps[0].Subquery
	if !reflect.DeepEqual(sub.Fields, []string{"items", "outside"}) || !reflect.DeepEqual(sub.Conditions[0].CoFields, []string{"outside"}) {
		t.Fatal(sub)
	}
	semantic.Fields[0] = "root mutation"
	semantic.Conditions[0].CoFields[0] = "root mutation"
	if sub.Fields[0] != "items" || sub.Conditions[0].CoFields[0] != "outside" {
		t.Fatal("root/subquery inventories share storage")
	}
}

func TestArrayVariableTraversalTextBudget(t *testing.T) {
	b := newParseBudget(context.Background())
	b.work = 10
	defer func() {
		v := recover()
		a, ok := v.(parseAbort)
		if !ok || !strings.Contains(a.err.Error(), "work") {
			t.Fatalf("function name bypassed text budget: %v", v)
		}
	}()
	collectFieldNodesWithBudget(&Call{Name: strings.Repeat("X", 4096)}, b)
}
