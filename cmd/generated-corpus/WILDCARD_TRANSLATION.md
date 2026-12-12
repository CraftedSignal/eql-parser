# Sigma wildcard fixtures

This is an **offline corpus generator**, in its own Go module. The root parser
has no Sigma or Java dependency. Existing committed corpora remain historical
parser fixtures; this change does not regenerate them or certify their runtime
meaning.

The generator pins the released `sigma-parser` version in [go.mod](go.mod),
which is authoritative for the dependency used by local tests and CI. When `WildcardValue` is
present, its literal/star/any tokens are authoritative; the legacy PCRE `Value`
is not copied. Tokens describe whole-value matches. Literal text is escaped for
all Lucene operators, including optional `ALL` operators (`& ~ # @ < >`) and
quotes/backslashes. `any` becomes the following group, with **actual characters**
in place of the names:

```text
(.|LF|CR|NEL|LINE SEPARATOR|PARAGRAPH SEPARATOR)
```

`star` repeats that group with `*`. Lucene dot already matches every codepoint,
but Java's default dot omits its line terminators. The union makes both engines
consume exactly one Unicode character, including newlines and supplementary
characters. No PCRE anchors, inline flags, `\s`, or Java Unicode escape syntax
are inserted. EQL quoting is a separate serialization step. `regex`/`regex~`
preserves the condition's case flag, and Boolean structure/negation is retained.
The supported contract concerns string values and target regex syntax; missing
fields, arrays, field mappings, and non-ASCII case folding remain subject to the
backend. We do not claim backend-independent Unicode case-fold equivalence.
Ordinary equality, positional string, comparison and Boolean translations remain
supported as before.

These source contracts underpin the lowering:

- [Sigma v0.8.0 WildcardOperand](https://github.com/CraftedSignal/sigma-parser/blob/v0.8.0/wildcard_operand.go)
  defines literal tokens and whole-value Unicode wildcard widths.
- [Elastic Match](https://github.com/elastic/elasticsearch/blob/4c2ca9ea6e3ed7d649327d94297960dd3d60b594/x-pack/plugin/eql/src/main/java/org/elasticsearch/xpack/eql/expression/function/scalar/string/Match.java)
  creates an RLike predicate;
  [RLikePattern](https://github.com/elastic/elasticsearch/blob/4c2ca9ea6e3ed7d649327d94297960dd3d60b594/x-pack/plugin/ql/src/main/java/org/elasticsearch/xpack/ql/expression/predicate/regex/RLikePattern.java)
  builds a Lucene automaton with optional operators enabled.
- [Elastic RegexMatch](https://github.com/elastic/elasticsearch/blob/4c2ca9ea6e3ed7d649327d94297960dd3d60b594/x-pack/plugin/ql/src/main/java/org/elasticsearch/xpack/ql/expression/predicate/regex/RegexMatch.java)
  and [RegexProcessor](https://github.com/elastic/elasticsearch/blob/4c2ca9ea6e3ed7d649327d94297960dd3d60b594/x-pack/plugin/ql/src/main/java/org/elasticsearch/xpack/ql/expression/predicate/regex/RegexProcessor.java)
  also expose a Java Pattern path using `matches()` without DOTALL.
- [Lucene 9.12.2 RegExp](https://github.com/apache/lucene/blob/releases/lucene/9.12.2/lucene/core/src/java/org/apache/lucene/util/automaton/RegExp.java)
  specifies escaping, Unicode codepoints, dot and repetition.
  [Java 21 Pattern](https://docs.oracle.com/en/java/javase/21/docs/api/java.base/java/util/regex/Pattern.html)
  specifies the line terminators, character widths and punctuation escapes.

## Explicit exclusions and reporting

The generator returns an empty query and a reason when any condition requires an
unsupported translation; it does not emit a successful `any where true` fallback.
CLI reports count each new exclusion reason deterministically:

- `unsupported_regex_dialect`: authored Sigma regex without wildcard tokens,
  or reverse EQL regex/match translation. Arbitrary PCRE search/flags/anchors
  are not equivalent to a whole-value Lucene automaton (nor vice versa).
- `unsupported_binary_operand`: terminal byte matching is not string matching.
- `requires_processing_pipeline`: unresolved `expand` placeholders.
- `invalid_wildcard_tokens`: unknown token kinds, values on wildcard tokens,
  or invalid UTF-8 literals.

Existing keyword/complex/empty classifications remain. Aggregation translations
still cover only the filter and are reported separately. Canonical set equality
checks parser/serializer structure, **not execution semantics**. The token path
compares raw emitted patterns without typographic or case folding. It is not
proof that an arbitrary query preserves semantics.

## Reproduce

From this directory:

```sh
GOWORK=off go test ./...
```

The hosted `generated-corpus` CI job runs this nested module separately with
`GOWORK=off`, read-only dependencies, race detection and vet. The same
job also verifies the runner-provided Java 21, downloads the pinned Lucene artifact with bounded
retries and a SHA256 check, and runs `TestSigmaWildcardNativeEngines` with both
explicit absolute paths. Native validation is mandatory in that hosted job;
ordinary local Go tests remain opt-in and perform no runtime/artifact downloads.
The protected `test` status aggregates the parallel `Go checks` and
`generated-corpus` jobs, failing if either job fails, is cancelled or is skipped.

The default tests parse real Sigma rules using the released dependency, assert
independent expected tokens and EQL operands, and check fixed truth cases with a
small model of the emitted subset. They cover strict whole-value boundaries,
escaped wildcard literals, Lucene punctuation, Unicode, newlines, case flags,
negation, Boolean grouping and exclusions. Exact public API roundtrips also
cover NBSP, zero-width characters, BOM, NEL and U+2028/U+2029 in native string
literals and generated regexes, in both case modes. YAML escapes are used for
authored line separators so YAML folding is not mistaken for EQL normalization.
Normal tests do not launch Java or
perform oracle downloads.

For the same check against **both real engines** locally, install a trusted local JDK
(21 was tested), download the pinned official Lucene artifact, and verify its
hash. Downloads are explicit setup only:

```sh
curl --fail --location --max-time 30 \
  --output /tmp/lucene-core-9.12.2.jar \
  https://repo.maven.apache.org/maven2/org/apache/lucene/lucene-core/9.12.2/lucene-core-9.12.2.jar
# SHA256: 3a5426c7082a16adfe39a55502eecf4e69547e62d3dcf292c730e228fbaad2fd
shasum -a 256 /tmp/lucene-core-9.12.2.jar
GOWORK=off \
EQL_WILDCARD_JAVA=/absolute/path/to/jdk/bin/java \
EQL_WILDCARD_LUCENE_JAR=/tmp/lucene-core-9.12.2.jar \
go test -run '^TestSigmaWildcardNativeEngines$' -v -count=1
```

The opt-in checks the jar hash and size, fails on missing/empty configuration,
and passes actual generated/reparsed EQL operands to Java and Lucene. It checks
all 1,112,064 Unicode scalar values in a single-character position plus strict
boundaries, repeated characters, punctuation and ASCII case. The subprocess has
a 30-second timeout and 8 KiB diagnostic cap. The interpreter, environment and
local files are trusted inputs; this is not an adversarial execution sandbox.
This test is not an Elasticsearch integration test or a claim about every
Lucene/JDK version, mapping, Unicode case pair, or query-planner path.
