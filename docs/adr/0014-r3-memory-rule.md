# ADR 0014: a lesson is recalled only after a confirmed experiment

- **Status:** decided by the owner on 2026-12-22 (rule R3) and 2026-12-23 (paper, option A)
- **Issue:** #21

## Context

Until now the Trader saw a lesson when its counters passed rule R0: at least 10
pieces of evidence and a 5th percentile above 0.5. In experiment 001 that rule
promoted 33% of the lessons in pure noise.

## Decision

1. R0 no longer decides what is recalled. A lesson is recalled only when its
   latest verdict is `confirmed`.
2. A verdict comes only from the Stage D result file of plan 004, whose hash is
   read from `docs/lab/HASHES.md`. Plans 000 to 003 have no holdout. No command
   accepts a typed verdict. A later plan with a holdout needs a code change.
3. The import accepts only the setups and conditions of the plan, and it repeats
   the decision of Stage D from the numbers in the file: sample sizes,
   Benjamini-Hochberg over all candidates, and a positive mean for "take".
4. One plan gives one result, also when it confirms nothing. The same file can be
   imported again without effect; a different file is refused. The Go-only table
   `go_stage_d_import` remembers this.
5. `tetik lessons revoke` hides a lesson again. Verdicts are append-only.
6. The counters `support` and `contradict` stay for information. They are not in
   the Trader's prompt or in the `recall_lessons` answer, not even for ordering.
7. Running `tetik lessons import` is the owner's approval for the paper session, and for
   nothing else. Demo and live each need a separate approval.

## What stays compatible

- The shared ledger schema stays at 0005. `go_lesson_verdict` and `go_stage_d_import`
  are Go-only tables that the first import creates.
- `learning.Confidence` is unchanged, because the lab uses it as R0.
- `tetik lessons` prints the old status as `legacy_status`.

## Consequences

- Until a Stage D result exists, the Trader gets no lessons.
- The recall text is part of the first message of a paper session. A revocation
  therefore reaches that text at the next start of the session. The
  `recall_lessons` tool sees it at once. Restart the paper session after a revoke.
- The import trusts the numbers in the file on the owner's disk. The file is not
  signed.
- The owner console still shows the old stored status of a lesson.

## Question to the owner, answered on 2026-12-23

**Answer: option A.** The sentence in `docs/lab/004-plan.md` is amended to match, with the
date.

`docs/lab/004-plan.md` said that a confirmed candidate may enter **shadow mode
only** and that paper keeps its own gate. Issue #21 says that a recalled lesson
is for the paper session. The code follows the issue. Nothing reaches the Trader
until the owner runs `tetik lessons import`, so nothing changes by itself.

- **A.** The issue is right: running the import is the owner's paper approval.
- **B.** The plan is right: show lessons in shadow mode first. This needs a small
  change before the first import.
