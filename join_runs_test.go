package eql

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// Elastic's joinTerm has no with clause; only sequenceTerm permits runs.
// https://github.com/elastic/elasticsearch/blob/main/x-pack/plugin/eql/src/main/antlr/EqlBase.g4
func TestJoinRejectsRuns(t *testing.T) {
	for _, runs := range []int{1, 2, 100} {
		for _, term := range []int{0, 1, 2} {
			t.Run(fmt.Sprintf("term%d/runs%d", term, runs), func(t *testing.T) {
				steps := []string{`[process where process.name == "cmd.exe"] by host.id`, `[file where file.name == "out"] by host.id`, `[process where true] by host.id`}
				steps[term] += fmt.Sprintf(" with runs=%d", runs)
				query := "join " + steps[0] + " " + steps[1] + " until " + steps[2]
				for name, parse := range map[string]func(string) (*Query, error){"parse": Parse, "parse-context": func(s string) (*Query, error) { return ParseContext(context.Background(), s) }} {
					if ast, err := parse(query); err == nil || !strings.Contains(err.Error(), "join does not support 'with runs'") {
						t.Errorf("%s accepted join repetition: ast=%+v err=%v", name, ast, err)
					}
				}
				for name, errs := range map[string][]string{"extract": ExtractConditions(query).Errors, "analyze": AnalyzeQuery(query).Errors, "extract-context": ExtractConditionsContext(context.Background(), query).Errors, "analyze-context": AnalyzeQueryContext(context.Background(), query).Errors} {
					if !strings.Contains(strings.Join(errs, " "), "join does not support 'with runs'") {
						t.Errorf("%s omitted diagnostic: %v", name, errs)
					}
				}
			})
		}
	}
}

func TestJoinAndSequenceTermCompatibility(t *testing.T) {
	for _, query := range []string{
		`join by host.id [process where true] [file where true] until [process where false]`,
		`join [process where true] by host.id [file where true] by host.id`,
		`sequence by host.id [process where true] with runs=2 [file where true]`,
		`sequence by host.id [process where true] [file where true] until [process where false] with runs=2`,
	} {
		ast, err := Parse(query)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = Parse(ast.String()); err != nil {
			t.Fatalf("round trip: %v", err)
		}
		if errs := ExtractConditions(query).Errors; len(errs) > 0 {
			t.Fatal(errs)
		}
		if errs := AnalyzeQuery(query).Errors; len(errs) > 0 {
			t.Fatal(errs)
		}
	}
}
