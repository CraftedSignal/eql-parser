# EQL malformed sequence sibling recovery plan

> **For agentic workers:** Follow the parser workspace and EQL repository `AGENTS.md`. Work test-first: add the independent public-API expectation and confirm it fails before changing parser code.

**Goal:** Preserve a healthy independently bracketed sequence term when a preceding term has a malformed parenthesized predicate.

**Spec:** [EQL sequence syntax](https://www.elastic.co/docs/reference/query-languages/eql/eql-syntax#eql-sequences) defines independently bracketed sequence terms. This change only improves best-effort recovery of malformed input.

## Ownership

- Implementer owns `expression_incomplete_test.go` and the minimal parser source change in `parser.go`.
- Root owns README and `.github/parser-contract.json` evidence updates and integration.
- No backend execution claim.

## Independent expected result

For `sequence [any where (] [file where b == 2]`, all four extraction/analysis public APIs retain two ordered sequence steps. The first is incomplete, has errors, and has no expression. The second is complete, has no errors, category `file`, and retains exactly the positive equality condition `b == 2` with its numeric RHS and expression. The root is incomplete, has errors, and has no expression. The result does not contain `sequence requires at least two events`.

## Global constraints

- Malformed source remains incomplete; healthy sibling source retains its independent output.
- Do not suppress or downgrade existing diagnostics to make completeness pass.
- Preserve sequence term order, condition stage and ownership, and current resource bounds.
- Do not claim query acceptance, event matching, execution, ordering, temporal, function, or regex semantics.

## Task 1: Preserve the sibling through recovery

**Files:** `parser.go`, `expression_incomplete_test.go`.

1. Add a repository test with an independently authored expected result across extraction, extraction-context, analysis, and analysis-context APIs. Confirm it fails on the current parser because only one sequence step survives.
2. Locate the recovery boundary that consumes the sibling's closing bracket. Change delimiter ownership so malformed-parenthesis recovery stops before consuming the next sequence-step opener, while preserving diagnostics and finite progress.
3. Run focused completeness/recovery/sequence tests. At the first compiling integration checkpoint, run the full root Go suite because the change affects shared parser recovery.
4. Self-review and report the exact RED and GREEN results, including the first term's error/incomplete state and the second term's retained condition.

Root owns README and `.github/parser-contract.json` evidence updates and integration. After source/test freeze, root refreshes evidence hashes, runs configured lint and final relevant suite, freezes for independent review, then completes CI, commit, push, and merge.
