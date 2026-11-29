package eql

import (
	"fmt"
	"strings"
	"testing"
)

// Elastic samples are unordered and explicitly exclude with runs:
// https://www.elastic.co/docs/reference/query-languages/eql/eql-syntax#eql-samples
func TestSampleRejectsRuns(t *testing.T) {
	for _, runs := range []int{1, 2, 100} {
		for _, term := range []int{0, 1} {
			t.Run(fmt.Sprintf("term%d/runs%d", term, runs), func(t *testing.T) {
				steps := []string{`[process where process.name == "cmd.exe"]`, `[file where file.name == "out"]`}
				steps[term] += fmt.Sprintf(" with runs=%d", runs)
				query := "sample by host.id " + strings.Join(steps, " ")
				ast, err := Parse(query)
				if err == nil || !strings.Contains(err.Error(), "sample does not support 'with runs'") {
					t.Fatalf("sample repetition accepted: ast=%+v err=%v", ast, err)
				}
				for name, errs := range map[string][]string{"extractor": ExtractConditions(query).Errors, "analyzer": AnalyzeQuery(query).Errors} {
					if !strings.Contains(strings.Join(errs, " "), "sample does not support 'with runs'") {
						t.Errorf("%s omitted sample repetition diagnostic: %v", name, errs)
					}
				}
			})
		}
	}
}

func TestSampleAndSequenceRunsCompatibility(t *testing.T) {
	for _, query := range []string{
		`sample by host.id [process where process.name == "cmd.exe"] [file where file.name == "out"]`,
		`sequence by host.id [process where process.name == "cmd.exe"] with runs=2 [file where file.name == "out"]`,
	} {
		ast, err := Parse(query)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = Parse(ast.String()); err != nil {
			t.Fatalf("round-trip: %v", err)
		}
		if errs := ExtractConditions(query).Errors; len(errs) != 0 {
			t.Fatal(errs)
		}
		if errs := AnalyzeQuery(query).Errors; len(errs) != 0 {
			t.Fatal(errs)
		}
	}
}
