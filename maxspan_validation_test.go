package eql

import (
	"context"
	"strings"
	"testing"
)

// Elastic's visitSequenceParams requires an integer literal greater than zero.
// https://github.com/elastic/elasticsearch/blob/4c2ca9ea6e3ed7d649327d94297960dd3d60b594/x-pack/plugin/eql/src/main/java/org/elasticsearch/xpack/eql/parser/LogicalPlanBuilder.java
func TestMaxspanRequiresPositiveIntegerLiteral(t *testing.T) {
	for _, span := range []string{"0s", "0ms", "000s", "0.5s", "1.0s", "1e2s", "1E+2ms"} {
		for _, missing := range []bool{false, true} {
			query := "sequence with maxspan=" + span + " [process where x == 1] "
			if missing {
				query += "!"
			}
			query += "[file where y == 2]"
			name := span
			if missing {
				name += "/missing"
			}
			t.Run(name, func(t *testing.T) {
				for name, parse := range map[string]func(string) (*Query, error){"parse": Parse, "context": func(q string) (*Query, error) { return ParseContext(context.Background(), q) }} {
					ast, err := parse(query)
					if err == nil || !strings.Contains(err.Error(), "maxspan requires a positive integer literal") {
						t.Errorf("%s: %v", name, err)
					}
					if ast == nil || ast.Body == nil {
						t.Errorf("%s lost AST", name)
					}
				}
				for name, r := range map[string]*ParseResult{"extract": ExtractConditions(query), "extract-context": ExtractConditionsContext(context.Background(), query)} {
					if !strings.Contains(strings.Join(r.Errors, " "), "maxspan requires a positive integer literal") || r.Sequence == nil || r.Sequence.MaxSpan != span || len(r.Conditions) != 2 {
						t.Errorf("%s lost diagnostic/metadata: %+v", name, r)
					}
				}
				for name, r := range map[string]*SemanticQuery{"analyze": AnalyzeQuery(query), "analyze-context": AnalyzeQueryContext(context.Background(), query)} {
					if !strings.Contains(strings.Join(r.Errors, " "), "maxspan requires a positive integer literal") || r.Sequence == nil || r.Sequence.MaxSpan != span || len(r.Conditions) != 2 {
						t.Errorf("%s lost diagnostic/metadata: %+v", name, r)
					}
				}
			})
		}
	}
}

func TestMaxspanPositiveIntegerBoundaries(t *testing.T) {
	for _, span := range []string{"1ms", "1s", "0001s", "9223372036854775807ms"} {
		query := "sequence with maxspan=" + span + " [process where x == 1] ![file where y == 2]"
		if _, err := Parse(query); err != nil {
			t.Errorf("%s: %v", span, err)
		}
		if _, err := ParseContext(context.Background(), query); err != nil {
			t.Errorf("context %s: %v", span, err)
		}
		for _, r := range []*ParseResult{ExtractConditions(query), ExtractConditionsContext(context.Background(), query)} {
			if len(r.Errors) != 0 || r.Sequence == nil || r.Sequence.MaxSpan != span {
				t.Errorf("extract %s: %+v", span, r)
			}
		}
		for _, r := range []*SemanticQuery{AnalyzeQuery(query), AnalyzeQueryContext(context.Background(), query)} {
			if len(r.Errors) != 0 || r.Sequence == nil || r.Sequence.MaxSpan != span {
				t.Errorf("analyze %s: %+v", span, r)
			}
		}
	}
	// The public conversion helper has a compatibility contract independent of
	// Elasticsearch's parsed-query validation; decimal conversion remains valid.
	for span, want := range map[string]int64{"0s": 0, "0.5s": 500, "1.0s": 1000, "1e2s": 100000} {
		if got, ok := MaxSpanDuration(span); !ok || got != want {
			t.Errorf("helper %s = %d,%v", span, got, ok)
		}
	}
}

// Oversized integer text remains inspectable. These are tolerance/projection
// controls, not claims that an Elasticsearch backend accepts the magnitudes.
func TestMaxspanOverflowMetadataRemainsInspectable(t *testing.T) {
	for _, span := range []string{"9223372036854775808ms", "99999999999999999999d"} {
		query := "sequence with maxspan=" + span + " [process where x == 1] [file where y == 2]"
		for _, r := range []*ParseResult{ExtractConditions(query), ExtractConditionsContext(context.Background(), query)} {
			if r.Sequence == nil || r.Sequence.MaxSpan != span || r.Sequence.MaxSpanMS != 0 || len(r.Conditions) != 2 {
				t.Fatalf("lost overflow metadata: %+v", r)
			}
		}
		for _, r := range []*SemanticQuery{AnalyzeQuery(query), AnalyzeQueryContext(context.Background(), query)} {
			if r.Sequence == nil || r.Sequence.MaxSpan != span || r.Sequence.MaxSpanMS != 0 || len(r.Conditions) != 2 {
				t.Fatalf("lost overflow metadata: %+v", r)
			}
		}
	}
}

func TestMaxspanSignedTokensAlreadyReportSyntaxErrors(t *testing.T) {
	for _, span := range []string{"-1s", "+1s", "-0s", "+0s"} {
		query := "sequence with maxspan=" + span + " [process where true] [file where true]"
		if _, err := Parse(query); err == nil {
			t.Errorf("Parse accepted %s", span)
		}
		if _, err := ParseContext(context.Background(), query); err == nil {
			t.Errorf("ParseContext accepted %s", span)
		}
		for _, r := range []*ParseResult{ExtractConditions(query), ExtractConditionsContext(context.Background(), query)} {
			if len(r.Errors) == 0 {
				t.Errorf("extraction accepted %s", span)
			}
		}
		for _, r := range []*SemanticQuery{AnalyzeQuery(query), AnalyzeQueryContext(context.Background(), query)} {
			if len(r.Errors) == 0 {
				t.Errorf("analysis accepted %s", span)
			}
		}
	}
}
