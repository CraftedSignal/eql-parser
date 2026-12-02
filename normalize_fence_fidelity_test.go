package eql

import (
	"context"
	"strings"
	"testing"
)

func TestFencedRawStringPreservesLineEndings(t *testing.T) {
	for _, ending := range []string{"\r\n", "\r", "\n"} {
		query := "process where message == \"\"\"first" + ending + "second\"\"\""
		fenced := "```eql" + ending + query + ending + "```"
		if got := NormalizeQuery(fenced); got != query {
			t.Errorf("NormalizeQuery changed raw bytes: got %q want %q", got, query)
		}
		for _, result := range []*ParseResult{ExtractConditions(fenced), ExtractConditionsContext(context.Background(), fenced)} {
			requireNoErrors(t, result)
			if len(result.Conditions) != 1 || result.Conditions[0].Value != "first"+ending+"second" {
				t.Errorf("raw value changed: %+v", result.Conditions)
			}
		}
	}
}

func TestFenceRemovalPreservesInteriorSource(t *testing.T) {
	query := "process where message == \"\"\"a\r\nb\rc\nd\"\"\""
	for _, wrapper := range []struct{ prefix, suffix string }{
		{"```eql\r\n", "\r\n```"},
		{"\u200b\r\n ```eql\r", "\n ``` \r\n\u200b"},
		{"```eql\n", ""},
	} {
		if got := NormalizeQuery(wrapper.prefix + query + wrapper.suffix); got != query {
			t.Errorf("got %q want %q", got, query)
		}
	}
	if got := NormalizeQuery(query); got != query {
		t.Fatalf("unfenced source changed: %q", got)
	}
}

func TestFenceScanConstantStorageAndCancellation(t *testing.T) {
	for _, query := range []string{
		strings.Repeat("\n", 900000),
		"```eql\nprocess where true" + strings.Repeat("\n", 900000) + "```",
		"process where true" + strings.Repeat("\n", 900000),
	} {
		if allocations := testing.AllocsPerRun(2, func() { stripCodeFences(query, nil) }); allocations > 8 {
			t.Fatalf("fence scan allocated per-line storage: %.0f allocations", allocations)
		}
	}
	for _, query := range []string{
		strings.Repeat("\n", 900000),
		"```eql\nprocess where true" + strings.Repeat("\n", 900000) + "```",
		strings.Repeat("x", 900000),
		"```eql\n" + strings.Repeat("x", 900000),
	} {
		func() {
			ctx := &checkpointContext{Context: context.Background(), remaining: 3}
			defer func() {
				if _, ok := recover().(parseAbort); !ok {
					t.Error("scan did not cooperatively cancel")
				}
				if ctx.remaining != 0 {
					t.Errorf("scan continued after cancellation: %d", ctx.remaining)
				}
			}()
			stripCodeFences(query, newParseBudget(ctx))
		}()
	}
}
