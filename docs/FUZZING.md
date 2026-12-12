# Fuzzing

The independent `Scheduled fuzzing` workflow runs nightly at 03:27 UTC or
via **Actions → Scheduled fuzzing → Run workflow**. Each root target gets its own
60-second mutation run with two workers and a three-minute test timeout. Matrix
jobs run at most two at a time; each job has a ten-minute limit. Existing PR and
release checks are unchanged.

Targets: `FuzzExtractConditions`, `FuzzParse`.

`FuzzExtractConditions` calls both `ExtractConditions` and `AnalyzeQuery` on
its bounded string inputs. This reaches semantic expression and correlation-term
conversion as well as extraction; shared seeds include a filter after `head`.
Both results must be nonnil, and each diagnostic list is checked for the reserved
`parser panic: ` item prefix produced by extraction recovery. Ordinary syntax,
resource-limit and cancellation diagnostics remain valid outcomes. Unexpected
panics exposed by semantic conversion fail native Go fuzzing automatically;
production recovery behavior is unchanged. The internal semantic panic control
uses a context that panics at budget checks and does not isolate late conversion.

`FuzzParse` retains its AST rendering and clean-parse idempotence checks. These
path and robustness checks do not establish Boolean meaning or backend execution
equivalence; independent bounded semantic oracles provide their separate evidence.

Go 1.26.12 includes the fix for the fuzz coordinator race that could report a
false `context deadline exceeded` when `-fuzztime` expires
([Go issue #75804](https://github.com/golang/go/issues/75804)).

Use the workflow's Go 1.26.12 toolchain. List targets and reproduce a run locally:

```sh
export GOTOOLCHAIN=go1.26.12 GOWORK=off GOFLAGS=-mod=readonly
# Keep local build/module caches writable and isolated.
export GOCACHE="$(mktemp -d)" GOMODCACHE="$(mktemp -d)"
go test . -run='^$' -list='^Fuzz' -timeout=3m
target=FuzzExtractConditions # choose one target listed above
go test . -run='^$' -fuzz="^${target}$" -fuzztime=60s -parallel=2 -timeout=3m
```

A crash fails CI; no bot commits or pushes inputs. Download that target's
`fuzz-<target>-<run>-<attempt>` artifact, retained for seven days, and extract it
to a temporary directory. It contains `testdata/fuzz/<target>/` failing/seed
inputs (when present) and `cache/<target>/` useful mutation inputs. From the
repository root, copy these into Go's seed corpus and replay without mutation:

```sh
artifact=/absolute/path/to/extracted-artifact
target=FuzzExtractConditions # use the artifact's target
mkdir -p "testdata/fuzz/$target"
# Copy whichever directories exist in this artifact.
if [ -d "$artifact/testdata/fuzz/$target" ]; then
  cp -R "$artifact/testdata/fuzz/$target/." "testdata/fuzz/$target/"
fi
if [ -d "$artifact/cache/$target" ]; then
  cp -R "$artifact/cache/$target/." "testdata/fuzz/$target/"
fi
go test . -run="^${target}$" -count=1 -timeout=3m
# Replay only one minimized failure (hash is the input's filename):
go test . -run="^${target}/<hash>$" -count=1 -timeout=3m
```

Keep failing inputs for diagnosis; do not delete seeds to make the check pass.
The workflow restores and saves only the mutation corpus, scoped by repository,
OS, Go version and target. Unique run keys with a stable restore prefix retain
coverage between runs. Before saving, recent cache entries are capped at 4,096
files / 32 MiB per target; failing/checked-in inputs are never pruned. GitHub
expires caches after seven days without access and applies repository storage
limits. Artifacts retain the bounded cache independently, including on failure.

## Contract evidence and failure triage

The protected Go check first validates `.github/parser-contract.json` against
its source hashes and named tests using the immutable-pinned
[parser-testkit](https://github.com/CraftedSignal/parser-testkit). The manifest
separates semantic, structural, syntax and robustness evidence and records each
bounded claim's remaining limits. This anchor check does not execute queries;
the existing Go and reference suites remain responsible for their assertions.

Each fuzz artifact also contains the raw `fuzz.log` and `report.json`: target,
actual Go version, source revision, workflow URL, exit status, corpus counts and
verified native Go reproducer paths with replay commands. Counterexample
fingerprints depend on target and input bytes, so the same input groups across
runs. A failure without a verified reproducer stays an explicit unclassified
failure; a timeout alone is not evidence of a parser bug. Every failing mutation
still fails its job.

Download and extract reports before model-led investigation. From a checkout of
the pinned testkit, group multiple reports without running their content:

```sh
python3 scripts/fuzz_report.py summarize /path/to/first/report.json /path/to/second/report.json
```

Start one scoped fix from a unique reproducer or a documented contract gap.
Reuse existing evidence before adding a new corpus or oracle. Exhaust a finite
query domain deterministically when practical; reserve mutation for broader
input domains. Preserve original failures and exact toolchain details.


## Deterministic recipes and replayable structured stress

Ordinary and short tests both run `TestStructuredRecipeSmoke`. Its named source
retention map covers all 94 original base seeds, the eight leaf alternatives,
optional fields and literal pools, numeric endpoints, category choices,
Boolean/grouping and depth boundaries, correlation shapes, pipe families and
all eight mutation families at deliberate byte sites. It checks extraction,
analysis, and standalone Parse/String robustness. It is not a random sample,
a backend semantic oracle, exhaustive EQL enumeration, or a claim of equal
random failure discovery. Independent truth tables, the 128-model Boolean
oracle, 3000 raw-literal checks and corpus/reference gates remain separate.

The retained generators and RNG expressions are unchanged. `TestParserStress`
runs 100000 structured queries. `TestMutationStress` runs 2000 mutations of
each of 25 fuzz seeds, 25 round-trip seeds and 44 real-world seeds: 188000
iterations. Both tests skip unless `EQL_STRESS=1`, including in normal mode.
Opting in with `-short` still runs their full original counts. The local default
seed is 12022026; `EQL_STRESS_SEED` accepts a signed decimal int64 override.
Both tests initialize their own RNG from that same seed. Reproduce with:

```sh
GOWORK=off EQL_STRESS=1 EQL_STRESS_SEED=12022026 \
  go test . -json -run '^(TestParserStress|TestMutationStress)$' -count=1 -timeout=10m
```

The existing scheduled/manual fuzz workflow adds an independent
`structured-stress` job, using the workflow run ID as its seed. It uploads
`structured-stress-<run>-<attempt>` for seven days, including the exact command,
revision, actual Go version, exit code, recipe counts, metadata and raw JSON
output, on success or failure. Each failing input retains its full escaped
original bytes, family, index, seed and mutation base/index. This output is a
structured replay record, not a native Go fuzz corpus file. Check out the recorded
revision and run `command.txt` with the recorded toolchain to replay.

The shared test-only checker rejects the reserved `parser panic: ` error channel
in extraction and analysis, and reports escaping panics immediately. Corpus
robustness wrappers reject that same channel before aggregate parse statistics;
ordinary syntax, cancellation and limit diagnostics remain allowed. Existing
native bounds (including empty input), the extraction eight-second check and
both native targets remain unchanged. `make fuzz` excludes ordinary tests from
its mutation prelude, matching the existing native CI commands. No EQL runtime
savings have been measured by this source restructuring.
