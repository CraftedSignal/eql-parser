package eql

import (
	"context"
	"strings"
	"testing"
)

// Elastic counts expanded sequence terms (including UNTIL before removal) and
// caps them at 256; samples have at most five filters.
// https://github.com/elastic/elasticsearch/blob/4c2ca9ea6e3ed7d649327d94297960dd3d60b594/x-pack/plugin/eql/src/main/java/org/elasticsearch/xpack/eql/parser/LogicalPlanBuilder.java
func TestCorrelationMaximumQueries(t *testing.T) {
	term := `[process where process.name == "x"]`
	for _, tc := range []struct{ name, query, diagnostic string }{
		{"sequence-repeated", `sequence ` + term + ` with runs=100 ` + term + ` with runs=100 ` + term + ` with runs=57`, "sequence cannot contain more than 256 queries"},
		{"sequence-authored", `sequence ` + strings.Repeat(term+" ", 257), "sequence cannot contain more than 256 queries"},
		{"sequence-until", `sequence ` + term + ` with runs=100 ` + term + ` with runs=100 ` + term + ` with runs=56 until ` + term, "sequence cannot contain more than 256 queries"},
		{"sequence-until-runs", `sequence ` + term + ` with runs=100 ` + term + ` with runs=100 ` + term + ` with runs=55 until ` + term + ` with runs=2`, "sequence cannot contain more than 256 queries"},
		{"sequence-missing", `sequence with maxspan=1h ` + term + strings.Repeat(` ![file where true]`, 256), "sequence cannot contain more than 256 queries"},
		{"sample-six", `sample by host.id ` + strings.Repeat(term+" ", 6), "sample cannot contain more than 5 queries"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for name, parse := range map[string]func(string) (*Query, error){"parse": Parse, "parse-context": func(s string) (*Query, error) { return ParseContext(context.Background(), s) }} {
				if _, err := parse(tc.query); err == nil || !strings.Contains(err.Error(), tc.diagnostic) {
					t.Errorf("%s missing cardinality error: %v", name, err)
				}
			}
			for name, errs := range map[string][]string{"extract": ExtractConditions(tc.query).Errors, "extract-context": ExtractConditionsContext(context.Background(), tc.query).Errors, "analyze": AnalyzeQuery(tc.query).Errors, "analyze-context": AnalyzeQueryContext(context.Background(), tc.query).Errors} {
				if !strings.Contains(strings.Join(errs, " "), tc.diagnostic) {
					t.Errorf("%s missing cardinality error: %v", name, errs)
				}
			}
		})
	}
}

func TestCorrelationMaximumQueriesBoundaries(t *testing.T) {
	term := `[process where process.name == "x"]`
	for _, query := range []string{
		`sequence ` + term + ` with runs=100 ` + term + ` with runs=100 ` + term + ` with runs=56`,
		`sequence ` + strings.Repeat(term+" ", 256),
		`sequence ` + term + ` with runs=100 ` + term + ` with runs=100 ` + term + ` with runs=55 until ` + term,
		`sequence ` + term + ` with runs=100 ` + term + ` with runs=100 ` + term + ` with runs=54 until ` + term + ` with runs=2`,
		`sequence with maxspan=1h ` + term + strings.Repeat(` ![file where true]`, 255),
		`sample by host.id ` + strings.Repeat(term+" ", 5),
	} {
		if _, err := Parse(query); err != nil {
			t.Fatal(err)
		}
		if errs := ExtractConditions(query).Errors; len(errs) != 0 {
			t.Fatal(errs)
		}
		if errs := AnalyzeQuery(query).Errors; len(errs) != 0 {
			t.Fatal(errs)
		}
	}
}
