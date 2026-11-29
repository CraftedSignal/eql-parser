package eql

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// Elastic validates all join/sequence terms, including until, before removing
// the expiration term. Global keys apply to every term and do not compensate
// for a mismatched number of local keys.
// https://github.com/elastic/elasticsearch/blob/main/x-pack/plugin/eql/src/main/java/org/elasticsearch/xpack/eql/parser/LogicalPlanBuilder.java
func TestUntilJoinKeyArityMismatch(t *testing.T) {
	for _, kind := range []string{"sequence", "join"} {
		for _, header := range []string{"", " by ?host.id, host.id"} {
			for _, keys := range [][2]string{{" by pid", ""}, {"", " by pid"}, {" by pid, tid", " by pid"}, {" by ?pid", " by ?pid, tid"}} {
				query := kind + header + " [process where true]" + keys[0] + " [file where true]" + keys[0] + " until [process where false]" + keys[1]
				assertUntilKeyMismatch(t, query)
			}
		}
	}
	// Repetition affects event cardinality, not the join-key arity contract.
	for _, runs := range []int{2, 100} {
		assertUntilKeyMismatch(t, fmt.Sprintf("sequence [process where true] by pid with runs=%d until [process where false]", runs))
		assertUntilKeyMismatch(t, fmt.Sprintf("sequence [process where true] by pid [file where true] by pid until [process where false] with runs=%d", runs))
		assertUntilKeyMismatch(t, fmt.Sprintf("sequence [process where true] by pid until [process where false] with runs=%d", runs))
	}
}

func assertUntilKeyMismatch(t *testing.T, query string) {
	t.Helper()
	for api, parse := range map[string]func(string) (*Query, error){"Parse": Parse, "ParseContext": func(q string) (*Query, error) { return ParseContext(context.Background(), q) }} {
		ast, err := parse(query)
		if err == nil || !strings.Contains(err.Error(), "join key count") {
			t.Errorf("%s accepted mismatched until keys: %s: %v", api, query, err)
		}
		if ast == nil || ast.Body.(*Sequence).Until == nil {
			t.Errorf("%s lost partial until AST", api)
		}
	}
	for api, errs := range map[string][]string{
		"Extract":        ExtractConditions(query).Errors,
		"ExtractContext": ExtractConditionsContext(context.Background(), query).Errors,
		"Analyze":        AnalyzeQuery(query).Errors,
		"AnalyzeContext": AnalyzeQueryContext(context.Background(), query).Errors,
	} {
		if !strings.Contains(strings.Join(errs, " "), "join key count") {
			t.Errorf("%s omitted until key diagnostic: %s: %v", api, query, errs)
		}
	}
}

func TestUntilJoinKeyArityControls(t *testing.T) {
	for _, kind := range []string{"sequence", "join"} {
		for _, header := range []string{"", " by ?host.id, host.id"} {
			// Computed keys remain a parser extension: this test protects authored
			// expression counts, without asserting backend execution support.
			for _, keys := range [][2]string{{"", ""}, {" by pid", " by other_pid"}, {" by ?pid, tid", " by ?other_pid, other_tid"}, {" by length(name)", " by length(other_name)"}, {" by pid, pid", " by ?other_pid, ?other_pid"}} {
				query := kind + header + " [process where true]" + keys[0] + " [file where true]" + keys[0] + " until [process where false]" + keys[1]
				assertUntilKeyValid(t, query)
			}
		}
	}
	for _, query := range []string{
		`sequence by host.id [process where true] by pid with runs=2 until [process where false] by other_pid`,
		`sequence by host.id [process where true] by pid until [process where false] by other_pid with runs=2`,
		`sequence by host.id [process where true] by pid [file where true] by pid until [process where false] by other_pid with runs=100`,
	} {
		assertUntilKeyValid(t, query)
	}
}

func assertUntilKeyValid(t *testing.T, query string) {
	t.Helper()
	ast, err := Parse(query)
	if err != nil {
		t.Fatalf("valid query rejected: %s: %v", query, err)
	}
	round, err := Parse(ast.String())
	if err != nil || round.String() != ast.String() {
		t.Fatalf("unstable valid query: %s: %v", query, err)
	}
	if _, err := ParseContext(context.Background(), query); err != nil {
		t.Fatalf("valid context parse: %v", err)
	}
	for api, errs := range map[string][]string{
		"Extract":        ExtractConditions(query).Errors,
		"ExtractContext": ExtractConditionsContext(context.Background(), query).Errors,
		"Analyze":        AnalyzeQuery(query).Errors,
		"AnalyzeContext": AnalyzeQueryContext(context.Background(), query).Errors,
	} {
		if len(errs) != 0 {
			t.Errorf("%s rejected valid until keys: %s: %v", api, query, errs)
		}
	}
}
