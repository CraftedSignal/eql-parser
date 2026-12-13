package eql

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

type legacyExpected struct {
	Index     int                  `json:"index"`
	Category  string               `json:"category"`
	Ownership string               `json:"ownership"`
	Calls     []legacyExpectedCall `json:"calls"`
}

type legacyExpectedCall struct {
	Name    string   `json:"name"`
	Field   string   `json:"field"`
	Strings []string `json:"string_args"`
}

func legacyShape(e Expr, calls *[]*Call) string {
	switch n := e.(type) {
	case *Paren:
		return legacyShape(n.X, calls)
	case *Not:
		return "not(" + legacyShape(n.X, calls) + ")"
	case *Binary:
		if n.Op == "and" || n.Op == "or" {
			return n.Op + "(" + legacyShape(n.L, calls) + "," + legacyShape(n.R, calls) + ")"
		}
		if n.Op == "==" {
			return "eq(" + legacyShape(n.L, calls) + "," + legacyShape(n.R, calls) + ")"
		}
	case *Field:
		return "field(" + n.Name() + ")"
	case *Literal:
		return fmt.Sprintf("%q", n.Value)
	case *InExpr:
		var values []string
		for _, v := range n.List {
			values = append(values, legacyShape(v, calls))
		}
		return "in(" + strings.TrimSuffix(strings.TrimPrefix(legacyShape(n.X, calls), "field("), ")") + ",[" + strings.Join(values, ",") + "])"
	case *Call:
		i := len(*calls)
		*calls = append(*calls, n)
		return fmt.Sprintf("call%d", i)
	}
	return fmt.Sprintf("unexpected(%T)", e)
}

func TestLegacyTrailingCommaOriginalQueries(t *testing.T) {
	var cases []legacyExpected
	if err := json.Unmarshal([]byte(legacyOriginalExpectations), &cases); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open("testdata/real_eql_corpus.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := f.Close(); err != nil {
			t.Errorf("close corpus: %v", err)
		}
	}()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 4096), 4<<20)
	rows := []string{}
	for scanner.Scan() {
		var row struct {
			Query string `json:"query"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row.Query)
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		t.Run(fmt.Sprint(tc.Index), func(t *testing.T) {
			query := rows[tc.Index]
			parsed, err := Parse(query)
			if err != nil {
				t.Fatal(err)
			}
			event, ok := parsed.Body.(*EventQuery)
			if !ok || event.Category != tc.Category {
				t.Fatalf("category: %+v", parsed.Body)
			}
			var calls []*Call
			shape := legacyShape(event.Where, &calls)
			// The field node in an equality is written without its wrapper in the authored expectation.
			shape = strings.ReplaceAll(shape, "eq(field(process_name),", "eq(process_name,")
			if shape != tc.Ownership {
				t.Errorf("ownership = %s; want %s", shape, tc.Ownership)
			}
			if len(calls) != len(tc.Calls) {
				t.Fatalf("calls = %d, want %d", len(calls), len(tc.Calls))
			}
			for i, c := range calls {
				want := tc.Calls[i]
				if c.Name != want.Name || len(c.Args) != 1+len(want.Strings) {
					t.Fatalf("call %d: %+v", i, c)
				}
				field, ok := c.Args[0].(*Field)
				if !ok || field.Name() != want.Field {
					t.Fatalf("field: %v", c.Args[0])
				}
				for j, v := range want.Strings {
					literal, ok := c.Args[j+1].(*Literal)
					if !ok || literal.Kind != LitString || literal.Value != v {
						t.Errorf("arg %d/%d: %#v want %q", i, j, c.Args[j+1], v)
					}
				}
			}
			ex := ExtractConditions(query)
			sem := AnalyzeQuery(query)
			if len(ex.Errors) != 0 || ex.ExpressionIncomplete || ex.Expression == nil || len(sem.Errors) != 0 || sem.ExpressionIncomplete || sem.Expression == nil {
				t.Fatalf("extract=%+v analysis=%+v", ex, sem)
			}
			if !reflect.DeepEqual(ex.EventCategories, []string{tc.Category}) || !reflect.DeepEqual(sem.EventCategories, []string{tc.Category}) {
				t.Fatal("category lost")
			}

			// Every original call remains an opaque semantic leaf in the authored Boolean branch.
			n := 0
			projected := legacySemanticShape(sem.Expression, &n, tc.Calls)
			if projected != tc.Ownership {
				t.Errorf("semantic ownership = %s; want %s", projected, tc.Ownership)
			}
			for i, want := range tc.Calls {
				found := false
				for _, c := range ex.Conditions {
					if c.Operator == want.Name && c.Field == want.Field && reflect.DeepEqual(c.Alternatives, want.Strings) {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("call %d values absent from extraction: %+v", i, ex.Conditions)
				}
			}
			raw, err := json.Marshal(sem)
			if err != nil {
				t.Fatal(err)
			}
			var decoded SemanticQuery
			if err = json.Unmarshal(raw, &decoded); err != nil {
				t.Fatal(err)
			}
			n = 0
			if got := legacySemanticShape(decoded.Expression, &n, tc.Calls); got != tc.Ownership || !reflect.DeepEqual(decoded.EventCategories, []string{tc.Category}) {
				t.Errorf("decoded semantic: %s %+v", got, decoded)
			}
			raw, err = json.Marshal(ex)
			if err != nil {
				t.Fatal(err)
			}
			var decodedExtract ParseResult
			if err = json.Unmarshal(raw, &decodedExtract); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(decodedExtract.Expression, ex.Expression) || !reflect.DeepEqual(decodedExtract.Conditions, ex.Conditions) || !reflect.DeepEqual(decodedExtract.EventCategories, ex.EventCategories) {
				t.Error("decoded extraction lost projection")
			}

		})
	}
}

const legacyOriginalExpectations = `[{"index":1101,"category":"process","ownership":"and(field(subtype.create),call0)","calls":[{"name":"wildcard","field":"process_name","string_args":["*.pif","*.pdf","*.docx","*.doc","*.xlsx","*.xls","*.pptx","*.ppt","*.txt","*.rtf","*.gif","*.jpg","*.png","*.bmp","*.vbs","*.vbe","*.bat","*.js","*.cmd","*.wsh","*.ps1","* "]}]},{"index":1136,"category":"process","ownership":"and(field(subtype.create),or(eq(process_name,\"uname\"),and(in(process_name,[\"cat\",\"more\",\"less\"]),call0)))","calls":[{"name":"wildcard","field":"command_line","string_args":["* /etc/issue*","* /proc/version*","* /etc/profile*","* /etc/services*","* /proc/cpuinfo*"]}]},{"index":1171,"category":"registry","ownership":"and(call0,call1)","calls":[{"name":"wildcard","field":"registry_path","string_args":["*\\Software\\Microsoft\\Windows NT\\CurrentVersion\\Image File Execution Options\\*\\Debugger","*\\Software\\Wow6432Node\\Microsoft\\Windows NT\\CurrentVersion\\Image File Execution Options\\*\\Debugger"]},{"name":"wildcard","field":"registry_path","string_args":["*\\sethc.exe\\*","*\\utilman.exe\\*","*\\narrator.exe\\*","*\\osk.exe\\*","*\\magnify.exe\\*","*\\displayswitch.exe\\*","*\\atbroker.exe\\*"]}]},{"index":1183,"category":"file","ownership":"and(not(field(subtype.delete)),call0)","calls":[{"name":"wildcard","field":"file_path","string_args":["*:\\Users\\*\\AppData\\Roaming\\Microsoft\\Templates\\Normal.dotm","*:\\Users\\AppData\\Roaming\\Microsoft\\Excel\\XLSTART\\PERSONAL.XLSB"]}]}]`

func legacySemanticShape(e *SemanticExpression, calls *int, expected []legacyExpectedCall) string {
	if e == nil {
		return "nil"
	}
	switch e.Operator {
	case BooleanAnd, BooleanOr:
		parts := make([]string, len(e.Children))
		for i, c := range e.Children {
			parts[i] = legacySemanticShape(c, calls, expected)
		}
		return string(e.Operator) + "(" + strings.Join(parts, ",") + ")"
	case BooleanScalar:
		if e.Scalar == nil {
			return "missing scalar"
		}
		i := *calls
		*calls++
		if i >= len(expected) || e.Scalar.Negated {
			return "unexpected scalar"
		}
		want := expected[i]
		parts := []string{want.Field}
		for _, v := range want.Strings {
			parts = append(parts, strconv.Quote(v))
		}
		syntax := want.Name + "(" + strings.Join(parts, ", ") + ")"
		if e.Scalar.Syntax != syntax {
			return fmt.Sprintf("wrong scalar %q", e.Scalar.Syntax)
		}
		return fmt.Sprintf("call%d", i)
	case BooleanCondition:
		c := e.Condition
		if c == nil {
			return "missing condition"
		}
		if c.Field == "subtype.create" {
			return "field(subtype.create)"
		}
		if c.Field == "subtype.delete" && c.Negated {
			return "not(field(subtype.delete))"
		}
		if c.Operator == "==" {
			return fmt.Sprintf("eq(%s,%q)", c.Field, c.Value)
		}
		if c.Operator == "in" {
			v := make([]string, len(c.Alternatives))
			for i, s := range c.Alternatives {
				v[i] = fmt.Sprintf("%q", s)
			}
			return "in(" + c.Field + ",[" + strings.Join(v, ",") + "])"
		}
	}
	return fmt.Sprintf("unexpected(%+v)", e)
}
