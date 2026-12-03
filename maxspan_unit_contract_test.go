package eql

import "testing"

func TestParseMaxspanModernAndLegacyUnits(t *testing.T) {
	cases := []struct {
		unit string
		ms   int64
	}{
		{"ms", 5},
		{"s", 5_000},
		{"m", 300_000},
		{"h", 18_000_000},
		{"d", 432_000_000},
		// Endgame eql 0.8's parser accepts case-sensitive prefixes of these
		// unit names, including the historical sec/secs aliases and hr.
		{"sec", 5_000},
		{"secs", 5_000},
		{"secon", 5_000},
		{"mi", 300_000},
		{"min", 300_000},
		{"hrs", 18_000_000},
		{"hou", 18_000_000},
		{"days", 432_000_000},
	}
	for _, tc := range cases {
		t.Run(tc.unit, func(t *testing.T) {
			query := "sequence with maxspan=5" + tc.unit + " [a where true] [b where true]"
			parsed, err := Parse(query)
			if err != nil {
				t.Fatalf("Parse rejected supported maxspan unit %q: %v", tc.unit, err)
			}
			roundTripped, err := Parse(parsed.String())
			if err != nil {
				t.Fatalf("round-trip maxspan unit %q: query=%q, err=%v", tc.unit, parsed.String(), err)
			}
			roundTrippedSequence, ok := roundTripped.Body.(*Sequence)
			if !ok || roundTrippedSequence.MaxSpan != "5"+tc.unit {
				t.Fatalf("round-trip maxspan unit %q lost its value: %#v", tc.unit, roundTripped.Body)
			}
			result := ExtractConditions(query)
			if len(result.Errors) != 0 || result.Sequence == nil {
				t.Fatalf("ExtractConditions rejected supported maxspan unit %q: %+v", tc.unit, result)
			}
			if result.Sequence.MaxSpan != "5"+tc.unit || result.Sequence.MaxSpanMS != tc.ms {
				t.Errorf("sequence maxspan = %q, %d ms; want %q, %d ms", result.Sequence.MaxSpan, result.Sequence.MaxSpanMS, "5"+tc.unit, tc.ms)
			}
			semantic := AnalyzeQuery(query)
			if len(semantic.Errors) != 0 || semantic.Sequence == nil || semantic.Sequence.MaxSpan != "5"+tc.unit || semantic.Sequence.MaxSpanMS != tc.ms {
				t.Errorf("AnalyzeQuery maxspan = %+v; want %q, %d ms", semantic.Sequence, "5"+tc.unit, tc.ms)
			}
			if got, ok := MaxSpanDuration("5" + tc.unit); !ok || got != tc.ms {
				t.Errorf("MaxSpanDuration(%q) = %d, %v; want %d, true", "5"+tc.unit, got, ok, tc.ms)
			}
		})
	}
}

func TestParseMaxspanRejectsUnitsOutsideModernAndLegacySyntax(t *testing.T) {
	for _, unit := range []string{"micros", "nanos", "MS", "S", "SeCs", "Hr", "minutez", "secondly"} {
		t.Run(unit, func(t *testing.T) {
			query := "sequence with maxspan=5" + unit + " [a where true] [b where true]"
			if _, err := Parse(query); err == nil {
				t.Errorf("Parse accepted unsupported maxspan unit %q", unit)
			}
			result := ExtractConditions(query)
			if len(result.Errors) == 0 {
				t.Errorf("ExtractConditions accepted unsupported maxspan unit %q", unit)
			}
		})
	}
}

func TestParseMaxspanKeywordsRemainCaseInsensitive(t *testing.T) {
	if _, err := Parse(`SEQUENCE WITH MAXSPAN=5sec [a where true] [b where true]`); err != nil {
		t.Fatalf("Parse rejected case-insensitive maxspan keywords with a lowercase unit: %v", err)
	}
}
