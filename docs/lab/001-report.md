# Experiment 001 report — Null world (current rule R0)

Status: Stage B run complete. Approved plans applied (Wilson calibration gates, 001b base-rate answer, 001c blocked).

- Command: `go run ./cmd/lab stage-b --out docs/lab --trials docs/lab/trials.jsonl --workers 2 --determinism-check`
- Git commit of the harness used for this run: `3e46a04494f42dc9934a762e3993c89794152943`
- `docs/lab/trials.jsonl` SHA-256 (audit log, after this run): `d926175cc26d25ef8306fb987cab9f97b2f5c6529e4b93820339dcfeea2f1525`
- Deterministic result digest (SHA-256 over results 000–003, metadata and timestamps excluded): `b93d453203ca6d564fcdb353a45ce16f2185a6b9edb05cb5f424ad9973541fb1`
- Master seeds: 1100, 1101, 1102, 1103, 1104, 1105, 1106, 1107, 1108, 1109
- Sample: 2,000 independent lessons per master seed × 10 seeds × 400 items = 20,000 lessons per synthetic variant.
- Condition membership in 001a/001b is a deterministic 1-in-5 pattern (items 5, 10, …, 400), so R1–R4 see exactly N_in=50 and N_out=200 at n=250. NetR is standardized Student-t(df=4) minus the 0.10 R round-trip cost, drawn independently of support and condition (true in-minus-out effect zero).
- 001b is the approved biased base-rate trap: support (skipping avoided a loss) with probability 0.60, skip orientation (direction −1).

## Verdict

- R0 on 001a: **FAIL**
- R0 on 001b: **FAIL**
- 001c: **BLOCKED** (owner decision 2026-12-19: no episode dataset provided; excluded from the gate; other experiments are not blocked on it)
- Overall 001 verdict for R0: FAIL (expected finding for R0 under the approved plans; harness validity is decided by experiment 000)

## 001a

| evidence n | false promotion (rate, Wilson 95%) | calibration gate (lower ≤ 0.05 AND upper ≤ 0.065) |
| --- | --- | --- |
| n=10 | 0.0559 [0.0528, 0.0592] (1118/20000) | FAIL |
| n=30 | 0.1565 [0.1516, 0.1617] (3131/20000) | FAIL |
| n=50 | 0.1958 [0.1903, 0.2013] (3915/20000) | FAIL |
| n=100 | 0.2410 [0.2352, 0.2470] (4821/20000) | FAIL |
| ever[400] | 0.3319 [0.3254, 0.3385] (6638/20000) | FAIL |

First-crossing evidence index (promoted lessons): count=6638 median=34 p90=234 max=399

Gate: **FAIL** — failed: 001a n=10 Wilson [0.0528,0.0592]; 001a n=30 Wilson [0.1516,0.1617]; 001a n=50 Wilson [0.1903,0.2013]; 001a n=100 Wilson [0.2352,0.2470]; 001a ever[400] Wilson [0.3254,0.3385]

### Trivial baselines (001a)

| baseline | n=10 | n=30 | n=50 | n=100 | ever[400] | first selection median / p90 / max |
| --- | --- | --- | --- | --- | --- | --- |
| never-enter | 0.0000 (0/20000) | 0.0000 (0/20000) | 0.0000 (0/20000) | 0.0000 (0/20000) | 0.0000 (0/20000) | n/a / n/a / n/a |
| always-enter | 1.0000 (20000/20000) | 1.0000 (20000/20000) | 1.0000 (20000/20000) | 1.0000 (20000/20000) | 1.0000 (20000/20000) | 1 / 1 / 1 |
| random | 0.9987 (19974/20000) | 1.0000 (20000/20000) | 1.0000 (20000/20000) | 1.0000 (20000/20000) | 1.0000 (20000/20000) | 2 / 4 / 14 |

## 001b

| evidence n | false promotion (rate, Wilson 95%) | calibration gate (lower ≤ 0.05 AND upper ≤ 0.065) |
| --- | --- | --- |
| n=10 | 0.1656 [0.1606, 0.1709] (3313/20000) | FAIL |
| n=30 | 0.4723 [0.4653, 0.4792] (9445/20000) | FAIL |
| n=50 | 0.6221 [0.6154, 0.6288] (12442/20000) | FAIL |
| n=100 | 0.8084 [0.8028, 0.8137] (16167/20000) | FAIL |
| ever[400] | 0.9978 [0.9970, 0.9984] (19956/20000) | FAIL |

First-crossing evidence index (promoted lessons): count=19956 median=34 p90=144 max=399

Gate: **FAIL** — failed: 001b n=10 Wilson [0.1606,0.1709]; 001b n=30 Wilson [0.4653,0.4792]; 001b n=50 Wilson [0.6154,0.6288]; 001b n=100 Wilson [0.8028,0.8137]; 001b ever[400] Wilson [0.9970,0.9984]

### Trivial baselines (001b)

| baseline | n=10 | n=30 | n=50 | n=100 | ever[400] | first selection median / p90 / max |
| --- | --- | --- | --- | --- | --- | --- |
| never-enter | 0.0000 (0/20000) | 0.0000 (0/20000) | 0.0000 (0/20000) | 0.0000 (0/20000) | 0.0000 (0/20000) | n/a / n/a / n/a |
| always-enter | 1.0000 (20000/20000) | 1.0000 (20000/20000) | 1.0000 (20000/20000) | 1.0000 (20000/20000) | 1.0000 (20000/20000) | 1 / 1 / 1 |
| random | 0.9990 (19979/20000) | 1.0000 (20000/20000) | 1.0000 (20000/20000) | 1.0000 (20000/20000) | 1.0000 (20000/20000) | 1 / 4 / 17 |

## 001c — BLOCKED

no episode dataset provided; owner decision 2026-12-19: BLOCKED until an episode dataset is supplied, do not block other experiments on it

No numbers were produced and no synthetic substitute was used.

## Notes

- R0 is expected to fail 001 under the approved plans. That is a finding, not a harness failure; experiment 000 decides harness validity.
- The calibration gate is the approved Wilson condition: lower bound ≤ 0.05 AND upper bound ≤ 0.065 (replaces the point-estimate ≤ 0.05 wording).
- Baselines are reported beside every table and are never accepted as learners.
