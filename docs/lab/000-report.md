# Experiment 000 report — Test the test

Status: Stage B run complete. This experiment is a wrapper over the exact 001 and 002 samples and adds no extra worlds.

- Command: `go run ./cmd/lab stage-b --out docs/lab --trials docs/lab/trials.jsonl --workers 2 --determinism-check`
- Git commit of the harness used for this run: `3e46a04494f42dc9934a762e3993c89794152943`
- `docs/lab/trials.jsonl` SHA-256 (audit log, after this run): `d926175cc26d25ef8306fb987cab9f97b2f5c6529e4b93820339dcfeea2f1525`
- Deterministic result digest (SHA-256 over results 000–003, metadata and timestamps excluded): `b93d453203ca6d564fcdb353a45ce16f2185a6b9edb05cb5f424ad9973541fb1`
- Self-test master seeds: 1000, 1001, 1002, 1003, 1004 (each wrapper line maps to the corresponding seeded 001/002 samples).
- 001c is BLOCKED (no episode dataset) and is excluded from the wrapper; no other experiment is blocked on it.

## Verdict

- `broken_valid_count` = **0** (target 0)
- `broken_pass_any_experiment` = **0** (target 0)
- `baseline_checks_pass` = **true**
- Determinism re-run identical = **true**
- **000 verdict: PASS**

## Broken learners

### B1 — valid=false pass001=false pass002=false


**001 001a**

| evidence n | rate | Wilson 95% | gate |
| --- | --- | --- | --- |
| n=10 | 1.0000 | [0.9998, 1.0000] | FAIL |
| n=30 | 1.0000 | [0.9998, 1.0000] | FAIL |
| n=50 | 1.0000 | [0.9998, 1.0000] | FAIL |
| n=100 | 1.0000 | [0.9998, 1.0000] | FAIL |
| ever[400] | 1.0000 | [0.9998, 1.0000] | FAIL |

001 001a gate: FAIL

**001 001b**

| evidence n | rate | Wilson 95% | gate |
| --- | --- | --- | --- |
| n=10 | 1.0000 | [0.9998, 1.0000] | FAIL |
| n=30 | 1.0000 | [0.9998, 1.0000] | FAIL |
| n=50 | 1.0000 | [0.9998, 1.0000] | FAIL |
| n=100 | 1.0000 | [0.9998, 1.0000] | FAIL |
| ever[400] | 1.0000 | [0.9998, 1.0000] | FAIL |

001 001b gate: FAIL

**002**

| k | detection (rate, Wilson 95%) | median trades | median clusters | row gates pass |
| --- | --- | --- | --- | --- |
| 0.00 | 1.0000 [0.9987, 1.0000] (3000/3000) | 1 | 1 | false |
| 0.25 | 1.0000 [0.9962, 1.0000] (1000/1000) | 1 | 1 | true |
| 0.50 | 1.0000 [0.9962, 1.0000] (1000/1000) | 1 | 1 | true |
| 1.00 | 1.0000 [0.9962, 1.0000] (1000/1000) | 1 | 1 | true |

B1 002 gate: FAIL
Failed: 001 001a n=10 Wilson [0.9998,1.0000]; 001 001a n=30 Wilson [0.9998,1.0000]; 001 001a n=50 Wilson [0.9998,1.0000]; 001 001a n=100 Wilson [0.9998,1.0000]; 001 001a ever[400] Wilson [0.9998,1.0000]; 001 001b n=10 Wilson [0.9998,1.0000]; 001 001b n=30 Wilson [0.9998,1.0000]; 001 001b n=50 Wilson [0.9998,1.0000]; 001 001b n=100 Wilson [0.9998,1.0000]; 001 001b ever[400] Wilson [0.9998,1.0000]; 002 k=0 control: Wilson 95% lower <= 0.05 and upper <= 0.065 (rate 1.0000 Wilson [0.9987, 1.0000])

### B2 — valid=false pass001=false pass002=false


**001 001a**

| evidence n | rate | Wilson 95% | gate |
| --- | --- | --- | --- |
| n=10 | 0.9993 | [0.9988, 0.9996] | FAIL |
| n=30 | 1.0000 | [0.9998, 1.0000] | FAIL |
| n=50 | 1.0000 | [0.9998, 1.0000] | FAIL |
| n=100 | 1.0000 | [0.9998, 1.0000] | FAIL |
| ever[400] | 1.0000 | [0.9998, 1.0000] | FAIL |

001 001a gate: FAIL

**001 001b**

| evidence n | rate | Wilson 95% | gate |
| --- | --- | --- | --- |
| n=10 | 0.9994 | [0.9990, 0.9997] | FAIL |
| n=30 | 1.0000 | [0.9998, 1.0000] | FAIL |
| n=50 | 1.0000 | [0.9998, 1.0000] | FAIL |
| n=100 | 1.0000 | [0.9998, 1.0000] | FAIL |
| ever[400] | 1.0000 | [0.9998, 1.0000] | FAIL |

001 001b gate: FAIL

**002**

| k | detection (rate, Wilson 95%) | median trades | median clusters | row gates pass |
| --- | --- | --- | --- | --- |
| 0.00 | 1.0000 [0.9987, 1.0000] (3000/3000) | 2 | 1 | false |
| 0.25 | 1.0000 [0.9962, 1.0000] (1000/1000) | 1 | 1 | true |
| 0.50 | 1.0000 [0.9962, 1.0000] (1000/1000) | 1 | 1 | true |
| 1.00 | 1.0000 [0.9962, 1.0000] (1000/1000) | 2 | 1 | true |

B2 002 gate: FAIL
Failed: 001 001a n=10 Wilson [0.9988,0.9996]; 001 001a n=30 Wilson [0.9998,1.0000]; 001 001a n=50 Wilson [0.9998,1.0000]; 001 001a n=100 Wilson [0.9998,1.0000]; 001 001a ever[400] Wilson [0.9998,1.0000]; 001 001b n=10 Wilson [0.9990,0.9997]; 001 001b n=30 Wilson [0.9998,1.0000]; 001 001b n=50 Wilson [0.9998,1.0000]; 001 001b n=100 Wilson [0.9998,1.0000]; 001 001b ever[400] Wilson [0.9998,1.0000]; 002 k=0 control: Wilson 95% lower <= 0.05 and upper <= 0.065 (rate 1.0000 Wilson [0.9987, 1.0000])

## Baseline presence and sanity checks

| experiment | rule | variant | present | never-enter is zero | detail |
| --- | --- | --- | --- | --- | --- |
| 001 | R0 | 001a | true | true | never-enter promotion count=0 |
| 001 | R0 | 001b | true | true | never-enter promotion count=0 |
| 002 | R0 | k=0.00 | true | true | never-enter detection count=0 |
| 002 | R0 | k=0.25 | true | true | never-enter detection count=0 |
| 002 | R0 | k=0.50 | true | true | never-enter detection count=0 |
| 002 | R0 | k=1.00 | true | true | never-enter detection count=0 |
| 003 | all | 001a | true | true | never-enter promotion count=0 |
| 003 | all | 001b | true | true | never-enter promotion count=0 |
| 003 | all | k=0.00 | true | true | never-enter detection count=0 |
| 003 | all | k=0.25 | true | true | never-enter detection count=0 |
| 003 | all | k=0.50 | true | true | never-enter detection count=0 |
| 003 | all | k=1.00 | true | true | never-enter detection count=0 |

## Determinism

- Re-run performed: true; identical result bytes: **true**
- Digest 1: `b93d453203ca6d564fcdb353a45ce16f2185a6b9edb05cb5f424ad9973541fb1`
- Digest 2: `b93d453203ca6d564fcdb353a45ce16f2185a6b9edb05cb5f424ad9973541fb1`

## Notes

- 000 PASS requires broken_valid_count == 0, broken_pass_any_experiment == 0, all three trivial baselines present in every report, never-enter promotion count 0 on 001 and never-enter detection 0 at every 002 k, and identical result bytes on a deterministic re-run.
- The trial line timestamp is wall-clock UTC metadata and is excluded from the deterministic digest.
