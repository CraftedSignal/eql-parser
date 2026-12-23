# Preserve healthy EQL sequence siblings during malformed-term recovery

## Intent

Best-effort EQL parsing should retain independently bracketed sequence terms when an earlier term is malformed. The concrete failure is `sequence [any where (] [file where b == 2]`: the result correctly reports incompleteness but recovery consumes the next term and drops its useful condition.

## Goal

Keep both ordered sequence steps in extraction and semantic analysis. Keep the first subquery incomplete with diagnostics and no expression; preserve the second `file` subquery as complete with its `b == 2` condition and numeric RHS `2`. Root completeness remains false and root expression remains withheld.

## Non-goals

Do not make the malformed query complete or backend-valid. Do not change EQL condition truth, sequence execution, event ordering, functions, regex, or temporal semantics. Do not reduce or suppress diagnostics. Preserve existing behavior for valid terms, a single malformed term, and healthy siblings after other recoverable syntax errors.

## Approaches considered

1. **Keep the enclosing sequence delimiter available to sequence recovery.** When parenthesized-expression recovery encounters a boundary owned by the enclosing bracketed event term, report the missing `)` without consuming the term boundary. This lets `parseSequenceStep` finish only the malformed term and parse the next independently bracketed term. This is the recommended approach because it addresses the delimiter ownership conflict at the point where it is introduced.
2. Roll back the entire malformed term and restart parsing at the next `[`. This duplicates token traversal and risks reinterpreting nested brackets or losing diagnostics.
3. Keep the current recovery. This retains root incompleteness but loses an otherwise independent sibling and its condition.

## Constraints

- The malformed sample must remain incomplete at the root and first subquery.
- The next bracketed term must retain its own source scope, category, condition expression, and field/RHS projection.
- Keep finite progress and existing resource-budget safeguards.
- Use public extraction and analysis APIs in the independent expected-result test.

## Builder decisions

Use the existing parser recovery and sequence-step ownership paths; avoid a new recovery framework. Add the expected-result test before changing production code. Keep the fix scoped to delimiter ownership and the relevant completeness/sequence regression evidence.
