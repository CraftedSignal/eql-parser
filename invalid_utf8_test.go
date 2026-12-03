package eql

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestPublicEQLAPIsRejectInvalidUTF8(t *testing.T) {
	for _, query := range []string{
		"process where process.name == \"x\xffy\"", // quoted scalar
		"process where process.name == foo\xffbar", // bare scalar
		"process where process.\xffname == \"x\"",  // identifier
	} {
		t.Run(query, func(t *testing.T) {
			parsed, err := Parse(query)
			if !errors.Is(err, ErrInvalidUTF8) || parsed == nil || parsed.Body != nil || len(parsed.Pipes) != 0 {
				t.Fatalf("Parse = (%#v, %v), want empty query and UTF-8 error", parsed, err)
			}
			parsedContext, err := ParseContext(context.Background(), query)
			if !errors.Is(err, ErrInvalidUTF8) || parsedContext == nil || parsedContext.Body != nil || len(parsedContext.Pipes) != 0 {
				t.Fatalf("ParseContext = (%#v, %v), want empty query and UTF-8 error", parsedContext, err)
			}

			result := ExtractConditions(query)
			if len(result.Errors) == 0 || !result.ExpressionIncomplete || result.Expression != nil || len(result.Conditions) != 0 {
				t.Fatalf("ExtractConditions published malformed UTF-8: %#v", result)
			}
			resultContext := ExtractConditionsContext(context.Background(), query)
			if len(resultContext.Errors) == 0 || !resultContext.ExpressionIncomplete || resultContext.Expression != nil || len(resultContext.Conditions) != 0 {
				t.Fatalf("ExtractConditionsContext published malformed UTF-8: %#v", resultContext)
			}

			semantic := AnalyzeQuery(query)
			if len(semantic.Errors) == 0 || !semantic.ExpressionIncomplete || semantic.Expression != nil || len(semantic.Conditions) != 0 {
				t.Fatalf("AnalyzeQuery published malformed UTF-8: %#v", semantic)
			}
			semanticContext := AnalyzeQueryContext(context.Background(), query)
			if len(semanticContext.Errors) == 0 || !semanticContext.ExpressionIncomplete || semanticContext.Expression != nil || len(semanticContext.Conditions) != 0 {
				t.Fatalf("AnalyzeQueryContext published malformed UTF-8: %#v", semanticContext)
			}
		})
	}

	for _, expression := range []string{
		"process.name == \"x\xffy\"", // quoted scalar
		"process.name == foo\xffbar", // bare scalar
		"process.\xffname == \"x\"",  // identifier
	} {
		t.Run("expression/"+expression, func(t *testing.T) {
			parsed, err := ParseExpression(expression)
			if !errors.Is(err, ErrInvalidUTF8) || parsed != nil {
				t.Fatalf("ParseExpression = (%#v, %v), want nil and UTF-8 error", parsed, err)
			}
			parsedContext, err := ParseExpressionContext(context.Background(), expression)
			if !errors.Is(err, ErrInvalidUTF8) || parsedContext != nil {
				t.Fatalf("ParseExpressionContext = (%#v, %v), want nil and UTF-8 error", parsedContext, err)
			}
		})
	}
}

func TestEQLUTF8PreflightPreservesCancellationAndSizePrecedence(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ParseContext(ctx, "process where process.name == \"\xff\""); err == nil || !strings.Contains(err.Error(), "context canceled") {
		t.Fatalf("ParseContext error = %v, want cancellation precedence", err)
	}
	if _, err := ParseExpressionContext(ctx, "process.name == \"\xff\""); err == nil || !strings.Contains(err.Error(), "context canceled") {
		t.Fatalf("ParseExpressionContext error = %v, want cancellation precedence", err)
	}
	result := ExtractConditionsContext(ctx, "process where process.name == \"\xff\"")
	if len(result.Errors) == 0 || len(result.Conditions) != 0 || !strings.Contains(result.Errors[0], "context canceled") {
		t.Fatalf("ExtractConditionsContext did not preserve cancellation precedence: %#v", result)
	}
	semantic := AnalyzeQueryContext(ctx, "process where process.name == \"\xff\"")
	if len(semantic.Errors) == 0 || semantic.Expression != nil || len(semantic.Conditions) != 0 || !strings.Contains(semantic.Errors[0], "context canceled") {
		t.Fatalf("AnalyzeQueryContext did not preserve cancellation precedence: %#v", semantic)
	}

	tooLarge := strings.Repeat("x", MaxInputSize+1) + "\xff"
	if _, err := Parse(tooLarge); err == nil || !strings.Contains(err.Error(), ErrInputTooLarge.Error()) {
		t.Fatalf("Parse error = %v, want size limit precedence", err)
	}
	if _, err := ParseExpression(tooLarge); err == nil || !strings.Contains(err.Error(), ErrInputTooLarge.Error()) {
		t.Fatalf("ParseExpression error = %v, want size limit precedence", err)
	}
	largeResult := ExtractConditions(tooLarge)
	if len(largeResult.Errors) == 0 || len(largeResult.Conditions) != 0 || !strings.Contains(largeResult.Errors[0], ErrInputTooLarge.Error()) {
		t.Fatalf("ExtractConditions did not preserve size precedence: %#v", largeResult)
	}
}

func TestEQLValidUPlusFFFDAndNormalizationRemainUnchanged(t *testing.T) {
	query := "process where process.name == \"�\""
	if normalized := NormalizeQuery(query); normalized != query {
		t.Fatalf("NormalizeQuery changed valid U+FFFD: in=%q out=%q", query, normalized)
	}
	semantic := AnalyzeQuery(query)
	if semantic == nil || len(semantic.Errors) != 0 || semantic.Expression == nil || len(semantic.Conditions) != 1 || semantic.Conditions[0].Value != "�" {
		t.Fatalf("valid U+FFFD literal changed: %#v", semantic)
	}

	malformed := "process where process.name == \"x\xffy\""
	normalized := NormalizeQuery(malformed)
	if normalized != malformed || utf8.ValidString(normalized) {
		t.Fatalf("NormalizeQuery changed or laundered invalid bytes: in=%q out=%q", malformed, normalized)
	}
}
