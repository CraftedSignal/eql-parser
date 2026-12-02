package eql

import (
	"math/rand"
	"strings"
	"testing"
)

// Every parser-accepted raw literal must survive normalization unchanged,
// regardless of its backslash and quote layout.
func TestNormalizeGeneratedRawLiteralFidelity(t *testing.T) {
	random := rand.New(rand.NewSource(42))
	alphabet := []string{"a", "\\", "\"", "'", "–", "\\n"}
	accepted := 0
	for i := 0; i < 3000; i++ {
		quote := `"`
		if i%2 == 0 {
			quote = `'`
		}
		var content strings.Builder
		for n := random.Intn(20); n > 0; n-- {
			content.WriteString(alphabet[random.Intn(len(alphabet))])
		}
		query := "process where field == ?" + quote + content.String() + quote
		if _, err := Parse(query); err != nil {
			continue
		}
		accepted++
		if got := NormalizeQuery(query); got != query {
			t.Fatalf("normalization changed valid query %q to %q", query, got)
		}
	}
	if accepted < 100 {
		t.Fatalf("only %d valid generated raw literals", accepted)
	}
}
