# ADR 0014: a lesson is recalled only after a confirmed experiment

- **Status:** decided by the owner on 2026-12-22 (rule R3), waiting for review of the code
- **Issue:** #21

## Context

Until now the Trader saw a lesson when its counters passed rule R0: at least 10
pieces of evidence and a 5th percentile above 0.5. In experiment 001 that rule
promoted 33% of the lessons in pure noise.

## Decision

1. R0 no longer decides what is recalled. A lesson is recalled only when its
   latest verdict is `confirmed`.
2. A verdict comes only from the Stage D result file of a plan that is listed in
   `docs/lab/HASHES.md`. No command accepts a typed verdict.
3. One plan gives one result. The same file can be imported again without
   effect; a different file for the same plan is refused.
4. `tetik lessons revoke` hides a lesson again. Verdicts are append-only.
5. The counters `support` and `contradict` stay for information. They are not in
   the Trader's prompt or in the `recall_lessons` answer, not even for ordering.
6. A recalled lesson is for the paper session only. Demo needs its own approval.

## What stays compatible

- The shared ledger schema stays at 0005. `go_lesson_verdict` is a Go-only table
  that the first import creates.
- `learning.Confidence` is unchanged, because the lab uses it as R0.
- `tetik lessons` prints the old status as `legacy_status`.

## Consequences

- Until a Stage D result exists, the Trader gets no lessons.
- The recall text is part of the first message of a paper session. A revocation
  therefore reaches that text at the next start of the session. The
  `recall_lessons` tool sees it at once. Restart the paper session after a revoke.
- The import trusts the file on the owner's disk. It checks the plan hash and
  that the numbers allow the verdict, but the file is not signed.
