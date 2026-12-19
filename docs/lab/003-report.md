# Experiment 003 report — Candidate rules R0–R4

Status: Stage B run complete. Approved changes applied (Wilson calibration gates, enter-type in>0 test, R2-only median gate, current-run BH family scope).

- Command: `go run ./cmd/lab stage-b --out docs/lab --trials docs/lab/trials.jsonl --workers 2 --determinism-check`
- Git commit of the harness used for this run: `3e46a04494f42dc9934a762e3993c89794152943`
- `docs/lab/trials.jsonl` SHA-256 (audit log, after this run): `d926175cc26d25ef8306fb987cab9f97b2f5c6529e4b93820339dcfeea2f1525`
- Deterministic result digest (SHA-256 over results 000–003, metadata and timestamps excluded): `b93d453203ca6d564fcdb353a45ce16f2185a6b9edb05cb5f424ad9973541fb1`
- Master seeds: 3100, 3101, 3102, 3103, 3104, 3105, 3106, 3107, 3108, 3109
- Sample: identical to 001/002 — 2,000 lessons per seed × 10 seeds × 400 items for 001a and 001b (20,000 lessons each); 300 worlds per seed at k=0 (3,000) and 100 per seed at k=0.25, 0.50, 1.00 (1,000 each).
- 001c stays **BLOCKED** (no episode dataset) and is excluded from gates; no other experiment is blocked on it.
- R3/R4 Benjamini-Hochberg family (approved change 4): M = distinct candidates within the same experiment and rule family in the current run. Synthetic candidates from other experiments never enter the family. `trials.jsonl` is an append-only audit log only and is not an input to R3/R4. The Stage B families are shown below.
- Fees (approved change 2): R1–R4 use net returns after the 0.10 R round-trip cost, so the in-minus-out difference cancels the cost; for enter-type lessons R1–R4 also require the in-condition mean net R > 0 (one-sided one-sample t-test, same alpha). Both tests are reported.

## Benjamini-Hochberg families

| family | M (distinct candidates) | largest rejected rank r* | critical p at r* | BH threshold r*/M × 0.05 | BH rejects |
| --- | --- | --- | --- | --- | --- |
| 001 (001a+001b) | 40000 | 0 | 0 | 0.000000 | 0 |
| 002 (all k) | 6000 | 2024 | 0.0168 | 0.016867 | 2024 |
| 002 (all k, clustered companion) | 6000 | 0 | 0 | 0.000000 | 0 |

## R2 sequential spending thresholds (incremental, conservative)

| look n | t=n/400 | incremental alpha threshold |
| --- | --- | --- |
| 100 | 0.2500 | 8.857543e-05 |
| 150 | 0.3750 | 1.282805e-03 |
| 200 | 0.5000 | 4.203216e-03 |
| 250 | 0.6250 | 7.593881e-03 |
| 300 | 0.7500 | 1.045664e-02 |
| 350 | 0.8750 | 1.252013e-02 |
| 400 | 1.0000 | 1.385475e-02 |

The incremental threshold alpha(t_n) − alpha(t_prev) is strictly smaller than the cumulative OBF boundary alpha(t_n) (for example at n=250 incremental 0.00759 versus cumulative 0.01317), so it is conservative for type-I error; this is documented per the owner's approval.

## Null calibration (001a, 001b; 001c BLOCKED)

### R0

#### R0 — 001a

| row | diff-only pass | in>0 test pass | combined promotion (rate, Wilson 95%) | calibration gate |
| --- | --- | --- | --- | --- |
| n=10 | n/a (binary rule) | n/a | 0.0561 [0.0529, 0.0593] (1121/20000) | FAIL |
| n=30 | n/a (binary rule) | n/a | 0.1547 [0.1497, 0.1597] (3093/20000) | FAIL |
| n=50 | n/a (binary rule) | n/a | 0.1931 [0.1877, 0.1987] (3863/20000) | FAIL |
| n=100 | n/a (binary rule) | n/a | 0.2386 [0.2327, 0.2445] (4771/20000) | FAIL |
| ever[400] | n/a (binary rule) | n/a | 0.3235 [0.3171, 0.3300] (6470/20000) | FAIL |

First promotion index (when promoted): count=6470 median=34 p90=227 max=399

Gate: FAIL — failed: 001a n=10 Wilson [0.0529,0.0593]; 001a n=30 Wilson [0.1497,0.1597]; 001a n=50 Wilson [0.1877,0.1987]; 001a n=100 Wilson [0.2327,0.2445]; 001a ever[400] Wilson [0.3171,0.3300]

#### R0 — 001b

| row | diff-only pass | in>0 test pass | combined promotion (rate, Wilson 95%) | calibration gate |
| --- | --- | --- | --- | --- |
| n=10 | n/a (binary rule) | n/a | 0.1666 [0.1615, 0.1718] (3332/20000) | FAIL |
| n=30 | n/a (binary rule) | n/a | 0.4748 [0.4679, 0.4818] (9497/20000) | FAIL |
| n=50 | n/a (binary rule) | n/a | 0.6231 [0.6164, 0.6298] (12462/20000) | FAIL |
| n=100 | n/a (binary rule) | n/a | 0.8118 [0.8064, 0.8172] (16237/20000) | FAIL |
| ever[400] | n/a (binary rule) | n/a | 0.9977 [0.9969, 0.9983] (19954/20000) | FAIL |

First promotion index (when promoted): count=19954 median=34 p90=142 max=399

Gate: FAIL — failed: 001b n=10 Wilson [0.1615,0.1718]; 001b n=30 Wilson [0.4679,0.4818]; 001b n=50 Wilson [0.6164,0.6298]; 001b n=100 Wilson [0.8064,0.8172]; 001b ever[400] Wilson [0.9969,0.9983]

#### R0 — 001c

BLOCKED: no episode dataset provided; owner decision 2026-12-19: BLOCKED until an episode dataset is supplied, do not block other experiments on it. Not evaluated and excluded from the gate.

**R0 null gate overall: FAIL** — 001a n=10 Wilson [0.0529,0.0593]; 001a n=30 Wilson [0.1497,0.1597]; 001a n=50 Wilson [0.1877,0.1987]; 001a n=100 Wilson [0.2327,0.2445]; 001a ever[400] Wilson [0.3171,0.3300]; 001b n=10 Wilson [0.1615,0.1718]; 001b n=30 Wilson [0.4679,0.4818]; 001b n=50 Wilson [0.6164,0.6298]; 001b n=100 Wilson [0.8064,0.8172]; 001b ever[400] Wilson [0.9969,0.9983]

### R1

#### R1 — 001a

| row | diff-only pass | in>0 test pass | combined promotion (rate, Wilson 95%) | calibration gate |
| --- | --- | --- | --- | --- |
| decision n=250 | 0.0503 (1007/20000) | 0.0086 (171/20000) | 0.0076 [0.0065, 0.0089] (152/20000) | PASS |
| ever[400] | — | — | 0.0076 [0.0065, 0.0089] (152/20000) | PASS |

First promotion index (when promoted): count=152 median=250 p90=250 max=250

Gate: PASS

#### R1 — 001b

| row | diff-only pass | in>0 test pass | combined promotion (rate, Wilson 95%) | calibration gate |
| --- | --- | --- | --- | --- |
| decision n=250 | 0.0490 (980/20000) | 0.1822 (3643/20000) (reported, not gated for skip orientation) | 0.0490 [0.0461, 0.0521] (980/20000) | PASS |
| ever[400] | — | — | 0.0490 [0.0461, 0.0521] (980/20000) | PASS |

First promotion index (when promoted): count=980 median=250 p90=250 max=250

Gate: PASS

#### R1 — 001c

BLOCKED: no episode dataset provided; owner decision 2026-12-19: BLOCKED until an episode dataset is supplied, do not block other experiments on it. Not evaluated and excluded from the gate.

**R1 null gate overall: PASS**

### R2

#### R2 — 001a

| row | diff-only pass | in>0 test pass | combined promotion (rate, Wilson 95%) | calibration gate |
| --- | --- | --- | --- | --- |
| look n=100 | 0.0001 (2/20000) | 0.0001 (1/20000) | 0.0000 [0.0000, 0.0002] (0/20000) | PASS |
| look n=150 | 0.0013 (25/20000) | 0.0002 (4/20000) | 0.0001 [0.0001, 0.0004] (3/20000) | PASS |
| look n=200 | 0.0044 (88/20000) | 0.0004 (9/20000) | 0.0004 [0.0002, 0.0009] (9/20000) | PASS |
| look n=250 | 0.0084 (168/20000) | 0.0012 (24/20000) | 0.0011 [0.0008, 0.0017] (23/20000) | PASS |
| look n=300 | 0.0135 (270/20000) | 0.0017 (34/20000) | 0.0016 [0.0012, 0.0023] (33/20000) | PASS |
| look n=350 | 0.0192 (383/20000) | 0.0022 (43/20000) | 0.0021 [0.0015, 0.0028] (41/20000) | PASS |
| look n=400 | 0.0239 (479/20000) | 0.0023 (46/20000) | 0.0022 [0.0017, 0.0030] (45/20000) | PASS |
| ever[400] | — | — | 0.0022 [0.0017, 0.0030] (45/20000) | PASS |

First promotion index (when promoted): count=45 median=250 p90=350 max=400

Gate: PASS

#### R2 — 001b

| row | diff-only pass | in>0 test pass | combined promotion (rate, Wilson 95%) | calibration gate |
| --- | --- | --- | --- | --- |
| look n=100 | 0.0000 (0/20000) | 0.0001 (2/20000) (reported, not gated for skip orientation) | 0.0000 [0.0000, 0.0002] (0/20000) | PASS |
| look n=150 | 0.0008 (17/20000) | 0.0056 (112/20000) (reported, not gated for skip orientation) | 0.0008 [0.0005, 0.0014] (17/20000) | PASS |
| look n=200 | 0.0040 (81/20000) | 0.0240 (480/20000) (reported, not gated for skip orientation) | 0.0040 [0.0033, 0.0050] (81/20000) | PASS |
| look n=250 | 0.0087 (174/20000) | 0.0503 (1005/20000) (reported, not gated for skip orientation) | 0.0087 [0.0075, 0.0101] (174/20000) | PASS |
| look n=300 | 0.0132 (264/20000) | 0.0778 (1556/20000) (reported, not gated for skip orientation) | 0.0132 [0.0117, 0.0149] (264/20000) | PASS |
| look n=350 | 0.0187 (374/20000) | 0.1089 (2178/20000) (reported, not gated for skip orientation) | 0.0187 [0.0169, 0.0207] (374/20000) | PASS |
| look n=400 | 0.0232 (463/20000) | 0.1371 (2741/20000) (reported, not gated for skip orientation) | 0.0232 [0.0212, 0.0253] (463/20000) | PASS |
| ever[400] | — | — | 0.0232 [0.0212, 0.0253] (463/20000) | PASS |

First promotion index (when promoted): count=463 median=300 p90=400 max=400

Gate: PASS

#### R2 — 001c

BLOCKED: no episode dataset provided; owner decision 2026-12-19: BLOCKED until an episode dataset is supplied, do not block other experiments on it. Not evaluated and excluded from the gate.

**R2 null gate overall: PASS**

### R3

#### R3 — 001a

| row | diff-only pass | in>0 test pass | combined promotion (rate, Wilson 95%) | calibration gate |
| --- | --- | --- | --- | --- |
| decision n=250 (BH) | 0.0000 (0/20000) | 0.0086 (171/20000) | 0.0000 [0.0000, 0.0002] (0/20000) | PASS |
| ever[400] | — | — | 0.0000 [0.0000, 0.0002] (0/20000) | PASS |

First promotion index (when promoted): count=0 median=n/a p90=n/a max=n/a

Gate: PASS

#### R3 — 001b

| row | diff-only pass | in>0 test pass | combined promotion (rate, Wilson 95%) | calibration gate |
| --- | --- | --- | --- | --- |
| decision n=250 (BH) | 0.0000 (0/20000) | 0.1822 (3643/20000) (reported, not gated for skip orientation) | 0.0000 [0.0000, 0.0002] (0/20000) | PASS |
| ever[400] | — | — | 0.0000 [0.0000, 0.0002] (0/20000) | PASS |

First promotion index (when promoted): count=0 median=n/a p90=n/a max=n/a

Gate: PASS

#### R3 — 001c

BLOCKED: no episode dataset provided; owner decision 2026-12-19: BLOCKED until an episode dataset is supplied, do not block other experiments on it. Not evaluated and excluded from the gate.

**R3 null gate overall: PASS**

### R4

#### R4 — 001a

| row | diff-only pass | in>0 test pass | combined promotion (rate, Wilson 95%) | calibration gate |
| --- | --- | --- | --- | --- |
| decision n=250 (BH + 2 windows) | 0.0000 (0/20000) | 0.0086 (171/20000) | 0.0000 [0.0000, 0.0002] (0/20000) | PASS |
| ever[400] | — | — | 0.0000 [0.0000, 0.0002] (0/20000) | PASS |

First promotion index (when promoted): count=0 median=n/a p90=n/a max=n/a

Gate: PASS

#### R4 — 001b

| row | diff-only pass | in>0 test pass | combined promotion (rate, Wilson 95%) | calibration gate |
| --- | --- | --- | --- | --- |
| decision n=250 (BH + 2 windows) | 0.0000 (0/20000) | 0.1822 (3643/20000) (reported, not gated for skip orientation) | 0.0000 [0.0000, 0.0002] (0/20000) | PASS |
| ever[400] | — | — | 0.0000 [0.0000, 0.0002] (0/20000) | PASS |

First promotion index (when promoted): count=0 median=n/a p90=n/a max=n/a

Gate: PASS

#### R4 — 001c

BLOCKED: no episode dataset provided; owner decision 2026-12-19: BLOCKED until an episode dataset is supplied, do not block other experiments on it. Not evaluated and excluded from the gate.

**R4 null gate overall: PASS**

## Planted pattern (002) by rule

### R0 — 002

| k | detection combined (rate, Wilson 95%) | diff-only rate | in>0-only rate | median trades | median clusters | clustered detection (rate, Wilson 95%) | clustered median day-clusters | reversal flag |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 0.00 | 0.0930 [0.0831, 0.1039] (279/3000) | 0.0930 (279/3000) | 0.0000 (0/3000) | 15 | 2 | 0.0007 [0.0002, 0.0024] (2/3000) | 10 | false |
| 0.25 | 0.1820 [0.1593, 0.2071] (182/1000) | 0.1820 (182/1000) | 0.0000 (0/1000) | 22 | 2 | 0.0130 [0.0076, 0.0221] (13/1000) | 10 | false |
| 0.50 | 0.3350 [0.3064, 0.3648] (335/1000) | 0.3350 (335/1000) | 0.0000 (0/1000) | 41 | 2 | 0.0670 [0.0531, 0.0842] (67/1000) | 10 | false |
| 1.00 | 0.6240 [0.5936, 0.6535] (624/1000) | 0.6240 (624/1000) | 0.0000 (0/1000) | 62.50 | 3 | 0.4240 [0.3937, 0.4549] (424/1000) | 10 | false |

Gate checks:

| check | pass | detail |
| --- | --- | --- |
| k=0 control: Wilson 95% lower <= 0.05 and upper <= 0.065 | FAIL | rate 0.0930 Wilson [0.0831, 0.1039] |
| k=0.25 detection >= 0.20 | FAIL | rate 0.1820 |
| k=0.50 detection >= 0.50 | FAIL | rate 0.3350 |
| k=1.00 detection >= 0.80 | FAIL | rate 0.6240 |
| detection non-decreasing in k | PASS | 0.0930 <= 0.1820 <= 0.3350 <= 0.6240 |
| baseline sanity: never-enter detection 0 for every k | PASS | k=0.00:never-enter detection count 0; k=0.25:never-enter detection count 0; k=0.50:never-enter detection count 0; k=1.00:never-enter detection count 0 |

**R0 002 gate: FAIL** — k=0 control: Wilson 95% lower <= 0.05 and upper <= 0.065 (rate 0.0930 Wilson [0.0831, 0.1039]); k=0.25 detection >= 0.20 (rate 0.1820); k=0.50 detection >= 0.50 (rate 0.3350); k=1.00 detection >= 0.80 (rate 0.6240)

### R1 — 002

| k | detection combined (rate, Wilson 95%) | diff-only rate | in>0-only rate | median trades | median clusters | clustered detection (rate, Wilson 95%) | clustered median day-clusters | reversal flag |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 0.00 | 0.0087 [0.0059, 0.0127] (26/3000) | 0.0467 (140/3000) | 0.0093 (28/3000) | 257 | 7 | 0.0000 [0.0000, 0.0013] (0/3000) | n/a | false |
| 0.25 | 0.2680 [0.2415, 0.2963] (268/1000) | 0.4310 (431/1000) | 0.2840 (284/1000) | 259 | 8 | 0.0000 [0.0000, 0.0038] (0/1000) | n/a | false |
| 0.50 | 0.7500 [0.7222, 0.7758] (750/1000) | 0.8380 (838/1000) | 0.7610 (761/1000) | 259 | 8 | 0.0000 [0.0000, 0.0038] (0/1000) | n/a | false |
| 1.00 | 0.9890 [0.9804, 0.9938] (989/1000) | 0.9930 (993/1000) | 0.9910 (991/1000) | 259 | 8 | 0.0000 [0.0000, 0.0038] (0/1000) | n/a | true |

Gate checks:

| check | pass | detail |
| --- | --- | --- |
| k=0 control: Wilson 95% lower <= 0.05 and upper <= 0.065 | PASS | rate 0.0087 Wilson [0.0059, 0.0127] |
| k=0.25 detection >= 0.20 | PASS | rate 0.2680 |
| k=0.50 detection >= 0.50 | PASS | rate 0.7500 |
| k=1.00 detection >= 0.80 | PASS | rate 0.9890 |
| detection non-decreasing in k | PASS | 0.0087 <= 0.2680 <= 0.7500 <= 0.9890 |
| baseline sanity: never-enter detection 0 for every k | PASS | k=0.00:never-enter detection count 0; k=0.25:never-enter detection count 0; k=0.50:never-enter detection count 0; k=1.00:never-enter detection count 0 |

**R1 002 gate: PASS**

### R2 — 002

| k | detection combined (rate, Wilson 95%) | diff-only rate | in>0-only rate | median trades | median clusters | clustered detection (rate, Wilson 95%) | clustered median day-clusters | reversal flag |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 0.00 | 0.0027 [0.0014, 0.0053] (8/3000) | 0.0203 (61/3000) | 0.0027 (8/3000) | 325 | 9.50 | 0.0000 [0.0000, 0.0013] (0/3000) | n/a | false |
| 0.25 | 0.2210 [0.1964, 0.2478] (221/1000) | 0.4050 (405/1000) | 0.2380 (238/1000) | 300 | 9 | 0.0000 [0.0000, 0.0038] (0/1000) | n/a | false |
| 0.50 | 0.7730 [0.7460, 0.7979] (773/1000) | 0.8740 (874/1000) | 0.7820 (782/1000) | 250 | 7 | 0.0000 [0.0000, 0.0038] (0/1000) | n/a | false |
| 1.00 | 0.9970 [0.9912, 0.9990] (997/1000) | 0.9970 (997/1000) | 0.9970 (997/1000) | 150 | 5 | 0.0000 [0.0000, 0.0038] (0/1000) | n/a | true |

Gate checks:

| check | pass | detail |
| --- | --- | --- |
| k=0 control: Wilson 95% lower <= 0.05 and upper <= 0.065 | PASS | rate 0.0027 Wilson [0.0014, 0.0053] |
| k=0.25 detection >= 0.20 | PASS | rate 0.2210 |
| k=0.50 detection >= 0.50 | PASS | rate 0.7730 |
| k=1.00 detection >= 0.80 | PASS | rate 0.9970 |
| R2 only: k=1.00 median trades <= 100 | FAIL | median trades 150.00 |
| detection non-decreasing in k | PASS | 0.0027 <= 0.2210 <= 0.7730 <= 0.9970 |
| R2 only: median trades non-increasing across k where defined | PASS | medians [325 300 250 150] |
| baseline sanity: never-enter detection 0 for every k | PASS | k=0.00:never-enter detection count 0; k=0.25:never-enter detection count 0; k=0.50:never-enter detection count 0; k=1.00:never-enter detection count 0 |

**R2 002 gate: FAIL** — R2 only: k=1.00 median trades <= 100 (median trades 150.00)

### R3 — 002

| k | detection combined (rate, Wilson 95%) | diff-only rate | in>0-only rate | median trades | median clusters | clustered detection (rate, Wilson 95%) | clustered median day-clusters | reversal flag |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 0.00 | 0.0070 [0.0046, 0.0107] (21/3000) | 0.0140 (42/3000) | 0.0093 (28/3000) | 258 | 7 | 0.0000 [0.0000, 0.0013] (0/3000) | n/a | false |
| 0.25 | 0.2260 [0.2012, 0.2529] (226/1000) | 0.2790 (279/1000) | 0.2840 (284/1000) | 259 | 8 | 0.0000 [0.0000, 0.0038] (0/1000) | n/a | false |
| 0.50 | 0.6910 [0.6617, 0.7189] (691/1000) | 0.7200 (720/1000) | 0.7610 (761/1000) | 259 | 8 | 0.0000 [0.0000, 0.0038] (0/1000) | n/a | false |
| 1.00 | 0.9830 [0.9729, 0.9894] (983/1000) | 0.9830 (983/1000) | 0.9910 (991/1000) | 259 | 8 | 0.0000 [0.0000, 0.0038] (0/1000) | n/a | true |

Gate checks:

| check | pass | detail |
| --- | --- | --- |
| k=0 control: Wilson 95% lower <= 0.05 and upper <= 0.065 | PASS | rate 0.0070 Wilson [0.0046, 0.0107] |
| k=0.25 detection >= 0.20 | PASS | rate 0.2260 |
| k=0.50 detection >= 0.50 | PASS | rate 0.6910 |
| k=1.00 detection >= 0.80 | PASS | rate 0.9830 |
| detection non-decreasing in k | PASS | 0.0070 <= 0.2260 <= 0.6910 <= 0.9830 |
| baseline sanity: never-enter detection 0 for every k | PASS | k=0.00:never-enter detection count 0; k=0.25:never-enter detection count 0; k=0.50:never-enter detection count 0; k=1.00:never-enter detection count 0 |

**R3 002 gate: PASS**

### R4 — 002

| k | detection combined (rate, Wilson 95%) | diff-only rate | in>0-only rate | median trades | median clusters | clustered detection (rate, Wilson 95%) | clustered median day-clusters | reversal flag |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 0.00 | 0.0000 [0.0000, 0.0013] (0/3000) | 0.0140 (42/3000) | 0.0093 (28/3000) | n/a | n/a | 0.0000 [0.0000, 0.0013] (0/3000) | n/a | false |
| 0.25 | 0.0350 [0.0253, 0.0483] (35/1000) | 0.2790 (279/1000) | 0.2840 (284/1000) | 257 | 7 | 0.0000 [0.0000, 0.0038] (0/1000) | n/a | false |
| 0.50 | 0.2610 [0.2347, 0.2891] (261/1000) | 0.7200 (720/1000) | 0.7610 (761/1000) | 257 | 7 | 0.0000 [0.0000, 0.0038] (0/1000) | n/a | false |
| 1.00 | 0.6950 [0.6658, 0.7227] (695/1000) | 0.9830 (983/1000) | 0.9910 (991/1000) | 257 | 7 | 0.0000 [0.0000, 0.0038] (0/1000) | n/a | false |

Gate checks:

| check | pass | detail |
| --- | --- | --- |
| k=0 control: Wilson 95% lower <= 0.05 and upper <= 0.065 | PASS | rate 0.0000 Wilson [0.0000, 0.0013] |
| k=0.25 detection >= 0.20 | FAIL | rate 0.0350 |
| k=0.50 detection >= 0.50 | FAIL | rate 0.2610 |
| k=1.00 detection >= 0.80 | FAIL | rate 0.6950 |
| detection non-decreasing in k | PASS | 0.0000 <= 0.0350 <= 0.2610 <= 0.6950 |
| baseline sanity: never-enter detection 0 for every k | PASS | k=0.00:never-enter detection count 0; k=0.25:never-enter detection count 0; k=0.50:never-enter detection count 0; k=1.00:never-enter detection count 0 |

**R4 002 gate: FAIL** — k=0.25 detection >= 0.20 (rate 0.0350); k=0.50 detection >= 0.50 (rate 0.2610); k=1.00 detection >= 0.80 (rate 0.6950)

## Trade-off table

| rule | null FP 001a | null FP 001b | detection k=0.25 | detection k=0.50 | detection k=1.00 | median trades k=1.00 | clustered detection k=1.00 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| R0 | 0.3235 | 0.9977 | 0.1820 | 0.3350 | 0.6240 | 62.50 | 0.4240 |
| R1 | 0.0076 | 0.0490 | 0.2680 | 0.7500 | 0.9890 | 259 | 0.0000 |
| R2 | 0.0022 | 0.0232 | 0.2210 | 0.7730 | 0.9970 | 150 | 0.0000 |
| R3 | 0.0000 | 0.0000 | 0.2260 | 0.6910 | 0.9830 | 259 | 0.0000 |
| R4 | 0.0000 | 0.0000 | 0.0350 | 0.2610 | 0.6950 | 257 | 0.0000 |

## Trivial baselines beside every table

### 001 null baselines

#### 001a:never-enter

| n | selection rate | ever[400] | first selection median / p90 / max |
| --- | --- | --- | --- |
| n=10 | 0.0000 (0/20000) | — | — |
| n=30 | 0.0000 (0/20000) | — | — |
| n=50 | 0.0000 (0/20000) | — | — |
| n=100 | 0.0000 (0/20000) | — | — |
| ever[400] | — | 0.0000 (0/20000) | n/a / n/a / n/a |

#### 001a:always-enter

| n | selection rate | ever[400] | first selection median / p90 / max |
| --- | --- | --- | --- |
| n=10 | 1.0000 (20000/20000) | — | — |
| n=30 | 1.0000 (20000/20000) | — | — |
| n=50 | 1.0000 (20000/20000) | — | — |
| n=100 | 1.0000 (20000/20000) | — | — |
| ever[400] | — | 1.0000 (20000/20000) | 1 / 1 / 1 |

#### 001a:random

| n | selection rate | ever[400] | first selection median / p90 / max |
| --- | --- | --- | --- |
| n=10 | 0.9990 (19980/20000) | — | — |
| n=30 | 1.0000 (20000/20000) | — | — |
| n=50 | 1.0000 (20000/20000) | — | — |
| n=100 | 1.0000 (20000/20000) | — | — |
| ever[400] | — | 1.0000 (20000/20000) | 2 / 4 / 15 |

#### 001b:never-enter

| n | selection rate | ever[400] | first selection median / p90 / max |
| --- | --- | --- | --- |
| n=10 | 0.0000 (0/20000) | — | — |
| n=30 | 0.0000 (0/20000) | — | — |
| n=50 | 0.0000 (0/20000) | — | — |
| n=100 | 0.0000 (0/20000) | — | — |
| ever[400] | — | 0.0000 (0/20000) | n/a / n/a / n/a |

#### 001b:always-enter

| n | selection rate | ever[400] | first selection median / p90 / max |
| --- | --- | --- | --- |
| n=10 | 1.0000 (20000/20000) | — | — |
| n=30 | 1.0000 (20000/20000) | — | — |
| n=50 | 1.0000 (20000/20000) | — | — |
| n=100 | 1.0000 (20000/20000) | — | — |
| ever[400] | — | 1.0000 (20000/20000) | 1 / 1 / 1 |

#### 001b:random

| n | selection rate | ever[400] | first selection median / p90 / max |
| --- | --- | --- | --- |
| n=10 | 0.9987 (19974/20000) | — | — |
| n=30 | 1.0000 (20000/20000) | — | — |
| n=50 | 1.0000 (20000/20000) | — | — |
| n=100 | 1.0000 (20000/20000) | — | — |
| ever[400] | — | 1.0000 (20000/20000) | 1 / 4 / 18 |

### 002 world baselines

#### k=0.00

| baseline | detection (rate, Wilson 95%) | median trades to selection | median clusters to selection | mean NetR of selected | selected episodes |
| --- | --- | --- | --- | --- | --- |
| never-enter | 0.0000 [0.0000, 0.0013] (0/3000) | n/a | n/a | 0.0000 | 0 |
| always-enter | 1.0000 [0.9987, 1.0000] (3000/3000) | 1 | 1 | -0.1050 | 1200000 |
| random | 1.0000 [0.9987, 1.0000] (3000/3000) | 2 | 1 | -0.1049 | 600935 |

#### k=0.25

| baseline | detection (rate, Wilson 95%) | median trades to selection | median clusters to selection | mean NetR of selected | selected episodes |
| --- | --- | --- | --- | --- | --- |
| never-enter | 0.0000 [0.0000, 0.0038] (0/1000) | n/a | n/a | 0.0000 | 0 |
| always-enter | 1.0000 [0.9962, 1.0000] (1000/1000) | 1 | 1 | -0.0543 | 400000 |
| random | 1.0000 [0.9962, 1.0000] (1000/1000) | 1 | 1 | -0.0491 | 199737 |

#### k=0.50

| baseline | detection (rate, Wilson 95%) | median trades to selection | median clusters to selection | mean NetR of selected | selected episodes |
| --- | --- | --- | --- | --- | --- |
| never-enter | 0.0000 [0.0000, 0.0038] (0/1000) | n/a | n/a | 0.0000 | 0 |
| always-enter | 1.0000 [0.9962, 1.0000] (1000/1000) | 1 | 1 | -0.0042 | 400000 |
| random | 1.0000 [0.9962, 1.0000] (1000/1000) | 2 | 1 | -0.0062 | 200078 |

#### k=1.00

| baseline | detection (rate, Wilson 95%) | median trades to selection | median clusters to selection | mean NetR of selected | selected episodes |
| --- | --- | --- | --- | --- | --- |
| never-enter | 0.0000 [0.0000, 0.0038] (0/1000) | n/a | n/a | 0.0000 | 0 |
| always-enter | 1.0000 [0.9962, 1.0000] (1000/1000) | 1 | 1 | 0.0960 | 400000 |
| random | 1.0000 [0.9962, 1.0000] (1000/1000) | 1 | 1 | 0.0979 | 200302 |

## Rule verdicts (one explicit line per rule; owner decides promotion, no auto-selection)

- R0: FAIL (null gate: 001a n=10 Wilson [0.0529,0.0593]; null gate: 001a n=30 Wilson [0.1497,0.1597]; null gate: 001a n=50 Wilson [0.1877,0.1987]; null gate: 001a n=100 Wilson [0.2327,0.2445]; null gate: 001a ever[400] Wilson [0.3171,0.3300]; null gate: 001b n=10 Wilson [0.1615,0.1718]; null gate: 001b n=30 Wilson [0.4679,0.4818]; null gate: 001b n=50 Wilson [0.6164,0.6298]; null gate: 001b n=100 Wilson [0.8064,0.8172]; null gate: 001b ever[400] Wilson [0.9969,0.9983]; 002 gate: k=0 control: Wilson 95% lower <= 0.05 and upper <= 0.065 (rate 0.0930 Wilson [0.0831, 0.1039]); 002 gate: k=0.25 detection >= 0.20 (rate 0.1820); 002 gate: k=0.50 detection >= 0.50 (rate 0.3350); 002 gate: k=1.00 detection >= 0.80 (rate 0.6240))
- R1: PASS (null calibration and 002 gates hold)
- R2: FAIL (002 gate: R2 only: k=1.00 median trades <= 100 (median trades 150.00))
- R3: PASS (null calibration and 002 gates hold)
- R4: FAIL (002 gate: k=0.25 detection >= 0.20 (rate 0.0350); 002 gate: k=0.50 detection >= 0.50 (rate 0.2610); 002 gate: k=1.00 detection >= 0.80 (rate 0.6950))

## Notes

- R0 is the current rule baseline; its expected null failure in 001 is reported as a finding, not hidden.
- median trades <= 100 at k=1.00 applies only to R2; medians for all other rules are reported without gating.
- A 3,500-bar world spans ~12.2 UTC days. Collapsing each UTC day into one evidence item leaves at most ~13 day-items per world, so R1-R4 fixed-n minima (250 episodes, R4 window minima) cannot be reached on the clustered stream; their clustered detection is reported as 0 with that cause. R0 and baselines can decide on the day stream.
- The `trials.jsonl` SHA-256 is recorded in the header for audit; it is never read as an input to R3 or R4.
- The BH family for 001 combines 001a+001b candidates (40,000 distinct ids); the family for 002 combines all k candidates (6,000 distinct ids). Candidates from other experiments never enter a family.
