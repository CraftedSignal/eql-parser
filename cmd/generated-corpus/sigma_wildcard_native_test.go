package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sigma "github.com/craftedsignal/sigma-parser"

	eql "github.com/craftedsignal/eql-parser"
)

// Opt-in only: neither ordinary module tests nor root tests download or launch
// Java. Both explicit paths are trusted local inputs, not a security sandbox.
func TestSigmaWildcardNativeEngines(t *testing.T) {
	java, jok := os.LookupEnv("EQL_WILDCARD_JAVA")
	jar, lok := os.LookupEnv("EQL_WILDCARD_LUCENE_JAR")
	if !jok && !lok {
		t.Skip("optional Java/Lucene validation; see WILDCARD_TRANSLATION.md")
	}
	if !jok || !lok || java == "" || jar == "" {
		t.Fatal("set both EQL_WILDCARD_JAVA and EQL_WILDCARD_LUCENE_JAR to explicit paths")
	}
	if !filepath.IsAbs(java) || !filepath.IsAbs(jar) {
		t.Fatal("native oracle paths must be absolute")
	}
	info, err := os.Stat(jar)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 5<<20 {
		t.Fatal("Lucene jar must be a regular file within the pinned artifact size bound")
	}
	data, err := os.ReadFile(jar)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != "3a5426c7082a16adfe39a55502eecf4e69547e62d3dcf292c730e228fbaad2fd" {
		t.Fatal("expected official lucene-core-9.12.2.jar SHA256")
	}
	operand := func(value string) string {
		sig := sigma.ExtractConditions(sigmaRuleText("  sel:\n    Payload|cased: '" + value + "'\n  condition: sel\n"))
		query, class := SigmaToEQL(sig)
		res := eql.ExtractConditions(query)
		if len(sig.Errors) > 0 || class != transField || len(res.Errors) > 0 || len(res.Conditions) != 1 {
			t.Fatalf("native operand %q: Sigma=%+v EQL=%+v", value, sig, res)
		}
		return res.Conditions[0].Value
	}
	literal := `.?+*|{}[]()"\#@&<>~^$-`
	literalPattern := operand(strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`).Replace(literal))
	args := []string{"--class-path", jar, "testdata/WildcardNativeCheck.java"}
	for _, value := range []string{operand("a?b"), operand("a*b?"), literalPattern, literal} {
		args = append(args, base64.StdEncoding.EncodeToString([]byte(value)))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, java, args...)
	cmd.WaitDelay = 2 * time.Second
	output := &nativeOracleOutput{}
	cmd.Stdout = output
	cmd.Stderr = output
	if err := cmd.Run(); err != nil {
		t.Fatalf("native engines: %v: %s", err, output.Bytes())
	}
	if !bytes.Contains(output.Bytes(), []byte("PASS 1112064 Unicode scalar values")) {
		t.Fatalf("unexpected output: %s", output.Bytes())
	}
	t.Log(output.String())
}

// Keep compiler/runtime diagnostics bounded even for a broken local setup.
type nativeOracleOutput struct{ bytes.Buffer }

func (w *nativeOracleOutput) Write(p []byte) (int, error) {
	n := len(p)
	if w.Len() < 8192 {
		keep := 8192 - w.Len()
		if len(p) > keep {
			p = p[:keep]
		}
		_, _ = w.Buffer.Write(p)
	}
	return n, nil
}
