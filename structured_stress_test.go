package eql

import (
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"
)

// Normal and short tests both require explicit opt-in; short never reduces an
// opted-in recipe. The fixed default makes local runs reproducible.
func structuredStressSeed(t *testing.T) int64 {
	t.Helper()
	if os.Getenv("EQL_STRESS") != "1" {
		t.Skip("set EQL_STRESS=1 for the retained structured/mutation recipes")
	}
	const defaultSeed int64 = 12022026
	if value := os.Getenv("EQL_STRESS_SEED"); value != "" {
		seed, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			t.Fatalf("invalid signed64 EQL_STRESS_SEED %q: %v", value, err)
		}
		return seed
	}
	return defaultSeed
}

// A per-call recovery boundary keeps the complete original input in failures.
// This helper deliberately has no native input cap: the native caller owns its
// unchanged 100000-byte bound, while structured smoke retains every seed.
func robustQueryError(query string, standalone bool) (failure error) {
	defer func() {
		if value := recover(); value != nil {
			failure = fmt.Errorf("escaping panic: %v", value)
		}
	}()
	start := time.Now()
	parsed := ExtractConditions(query)
	if elapsed := time.Since(start); elapsed > 8*time.Second {
		return fmt.Errorf("extraction took %s", elapsed)
	}
	if parsed == nil {
		return fmt.Errorf("nil result")
	}
	if err := recoveredParserFailure(parsed.Errors); err != nil {
		return err
	}
	semantic := AnalyzeQuery(query)
	if semantic == nil {
		return fmt.Errorf("nil semantic result")
	}
	if err := recoveredParserFailure(semantic.Errors); err != nil {
		return err
	}
	if parsed.Conditions == nil {
		return fmt.Errorf("Conditions slice is nil")
	}
	for i, c := range parsed.Conditions {
		if c.Field == "" || c.Operator == "" {
			return fmt.Errorf("condition %d empty field/operator: %+v", i, c)
		}
		if c.LogicalOp != "" && c.LogicalOp != "AND" && c.LogicalOp != "OR" {
			return fmt.Errorf("condition %d invalid logical op %q", i, c.LogicalOp)
		}
	}
	for _, category := range parsed.EventCategories {
		if category == "" {
			return fmt.Errorf("empty event category recorded")
		}
	}
	if standalone {
		if ast, err := Parse(query); err == nil && ast != nil {
			_ = ast.String()
		}
	}
	return nil
}

func checkRobustQuery(t *testing.T, query, recipe string, standalone bool) {
	t.Helper()
	if err := robustQueryError(query, standalone); err != nil {
		t.Fatalf("%s input_bytes=%d input=%q: %v", recipe, len(query), query, err)
	}
}

// Safe in corpus worker goroutines: report then return from that case. Workers
// drain pending entries after a failure instead of parsing further inputs.
func corpusRecoveryOK(t *testing.T, query string, diagnostics []string) bool {
	t.Helper()
	if err := recoveredParserFailure(diagnostics); err != nil {
		t.Errorf("corpus input_bytes=%d input=%q: %v", len(query), query, err)
		return false
	}
	return true
}

func TestStructuredStressSeedOverride(t *testing.T) {
	t.Setenv("EQL_STRESS", "1")
	for _, tc := range []struct {
		value string
		want  int64
	}{
		{"", 12022026}, {"0", 0}, {"-1", -1}, {"9223372036854775807", 9223372036854775807}, {"-9223372036854775808", -9223372036854775808},
	} {
		t.Setenv("EQL_STRESS_SEED", tc.value)
		if got := structuredStressSeed(t); got != tc.want {
			t.Fatalf("seed %q = %d, want %d", tc.value, got, tc.want)
		}
	}
}
