package eql

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

type compatibilityManifest struct {
	SchemaVersion int                 `json:"schema_version"`
	Language      string              `json:"language"`
	SourceFiles   map[string]string   `json:"source_files"`
	Cases         []compatibilityCase `json:"cases"`
}
type compatibilityCase struct {
	CaseID         string   `json:"case_id"`
	DisplayName    string   `json:"display_name"`
	InputSHA       string   `json:"input_sha256"`
	Classification string   `json:"classification"`
	Provenance     string   `json:"provenance"`
	APIs           []string `json:"apis"`
}
type compatibilityRow struct {
	CaseID               string   `json:"case_id"`
	API                  string   `json:"api"`
	InputSHA             string   `json:"input_sha256"`
	Revision             string   `json:"parser_revision"`
	Errors               []string `json:"errors"`
	ExpressionIncomplete bool     `json:"expression_incomplete"`
	ExpressionPresent    bool     `json:"expression_present"`
	ConditionCount       int      `json:"condition_count"`
	InternalFailure      bool     `json:"internal_failure"`
	Consumption          string   `json:"consumption"`
	Correctness          string   `json:"correctness"`
	ExpectationID        *string  `json:"expectation_id"`
	EvidenceRefs         []string `json:"evidence_refs"`
	RawResult            any      `json:"raw_result"`
}

func compatibilityDigest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
func compatibilityLoad() (compatibilityManifest, []realCorpusEntry, error) {
	var m compatibilityManifest
	b, err := os.ReadFile(".github/real-query-corpus.json")
	if err != nil {
		return m, nil, err
	}
	if err = json.Unmarshal(b, &m); err != nil {
		return m, nil, err
	}
	b, err = os.ReadFile(realCorpusPath)
	if err != nil {
		return m, nil, err
	}
	if strings.HasPrefix(string(b), "version https://git-lfs.github.com/spec/") {
		return m, nil, fmt.Errorf("corpus is an LFS pointer")
	}
	if m.SchemaVersion != 1 || m.Language != "eql" || len(m.SourceFiles) != 1 || m.SourceFiles[realCorpusPath] != compatibilityDigest(b) {
		return m, nil, fmt.Errorf("source inventory mismatch")
	}
	var entries []realCorpusEntry
	sc := bufio.NewScanner(strings.NewReader(string(b)))
	sc.Buffer(make([]byte, 0, 65536), 16*1024*1024)
	for sc.Scan() {
		var e realCorpusEntry
		if err = json.Unmarshal(sc.Bytes(), &e); err != nil || e.Query == "" || e.Name == "" || e.Source == "" {
			return m, nil, fmt.Errorf("malformed corpus row %d: %v", len(entries), err)
		}
		entries = append(entries, e)
	}
	if err = sc.Err(); err != nil {
		return m, nil, err
	}
	if err = compatibilityValidate(m, entries); err != nil {
		return m, nil, err
	}
	return m, entries, nil
}
func compatibilityValidate(m compatibilityManifest, entries []realCorpusEntry) error {
	if len(entries) != 1209 || len(m.Cases) != len(entries) {
		return fmt.Errorf("corpus count mismatch")
	}
	for i, e := range entries {
		c := m.Cases[i]
		if c.CaseID != fmt.Sprintf("%s:%d", realCorpusPath, i) || c.DisplayName != e.Name || c.InputSHA != compatibilityDigest([]byte(e.Query)) || c.Classification != "query" || c.Provenance != "unresolved" || !reflect.DeepEqual(c.APIs, []string{"Parse", "ExtractConditions", "AnalyzeQuery"}) {
			return fmt.Errorf("case %d mismatch", i)
		}
	}
	return nil
}
func compatibilityRun(i int, query, api, revision, consumption string) (row compatibilityRow) {
	row = compatibilityRow{CaseID: fmt.Sprintf("%s:%d", realCorpusPath, i), API: api, InputSHA: compatibilityDigest([]byte(query)), Revision: revision, Errors: []string{}, Consumption: consumption, Correctness: "unverified", EvidenceRefs: []string{"parser.go:Parse", "real_corpus_test.go:TestRealCorpus"}, RawResult: map[string]any{"error": "no result"}}
	defer func() {
		if r := recover(); r != nil {
			row.InternalFailure = true
			row.Errors = append(row.Errors, fmt.Sprint(r))
			row.RawResult = map[string]any{"panic": fmt.Sprint(r)}
		}
	}()
	switch api {
	case "Parse":
		q, err := Parse(query)
		row.RawResult = map[string]any{"ast": q, "error": nil}
		if err != nil {
			row.Errors = append(row.Errors, err.Error())
			row.RawResult = map[string]any{"ast": q, "error": err.Error()}
			row.Consumption = "failed"
		} else {
			row.Consumption = "verified"
		}
		if q == nil {
			row.InternalFailure = true
		}
	case "ExtractConditions":
		r := ExtractConditions(query)
		if r == nil {
			row.InternalFailure = true
			return
		}
		row.RawResult = r
		row.Errors = append(row.Errors, r.Errors...)
		row.ExpressionIncomplete = r.ExpressionIncomplete
		row.ExpressionPresent = r.Expression != nil
		row.ConditionCount = len(r.Conditions)
	case "AnalyzeQuery":
		r := AnalyzeQuery(query)
		if r == nil {
			row.InternalFailure = true
			return
		}
		row.RawResult = r
		row.Errors = append(row.Errors, r.Errors...)
		row.ExpressionIncomplete = r.ExpressionIncomplete
		row.ExpressionPresent = r.Expression != nil
		row.ConditionCount = len(r.Conditions)
	default:
		row.InternalFailure = true
	}
	if recoveredParserFailure(row.Errors) != nil {
		row.InternalFailure = true
	}
	return
}
func compatibilityResults(entries []realCorpusEntry, revision string) []compatibilityRow {
	rows := make([]compatibilityRow, 0, len(entries)*3)
	for i, e := range entries {
		p := compatibilityRun(i, e.Query, "Parse", revision, "unverified")
		rows = append(rows, p)
		for _, api := range []string{"ExtractConditions", "AnalyzeQuery"} {
			rows = append(rows, compatibilityRun(i, e.Query, api, revision, p.Consumption))
		}
	}
	return rows
}
func TestCompatibilityInventoryFaults(t *testing.T) {
	m, entries, err := compatibilityLoad()
	if err != nil {
		t.Fatal(err)
	}
	if err = compatibilityValidate(m, entries[:len(entries)-1]); err == nil {
		t.Fatal("missing row accepted")
	}
	changed := append([]realCorpusEntry(nil), entries...)
	changed[0].Query += " "
	if compatibilityValidate(m, changed) == nil {
		t.Fatal("changed input accepted")
	}
	m.Cases[1] = m.Cases[0]
	if compatibilityValidate(m, entries) == nil {
		t.Fatal("duplicate row accepted")
	}
}
func TestCompatibilityContinuesAfterDiagnostic(t *testing.T) {
	rows := compatibilityResults([]realCorpusEntry{{Query: "process where ("}, {Query: "process where true"}}, strings.Repeat("a", 40))
	if len(rows) != 6 || len(rows[0].Errors) == 0 || rows[3].CaseID != realCorpusPath+":1" || len(rows[3].Errors) != 0 {
		t.Fatalf("rows: %+v", rows)
	}
}
func TestCompatibilityReport(t *testing.T) {
	_, entries, err := compatibilityLoad()
	if err != nil {
		t.Fatal(err)
	}
	path := os.Getenv("EQL_COMPATIBILITY_RESULTS")
	if path == "" {
		return
	}
	rev, err := exec.Command("git", "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	revision := strings.TrimSpace(string(rev))
	if len(revision) != 40 {
		t.Fatal("invalid revision")
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	enc := json.NewEncoder(f)
	for _, row := range compatibilityResults(entries, revision) {
		if err = enc.Encode(row); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
}
