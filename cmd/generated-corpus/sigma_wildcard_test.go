package main

import (
	"context"
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	sigma "github.com/craftedsignal/sigma-parser"

	eql "github.com/craftedsignal/eql-parser"
)

// These fixtures specify languages independently of legacy PCRE projections
// and canonical condition equality. The test model only interprets the emitted
// Lucene subset (escaped literals, dot, dot-star); it is not a Lucene runtime.
func TestSigmaWildcardLanguage(t *testing.T) {
	for _, tc := range []struct {
		name, key, authored, pattern string
		tokens                       []sigma.WildcardToken
		yes, no                      []string
	}{
		{"any", "Payload", "a?b", "a(.|\n|\r|\u0085|\u2028|\u2029)b", []sigma.WildcardToken{{Kind: "literal", Value: "a"}, {Kind: "any"}, {Kind: "literal", Value: "b"}}, []string{"axb", "a\nb", "a😀b", "AXB"}, []string{"ab", "axxb", "axb\n", "zaxb"}},
		{"star", "Payload", "a*b?", "a(.|\n|\r|\u0085|\u2028|\u2029)*b(.|\n|\r|\u0085|\u2028|\u2029)", []sigma.WildcardToken{{Kind: "literal", Value: "a"}, {Kind: "star"}, {Kind: "literal", Value: "b"}, {Kind: "any"}}, []string{"abx", "a\n😀bx", "ab\n"}, []string{"ab", "zabx", "abxy"}},
		{"literal", "Payload|cased", `a\?\*b`, `a\?\*b`, []sigma.WildcardToken{{Kind: "literal", Value: "a?*b"}}, []string{"a?*b"}, []string{"axxb", "A?*B", "a?*b\n"}},
		{"contains", "Payload|contains", `a\?b`, "(.|\n|\r|\u0085|\u2028|\u2029)*a\\?b(.|\n|\r|\u0085|\u2028|\u2029)*", []sigma.WildcardToken{{Kind: "star"}, {Kind: "literal", Value: "a?b"}, {Kind: "star"}}, []string{"a?b", "\na?b\n", "ZA?BZ"}, []string{"axb", "ab"}},
		{"literal_unicode", "Payload|cased", "–\u00a0\u200b😀?", "–\u00a0\u200b😀(.|\n|\r|\u0085|\u2028|\u2029)", []sigma.WildcardToken{{Kind: "literal", Value: "–\u00a0\u200b😀"}, {Kind: "any"}}, []string{"–\u00a0\u200b😀\n"}, []string{"- 😀x", "–\u00a0\u200b😀", "–\u00a0\u200b😀xx"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rule := sigmaRuleText("  sel:\n    " + tc.key + ": '" + tc.authored + "'\n  condition: sel\n")
			sig := sigma.ExtractConditions(rule)
			if len(sig.Errors) > 0 || len(sig.Conditions) != 1 {
				t.Fatalf("Sigma: %+v", sig)
			}
			c := sig.Conditions[0]
			if c.WildcardValue == nil || !reflect.DeepEqual(c.WildcardValue.Tokens, tc.tokens) {
				t.Fatalf("tokens=%+v want %+v", c.WildcardValue, tc.tokens)
			}
			query, class := SigmaToEQL(sig)
			if class != transField {
				t.Fatalf("class=%s query=%s", class, query)
			}
			res := eql.ExtractConditions(query)
			if len(res.Errors) > 0 || len(res.Conditions) != 1 {
				t.Fatalf("EQL %q: %+v", query, res)
			}
			got := res.Conditions[0]
			if got.Operator != "regex" || got.Value != tc.pattern || got.CaseInsensitive == c.CaseSensitive {
				t.Fatalf("EQL operand=%+v want %q", got, tc.pattern)
			}
			model := luceneSubsetModel(t, got.Value, got.CaseInsensitive)
			for _, value := range tc.yes {
				if !model.MatchString(value) {
					t.Errorf("%q should match", value)
				}
			}
			for _, value := range tc.no {
				if model.MatchString(value) {
					t.Errorf("%q should not match", value)
				}
			}
			want := canonAll(sigmaCanon(sig.Conditions))
			actual := canonAll(eqlCanon(res.Conditions))
			if missing, extra := compareCanon(want, actual); len(missing)+len(extra) != 0 {
				t.Fatalf("structural mismatch: %v %v", missing, extra)
			}
		})
	}
}

// Convert only the documented common subset to a full-value Unicode model.
// In particular, Go's default dot excludes LF whereas Lucene's includes it.
func luceneSubsetModel(t *testing.T, pattern string, ci bool) *regexp.Regexp {
	t.Helper()
	runes := []rune(pattern)
	var out strings.Builder
	out.WriteString(`(?s)\A(?:`)
	for i := 0; i < len(runes); i++ {
		atom := []rune("(.|\n|\r|\u0085|\u2028|\u2029)")
		if len(runes)-i >= len(atom) && string(runes[i:i+len(atom)]) == string(atom) {
			out.WriteByte('.')
			i += len(atom) - 1
			if i+1 < len(runes) && runes[i+1] == '*' {
				out.WriteByte('*')
				i++
			}
			continue
		}
		switch runes[i] {
		case '\\':
			i++
			if i == len(runes) {
				t.Fatal("trailing escape")
			}
			out.WriteString(regexp.QuoteMeta(string(runes[i])))
		case '.':
			out.WriteByte('.')
			if i+1 < len(runes) && runes[i+1] == '*' {
				out.WriteByte('*')
				i++
			}
		default:
			out.WriteString(regexp.QuoteMeta(string(runes[i])))
		}
	}
	out.WriteString(`)\z`)
	flags := ""
	if ci {
		flags = "(?i)"
	}
	return regexp.MustCompile(flags + out.String())
}

func TestSigmaWildcardLuceneReservedLiterals(t *testing.T) {
	literal := `.?+*|{}[]()"\#@&<>~^$-`
	want := `\.\?\+\*\|\{\}\[\]\(\)\"\\\#\@\&\<\>\~\^\$\-`
	pattern, ok := sigmaWildcardLucene(&sigma.WildcardOperand{Tokens: []sigma.WildcardToken{{Kind: "literal", Value: literal}}})
	if !ok || pattern != want {
		t.Fatalf("pattern=%q want %q", pattern, want)
	}
	model := luceneSubsetModel(t, pattern, false)
	if !model.MatchString(literal) || model.MatchString(literal+"\n") {
		t.Fatal("reserved punctuation changed language")
	}
}

func TestSigmaWildcardUnsupportedReasons(t *testing.T) {
	for _, tc := range []struct {
		key, value string
		reason     translateability
	}{
		{"Payload|re", `^a.b$`, transRegex},
		{"Payload|re|s", `^a.b$`, transRegex},
		{"Payload|expand", `%name%`, transExpansion},
		{"Payload|wide", `abc`, transBinary},
	} {
		sig := sigma.ExtractConditions(sigmaRuleText("  sel:\n    " + tc.key + ": '" + tc.value + "'\n  condition: sel\n"))
		if len(sig.Errors) > 0 {
			t.Fatalf("%s parse: %v", tc.key, sig.Errors)
		}
		query, reason := SigmaToEQL(sig)
		if query != "" || reason != tc.reason {
			t.Errorf("%s query=%q reason=%s", tc.key, query, reason)
		}
	}
	for _, tokens := range [][]sigma.WildcardToken{{{Kind: "bogus"}}, {{Kind: "literal", Value: string([]byte{0xff})}}, {{Kind: "any", Value: "ignored"}}, {{Kind: "star", Value: "ignored"}}} {
		c := sigma.Condition{Field: "Payload", Operator: "matches", WildcardValue: &sigma.WildcardOperand{Tokens: tokens}}
		if _, ok := sigmaCondToEQL(c); ok || sigmaUnsupported(c) != transWildcard {
			t.Fatalf("malformed tokens accepted: %+v", tokens)
		}
	}
}

func TestSigmaWildcardBooleanAndNegation(t *testing.T) {
	sig := sigma.ExtractConditions(sigmaRuleText("  a:\n    A: 'a?b'\n  b:\n    B|cased: 'x\\?y'\n  c:\n    C: 'plain'\n  condition: (a or b) and not c\n"))
	query, class := SigmaToEQL(sig)
	res := eql.ExtractConditions(query)
	if class != transField || len(res.Errors) > 0 || len(res.Conditions) != 3 {
		t.Fatalf("%s %s %+v", class, query, res)
	}
	if got := eqlShape(res, res.Expression); got != "and(or(A,B),!C)" {
		t.Fatalf("shape=%s", got)
	}
	c := sig.Conditions[0]
	c.Negated = true
	leaf, ok := sigmaCondToEQL(c)
	if !ok || !strings.HasPrefix(leaf, "not (") {
		t.Fatalf("negated leaf=%q", leaf)
	}
}

func TestRulesCorpusWildcardAndExclusions(t *testing.T) {
	var st rulesCorpusStats
	for _, detection := range []string{
		"  sel:\n    Payload: 'a?b'\n  condition: sel\n",
		"  sel:\n    Payload|re: '^a.b$'\n  condition: sel\n",
		"  sel:\n    Payload|expand: '%name%'\n  condition: sel\n",
		"  sel:\n    Payload|wide: 'abc'\n  condition: sel\n",
	} {
		checkOneRule(&st, sigmaRuleText(detection), nil)
	}
	if st.parseOK != 4 || st.fieldTrans != 1 || st.fieldPass != 1 || st.panics != 0 {
		t.Fatalf("stats=%+v", st)
	}
	for _, reason := range []translateability{transRegex, transExpansion, transBinary} {
		if st.unsupported[reason] != 1 {
			t.Fatalf("reason %s stats=%+v", reason, st)
		}
	}
}

// Removed legacy exclusions must be justified by exact public API roundtrips,
// not canonical values (which deliberately fold some typography elsewhere).
func TestSigmaUnicodeLiteralPublicRoundtrip(t *testing.T) {
	characters := []rune{'\u00a0', '\u202f', '\u2007', '\u200b', '\u200c', '\u200d', '\ufeff', '\u2060', '\u0085', '\u2028', '\u2029'}
	for _, character := range characters {
		for _, wildcard := range []bool{false, true} {
			for _, cased := range []bool{false, true} {
				t.Run(fmt.Sprintf("U+%04X/wildcard=%t/cased=%t", character, wildcard, cased), func(t *testing.T) {
					literal := "left" + string(character) + "right"
					authored, want := literal, literal
					key := "Payload"
					if cased {
						key += "|cased"
					}
					if wildcard {
						authored += "?"
						want += "(.|\n|\r|\u0085|\u2028|\u2029)"
					}
					// YAML double-quoted escapes preserve authored line separators;
					// YAML folds physical line breaks even inside single quotes.
					sig := sigma.ExtractConditions(sigmaRuleText("  sel:\n    " + key + ": " + strconv.Quote(authored) + "\n  condition: sel\n"))
					if len(sig.Errors) > 0 || len(sig.Conditions) != 1 {
						t.Fatalf("Sigma: %+v", sig)
					}
					c := sig.Conditions[0]
					if wildcard {
						expected := []sigma.WildcardToken{{Kind: "literal", Value: literal}, {Kind: "any"}}
						if c.WildcardValue == nil || !reflect.DeepEqual(c.WildcardValue.Tokens, expected) {
							t.Fatalf("authored Sigma tokens=%+v want %+v", c.WildcardValue, expected)
						}
					} else if c.Value != literal {
						t.Fatalf("authored Sigma literal=%q want %q", c.Value, literal)
					}
					query, class := SigmaToEQL(sig)
					if class != transField {
						t.Fatalf("translation class=%s query=%q", class, query)
					}
					if normalized := eql.NormalizeQuery(query); normalized != query {
						t.Fatalf("normalization changed generated characters: got %q want %q", normalized, query)
					}
					queries := []string{query}
					for name, parse := range map[string]func(string) (*eql.Query, error){"Parse": eql.Parse, "ParseContext": func(q string) (*eql.Query, error) { return eql.ParseContext(context.Background(), q) }} {
						ast, err := parse(query)
						if err != nil {
							t.Fatalf("%s: %v", name, err)
						}
						rendered := ast.String()
						again, err := parse(rendered)
						if err != nil {
							t.Fatalf("%s reparse %q: %v", name, rendered, err)
						}
						queries = append(queries, rendered, again.String())
					}
					for _, q := range queries {
						extracted := eql.ExtractConditions(q)
						extractedContext := eql.ExtractConditionsContext(context.Background(), q)
						analyzed := eql.AnalyzeQuery(q)
						analyzedContext := eql.AnalyzeQueryContext(context.Background(), q)
						for name, result := range map[string]struct {
							conditions []eql.Condition
							errors     []string
						}{
							"extract": {extracted.Conditions, extracted.Errors}, "extract context": {extractedContext.Conditions, extractedContext.Errors},
							"analyze": {analyzed.Conditions, analyzed.Errors}, "analyze context": {analyzedContext.Conditions, analyzedContext.Errors},
						} {
							if len(result.errors) > 0 || len(result.conditions) != 1 {
								t.Fatalf("%s query %q: %+v", name, q, result)
							}
							got := result.conditions[0]
							if got.Value != want || got.CaseInsensitive == cased {
								t.Fatalf("%s changed literal/regex characters: got %+v want value=%q", name, got, want)
							}
						}
					}
				})
			}
		}
	}
}
