package eql

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestParserSentinelIdentityAcrossAPIs(t *testing.T) {
	apis := map[string]func(string) error{
		"Parse":                  func(s string) error { _, e := Parse(s); return e },
		"ParseContext":           func(s string) error { _, e := ParseContext(context.Background(), s); return e },
		"ParseExpression":        func(s string) error { _, e := ParseExpression(s); return e },
		"ParseExpressionContext": func(s string) error { _, e := ParseExpressionContext(context.Background(), s); return e },
	}
	for name, parse := range apis {
		t.Run(name, func(t *testing.T) {
			for _, input := range []string{"", " \n\t", "// comment", "/* outer /* nested */ done */"} {
				if err := parse(input); !errors.Is(err, ErrEmptyQuery) || err.Error() != ErrEmptyQuery.Error() {
					t.Errorf("empty %q: %v", input, err)
				}
			}
			if err := parse(strings.Repeat("x", MaxInputSize+1)); !errors.Is(err, ErrInputTooLarge) || err.Error() != ErrInputTooLarge.Error() {
				t.Errorf("oversized: %v", err)
			}
			if err := parse("/* unfinished"); err == nil || errors.Is(err, ErrEmptyQuery) || !strings.Contains(err.Error(), "unterminated block comment") {
				t.Errorf("lost lexical diagnostic: %v", err)
			}
			if err := parse(strings.Repeat("a ", MaxTokens+1)); !errors.Is(err, ErrResourceLimit) || !strings.Contains(err.Error(), "(tokens)") {
				t.Errorf("lost token limit identity/detail: %v", err)
			}
		})
	}
}

func TestParserContextErrorPrecedence(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, stop := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer stop()
	for name, parse := range map[string]func(context.Context, string) error{
		"ParseContext":           func(ctx context.Context, s string) error { _, e := ParseContext(ctx, s); return e },
		"ParseExpressionContext": func(ctx context.Context, s string) error { _, e := ParseExpressionContext(ctx, s); return e },
	} {
		t.Run(name, func(t *testing.T) {
			for _, tc := range []struct {
				ctx  context.Context
				want error
			}{{canceled, context.Canceled}, {expired, context.DeadlineExceeded}} {
				for _, input := range []string{"", "/* incomplete", strings.Repeat("x", MaxInputSize+1)} {
					if err := parse(tc.ctx, input); !errors.Is(err, tc.want) {
						t.Errorf("context identity for input length %d: %v", len(input), err)
					}
				}
			}
		})
	}
}
