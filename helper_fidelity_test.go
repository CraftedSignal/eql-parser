package eql

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestComplexWhereCompletePredicates(t *testing.T) {
	for _, tc := range []struct {
		q    string
		want bool
	}{
		{`process where process.args_count == length(process.name)`, true},
		{`process where length(process.name) == process.args_count`, true},
		{`process where true | filter process.args_count == length(process.name)`, true},
		{`process where true | head 1 | filter process.args_count == length(process.name)`, true},
		{`process where true == (process.name in ("a"))`, true},
		{`process where length("abc") == 3`, true},
		{`process where process.args_count == 3`, false},
		{`process where true`, false},
		{`process where 1 == 1`, false},
		{`process where process.name == "length(x)"`, false},
		{`process where true | sort length(process.name)`, false},
	} {
		t.Run(tc.q, func(t *testing.T) {
			for _, r := range []*ParseResult{ExtractConditions(tc.q), ExtractConditionsContext(context.Background(), tc.q)} {
				if len(r.Errors) > 0 {
					t.Fatalf("errors: %v", r.Errors)
				}
				if got := HasComplexWhereConditions(r); got != tc.want {
					t.Errorf("got %v want %v", got, tc.want)
				}
				data, _ := json.Marshal(r)
				var copy ParseResult
				if err := json.Unmarshal(data, &copy); err != nil {
					t.Fatal(err)
				}
				if got := HasComplexWhereConditions(&copy); got != tc.want {
					t.Errorf("JSON got %v want %v", got, tc.want)
				}
			}
		})
	}
}

func TestEventTypeSysmonProviderEvidence(t *testing.T) {
	for _, tc := range []struct{ tail, want string }{
		{`and process.name == "Sysmon.exe"`, "windows_4688"},
		{`and user.name == "sysmon"`, "windows_4688"},
		{`and event.provider == "Microsoft-Windows-Security-Auditing" and process.name == "Sysmon.exe"`, "windows_4688"},
		{`and event.provider != "Microsoft-Windows-Sysmon"`, "windows_4688"},
		{`and not event.provider == "Microsoft-Windows-Sysmon"`, "windows_4688"},
		{`and event.provider regex "(Sysmon|Security)"`, "windows_4688"},
		{`and event.provider in ("Microsoft-Windows-Sysmon","Security")`, "windows_4688"},
		{`and event.provider == "Microsoft-Windows-Sysmon"`, "sysmon_4688"},
		{`and winlog.provider_name : "Microsoft-Windows-Sysmon"`, "sysmon_4688"},
		{`and provider in ("Sysmon","Microsoft-Windows-Sysmon")`, "sysmon_4688"},
		{`and event.module == "sysmon"`, "sysmon_4688"},
		{`and Event.Provider == "Microsoft-Windows-Sysmon"`, "windows_4688"},
		{``, "windows_4688"},
	} {
		q := `process where event.code == "4688" ` + tc.tail
		t.Run(q, func(t *testing.T) {
			for _, r := range []*ParseResult{ExtractConditions(q), ExtractConditionsContext(context.Background(), q)} {
				if len(r.Errors) > 0 {
					t.Fatal(r.Errors)
				}
				if got := GetEventTypeFromConditions(r); got != tc.want {
					t.Errorf("got %q want %q", got, tc.want)
				}
				data, _ := json.Marshal(r)
				var copy ParseResult
				if err := json.Unmarshal(data, &copy); err != nil {
					t.Fatal(err)
				}
				if got := GetEventTypeFromConditions(&copy); got != tc.want {
					t.Errorf("JSON got %q want %q", got, tc.want)
				}
			}
		})
	}
	// Preserve the established first-code/list heuristic; this is not a universal
	// required-event proof and does not reinterpret Boolean alternatives.
	if got := GetEventTypeFromConditions(ExtractConditions(`process where event.code in ("4688","4689")`)); got != "windows_4688" {
		t.Fatal(got)
	}
}

func TestComplexWhereLegacyAndBoundedModels(t *testing.T) {
	scalar := func(text string) *ConditionExpression {
		return &ConditionExpression{Operator: BooleanScalar, Scalar: &ScalarPredicate{Syntax: text}}
	}
	cycle := &ConditionExpression{Operator: BooleanAnd}
	cycle.Children = []*ConditionExpression{scalar("true"), cycle}
	value := &ValueExpression{Kind: ValueNot}
	value.Children = []*ValueExpression{value}
	deep := scalar("true")
	for i := 0; i < helperPredicateDepth+1; i++ {
		deep = &ConditionExpression{Operator: BooleanAnd, Children: []*ConditionExpression{scalar("true"), deep}}
	}
	recursive := &ParseResult{Sequence: &SequenceInfo{Kind: "sequence"}}
	recursive.Sequence.Steps = []SequenceStepInfo{{Subquery: recursive}}
	for name, tc := range map[string]struct {
		r    *ParseResult
		want bool
	}{
		"empty":                       {&ParseResult{}, false},
		"legacy plain":                {&ParseResult{Conditions: []Condition{{Field: "x", Operator: "==", Value: "1"}}}, false},
		"legacy RHS call":             {&ParseResult{Conditions: []Condition{{Field: "x", Operator: "==", RHS: &Operand{Kind: OperandExpression, Text: "length(y)"}}}}, true},
		"legacy contradictory syntax": {&ParseResult{Conditions: []Condition{{Field: "x", Operator: "==", PredicateSyntax: "x == 1", RHS: &Operand{Kind: OperandExpression, Text: "length(y)"}}}}, true},
		"legacy filter":               {&ParseResult{Pipes: []PipeInfo{{Name: "head", Args: []string{"1"}}, {Name: "filter", Args: []string{"a == length(b)"}}}}, true},
		"legacy nonfilter":            {&ParseResult{Pipes: []PipeInfo{{Name: "sort", Args: []string{"length(a)"}}}}, false},
		"scalar literal":              {&ParseResult{Expression: scalar(`"length(x)" == "length(y)"`)}, false},
		"scalar list":                 {&ParseResult{Expression: scalar(`true == x in ("a")`)}, true},
		"malformed scalar":            {&ParseResult{Expression: scalar("x ==")}, true},
		"unknown operand":             {&ParseResult{Conditions: []Condition{{Field: "x", Operator: "==", RHS: &Operand{Kind: "unknown"}}}}, true},
		"unknown operator":            {&ParseResult{Conditions: []Condition{{Field: "x", Operator: "unknown"}}}, true},
		"cycle":                       {&ParseResult{Expression: cycle}, true},
		"deep":                        {&ParseResult{Expression: deep}, true},
		"value cycle":                 {&ParseResult{Expression: &ConditionExpression{Operator: BooleanValue, Value: &ValuePredicate{Expression: value}}}, true},
		"query cycle":                 {recursive, true},
		"invalid index":               {&ParseResult{Expression: &ConditionExpression{Operator: BooleanCondition, ConditionIndex: 9}}, true},
		"nil payload":                 {&ParseResult{Expression: &ConditionExpression{Operator: BooleanScalar}}, true},
		"oversize syntax":             {&ParseResult{Expression: scalar(strings.Repeat("x", helperPredicateBytes+1))}, true},
		"oversize children":           {&ParseResult{Expression: &ConditionExpression{Operator: BooleanAnd, Children: make([]*ConditionExpression, helperPredicateItems+1)}}, true},
		"errors":                      {&ParseResult{Errors: []string{"recovery"}}, true},
	} {
		t.Run(name, func(t *testing.T) {
			if got := HasComplexWhereConditions(tc.r); got != tc.want {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
	// Plain predicates exhaust one shared allowance rather than receiving a fresh
	// parser/work/text budget for each leaf. The helper then declines simplicity.
	r := &ParseResult{Pipes: make([]PipeInfo, 100)}
	for i := range r.Pipes {
		r.Pipes[i] = PipeInfo{Name: "filter", Args: []string{`x == "` + strings.Repeat("a", 2000) + `"`}}
	}
	if !HasComplexWhereConditions(r) {
		t.Fatal("aggregate predicate text/work budget was refreshed")
	}
}

func TestComplexWhereSharedBudgetAndSequenceContexts(t *testing.T) {
	for _, q := range []string{
		`sequence [process where true] [file where a == length(b)]`,
		`sequence with maxspan=5s [process where true] ![file where a == length(b)]`,
		`sequence [process where true] [file where true] until [process where a == length(b)]`,
	} {
		r := ExtractConditions(q)
		if len(r.Errors) > 0 || !HasComplexWhereConditions(r) {
			t.Fatalf("predicate context lost: %s %+v", q, r)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p := newPredicateInspector(ctx)
	func() {
		defer func() {
			if recover() == nil {
				t.Error("shared canceled budget was ignored")
			}
		}()
		p.source("x == 1", 0)
	}()
}

func TestSysmonProviderLegacyAndUnknownOperands(t *testing.T) {
	for name, c := range map[string]Condition{
		"field RHS":                 {Field: "event.provider", Operator: "==", Value: "sysmon", ValueIsField: true},
		"typed field":               {Field: "event.provider", Operator: "==", Value: "sysmon", RHS: &Operand{Kind: OperandField, Text: "sysmon"}},
		"typed expression":          {Field: "event.provider", Operator: "==", Value: "sysmon", RHS: &Operand{Kind: OperandExpression, Text: `concat("sys","mon")`}},
		"legacy regex":              {Field: "provider", Operator: "regex", Value: "Sysmon|Security"},
		"legacy mixed alternatives": {Field: "provider", Operator: "==", Value: "Sysmon", Alternatives: []string{"Sysmon", "Security"}},
	} {
		r := &ParseResult{Conditions: []Condition{{Field: "event.code", Operator: "==", Value: "1"}, c}}
		if got := GetEventTypeFromConditions(r); got != "windows_1" {
			t.Errorf("%s: %q", name, got)
		}
	}
	r := &ParseResult{Conditions: []Condition{{Field: "event.code", Operator: "==", Value: "1"}, {Field: "provider", Operator: "==", Value: "Sysmon"}}}
	if got := GetEventTypeFromConditions(r); got != "sysmon_1" {
		t.Fatal("legacy literal provider hint lost", got)
	}
	r.Conditions = make([]Condition, helperPredicateItems+1)
	if GetEventTypeFromConditions(r) != "" {
		t.Fatal("oversized heuristic inferred a type")
	}
}

func TestEventTypeProviderScope(t *testing.T) {
	for _, tc := range []struct{ query, want string }{
		{`sequence [process where event.code == "4688"] [file where event.provider == "Sysmon"]`, "windows_4688"},
		{`sequence [process where event.code == "4688"] [file where true] until [process where event.provider == "Sysmon"]`, "windows_4688"},
		{`process where event.code == "4688" | filter event.provider == "Sysmon"`, "windows_4688"},
		{`process where event.provider == "Sysmon" | filter event.code == "4688"`, "windows_4688"},
		{`process where true | filter event.code == "4688" and event.provider == "Sysmon"`, "sysmon_4688"},
		{`sequence [process where event.code == "4688" and event.provider == "Sysmon"] [file where true]`, "sysmon_4688"},
	} {
		for _, r := range []*ParseResult{ExtractConditions(tc.query), ExtractConditionsContext(context.Background(), tc.query)} {
			if len(r.Errors) > 0 {
				t.Fatalf("%s: %v", tc.query, r.Errors)
			}
			data, _ := json.Marshal(r)
			var copy ParseResult
			if err := json.Unmarshal(data, &copy); err != nil {
				t.Fatal(err)
			}
			for _, gotResult := range []*ParseResult{r, &copy} {
				if got := GetEventTypeFromConditions(gotResult); got != tc.want {
					t.Errorf("%s: %s want %s", tc.query, got, tc.want)
				}
			}
		}
	}
	base := Condition{Field: "event.code", Operator: "==", Value: "1"}
	for name, change := range map[string]func(*Condition){
		"missing": func(c *Condition) { c.FromMissing = true }, "until": func(c *Condition) { c.FromUntil = true },
		"category": func(c *Condition) { c.EventCategory = "file" }, "any": func(c *Condition) { c.EventCategoryAny = true },
		"lineage": func(c *Condition) { c.Lineage = "child" },
	} {
		t.Run(name, func(t *testing.T) {
			provider := Condition{Field: "provider", Operator: "==", Value: "Sysmon"}
			change(&provider)
			if got := GetEventTypeFromConditions(&ParseResult{Conditions: []Condition{base, provider}}); got != "windows_1" {
				t.Fatal(got)
			}
		})
	}
}

func TestComplexWhereMalformedOperandPayloads(t *testing.T) {
	for _, operand := range []Operand{
		{Kind: OperandExpression, Text: "1", Items: []Operand{{Kind: OperandExpression, Text: "length(x)"}}},
		{Kind: OperandExpression, Text: "1", Optional: true},
		{Kind: OperandString, Text: "plain", Optional: true},
		{Kind: OperandNumber, Text: "1", Items: []Operand{{Kind: OperandString, Text: "x"}}},
	} {
		if !HasComplexWhereConditions(&ParseResult{Conditions: []Condition{{Field: "x", Operator: "==", RHS: &operand}}}) {
			t.Fatalf("invalid operand certified simple: %+v", operand)
		}
	}
}

func TestEventTypeMalformedProviderOperands(t *testing.T) {
	for _, operand := range []Operand{
		{Kind: OperandString, Text: "Sysmon", Optional: true},
		{Kind: OperandList, Optional: true, Items: []Operand{{Kind: OperandString, Text: "Sysmon"}}},
		{Kind: OperandList, Items: []Operand{{Kind: OperandString, Text: "Sysmon", Optional: true}}},
		{Kind: OperandList, Items: []Operand{{Kind: OperandString, Text: "Sysmon"}}},
	} {
		r := &ParseResult{Conditions: []Condition{{Field: "event.code", Operator: "==", Value: "1"}, {Field: "provider", Operator: "==", Value: "Sysmon", RHS: &operand}}}
		if got := GetEventTypeFromConditions(r); got != "windows_1" {
			t.Fatalf("%+v: %s", operand, got)
		}
	}
	r := ExtractConditions(`process where event.code == "1" and (provider == "Sysmon" or provider == "Microsoft-Windows-Sysmon")`)
	if len(r.Errors) > 0 {
		t.Fatal(r.Errors)
	}
	if got := GetEventTypeFromConditions(r); got != "sysmon_1" {
		t.Fatal(got)
	}
}

func TestEventTypeSharedScopeTextBudget(t *testing.T) {
	for _, scope := range []string{"category", "lineage"} {
		code := Condition{Field: "event.code", Operator: "==", Value: "1"}
		provider := Condition{Field: "provider", Operator: "==", Value: "Sysmon"}
		oversized := strings.Repeat("x", helperPredicateBytes+1)
		if scope == "category" {
			code.EventCategory = oversized
			provider.EventCategory = oversized
		} else {
			code.Lineage = oversized
			provider.Lineage = oversized
		}
		if got := GetEventTypeFromConditions(&ParseResult{Conditions: []Condition{code, provider}}); got != "" {
			t.Fatalf("%s bypassed text budget: %s", scope, got)
		}
	}
}
