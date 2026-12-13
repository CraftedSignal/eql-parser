.DEFAULT_GOAL := build

.PHONY: all build test lint fmt clean benchmark coverage fuzz corpus sigma-corpus rules-corpus

all: test

build:
	GOWORK=off go build -mod=readonly ./...
	# Select the existing parser dependency too so multiple-package builds discard output.
	cd cmd/generated-corpus && GOWORK=off go build -mod=readonly ./... github.com/craftedsignal/eql-parser

test:
	go test -v -count=1 -timeout=10m -coverprofile=coverage.out ./...
	go test -short -race -count=1 -timeout=5m ./...

lint:
	golangci-lint run --config=.github/golangci.yml

fmt:
	gofmt -s -w .
	goimports -w -local github.com/craftedsignal/eql-parser .

clean:
	go clean -testcache

benchmark:
	go test -bench=. -benchmem ./...

coverage:
	go test -v -count=1 -timeout=10m -coverprofile=coverage.out ./...
	go tool cover -html=coverage.out -o coverage.html

# Run each fuzz target for a short bounded time.
fuzz:
	go test -run='^$$' -fuzz=FuzzExtractConditions -fuzztime=30s .
	go test -run='^$$' -fuzz=FuzzParse -fuzztime=30s .

# Regenerate the differential + large corpora. The generator is a nested
# module (keeps the parser itself dependency-free), so it runs from its own
# directory. REAL_CORPUS points at scraped real EQL used as generation seeds.
corpus:
	cd cmd/generated-corpus && go run . \
		-count $(if $(COUNT),$(COUNT),500) \
		-large $(if $(LARGE),$(LARGE),500000) \
		-real ../../testdata/real_eql_corpus.jsonl

# Regenerate the Sigma<->EQL round-trip corpus from the raw Sigma rule corpus
# in the sibling sigma-parser module. Requires ../sigma-parser to be present.
sigma-corpus:
	cd cmd/generated-corpus && go run . -sigma-roundtrip

# Build + test the 100k+ Sigma rule corpus (scraped GitHub rules + the
# CraftedSignal library + generated complex rules), running each through
# parse -> Sigma->EQL translate -> round-trip. Emits the committed rule corpus
# and the translated-EQL corpus. Requires ../sigma-parser (and, for real rules,
# a scraped testdata/generated/sigma_rules_real.jsonl and ../library).
rules-corpus:
	cd cmd/generated-corpus && go run . -rules -rules-target $(if $(RULES),$(RULES),100000)
