package eql

import (
	"context"
	"strings"
	"testing"
)

// Elastic LogicalPlanBuilder rejects sample pipes and duplicate attribute names
// in each term's combined global/local keys. IdentifierBuilder unquotes path
// segments before joining them, and optionality does not change the name.
// https://github.com/elastic/elasticsearch/blob/4c2ca9ea6e3ed7d649327d94297960dd3d60b594/x-pack/plugin/eql/src/main/java/org/elasticsearch/xpack/eql/parser/LogicalPlanBuilder.java
func TestSampleSemanticValidation(t *testing.T) {
	for _, tc := range []struct{ name, query, diagnostic string }{
		{"pipe", `sample by host.id [process where name == "x"] [file where name == "y"] | head 1`, "samples do not support pipes"},
		{"legacy-pipe", `sample by host.id [process where name == "x"] [file where name == "y"] | unique name`, "samples do not support pipes"},
		{"global-duplicate", `sample by host.id, host.id [process where name == "x"] [file where name == "y"]`, "duplicate sample join key"},
		{"local-duplicate", `sample [process where name == "x"] by host.id, host.id [file where name == "y"] by user.id, group.id`, "duplicate sample join key"},
		{"global-local", `sample by host.id [process where name == "x"] by host.id [file where name == "y"] by user.id`, "duplicate sample join key"},
		{"optional", `sample by host.id [process where name == "x"] by ?host.id [file where name == "y"] by user.id`, "duplicate sample join key"},
		{"quoted", "sample by host.id [process where name == \"x\"] by `host`.`id` [file where name == \"y\"] by user.id", "duplicate sample join key"},
		{"parenthesized", `sample by host.id [process where name == "x"] by (host.id) [file where name == "y"] by user.id`, "duplicate sample join key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for name, parse := range map[string]func(string) (*Query, error){"parse": Parse, "context": func(q string) (*Query, error) { return ParseContext(context.Background(), q) }} {
				q, err := parse(tc.query)
				if err == nil || !strings.Contains(err.Error(), tc.diagnostic) {
					t.Errorf("%s missing diagnostic: %v", name, err)
				}
				if q == nil || q.Body == nil {
					t.Errorf("%s lost best-effort AST", name)
				}
			}
			for name, r := range map[string]*ParseResult{"extract": ExtractConditions(tc.query), "extract-context": ExtractConditionsContext(context.Background(), tc.query)} {
				if !strings.Contains(strings.Join(r.Errors, " "), tc.diagnostic) || r.Sequence == nil || len(r.Sequence.Steps) != 2 || len(r.Conditions) != 2 {
					t.Errorf("%s lost diagnostic or metadata: %+v", name, r)
				}
			}
			for name, r := range map[string]*SemanticQuery{"analyze": AnalyzeQuery(tc.query), "analyze-context": AnalyzeQueryContext(context.Background(), tc.query)} {
				if !strings.Contains(strings.Join(r.Errors, " "), tc.diagnostic) || r.Sequence == nil || len(r.Sequence.Steps) != 2 || len(r.Conditions) != 2 {
					t.Errorf("%s lost diagnostic or metadata: %+v", name, r)
				}
			}
		})
	}
}

func TestSampleSemanticValidationValidControls(t *testing.T) {
	for _, query := range []string{
		`sample by host.id [process where true] [file where true]`,
		`sample by host.id [process where true] by Host.id [file where true] by user.id`,
		`sample [process where true] by host.id [file where true] by host.id`,
		`sample by host.id [process where true] by user.id [file where true] by user.id`,
		`sequence by host.id, host.id [process where true] [file where true] | head 1`,
		`process where true | head 1`,
	} {
		if _, err := Parse(query); err != nil {
			t.Errorf("%s: %v", query, err)
		}
		if r := ExtractConditions(query); len(r.Errors) != 0 {
			t.Errorf("%s: %v", query, r.Errors)
		}
		if r := AnalyzeQuery(query); len(r.Errors) != 0 {
			t.Errorf("%s: %v", query, r.Errors)
		}
	}
}
