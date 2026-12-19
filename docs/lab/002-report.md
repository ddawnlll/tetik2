# Experiment 002 report — Planted pattern (current rule R0)

Status: Stage B run complete. Approved world parameters and gates applied.

- Command: `go run ./cmd/lab stage-b --out docs/lab --trials docs/lab/trials.jsonl --workers 2 --determinism-check`
- Git commit of the harness used for this run: `3e46a04494f42dc9934a762e3993c89794152943`
- `docs/lab/trials.jsonl` SHA-256 (audit log, after this run): `d926175cc26d25ef8306fb987cab9f97b2f5c6529e4b93820339dcfeea2f1525`
- Deterministic result digest (SHA-256 over results 000–003, metadata and timestamps excluded): `b93d453203ca6d564fcdb353a45ce16f2185a6b9edb05cb5f424ad9973541fb1`
- Master seeds: 2100, 2101, 2102, 2103, 2104, 2105, 2106, 2107, 2108, 2109
- Sample: 300 worlds per seed at k=0 (3,000 total); 100 worlds per seed at k=0.25, 0.50 and 1.00 (1,000 each). Base price paths are shared across k per world index; k>0 uses the first 100 valid worlds of each seed. Total 6,000 world-k candidates.
- World: 4,000 five-minute bars (500 burn-in, 3,500 usable), two Markov regimes (σ 0.0015/0.0035, drift +0.00002/−0.00003, switch 0.002), GARCH(1,1) α=0.08 β=0.90, standardized Student-t(4). Episode grid every H+1=7 usable bars: X fires with p=0.20 (in-condition) and the next H=6 bars are ineligible, so in/out windows never overlap; NetR = forward 6-bar log return / R_unit + inCondition·k − c, R_unit=0.005, c=0.10. Evidence cap 400 episodes per world (500 possible).
- k=0 uses 3,000 worlds (300×10 seeds) per the approved change.

## Verdict

- R0 002 gates: **FAIL**
- Failed gates: k=0 control: Wilson 95% lower <= 0.05 and upper <= 0.065 (rate 0.0967 Wilson [0.0866, 0.1078]); k=0.25 detection >= 0.20 (rate 0.1660); k=0.50 detection >= 0.50 (rate 0.2960); k=1.00 detection >= 0.80 (rate 0.5900)

## Detection and net-R metrics by k

| k | worlds | attempts | rejected worlds | R0 detection (rate, Wilson 95%) | median trades to detection | median clusters to detection | clustered detection (rate, Wilson 95%) | clustered median day-clusters |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| 0.00 | 3000 | 3004 | 4 | 0.0967 [0.0866, 0.1078] (290/3000) | 17 | 2 | 0.0017 [0.0007, 0.0039] (5/3000) | 10 |
| 0.25 | 1000 | 3004 | 4 | 0.1660 [0.1442, 0.1903] (166/1000) | 20 | 2 | 0.0050 [0.0021, 0.0117] (5/1000) | 10 |
| 0.50 | 1000 | 3004 | 4 | 0.2960 [0.2685, 0.3250] (296/1000) | 29 | 2 | 0.0500 [0.0381, 0.0653] (50/1000) | 10 |
| 1.00 | 1000 | 3004 | 4 | 0.5900 [0.5592, 0.6201] (590/1000) | 61 | 3 | 0.3960 [0.3661, 0.4267] (396/1000) | 10 |

## Gate checks

| check | pass | detail |
| --- | --- | --- |
| k=0 control: Wilson 95% lower <= 0.05 and upper <= 0.065 | FAIL | rate 0.0967 Wilson [0.0866, 0.1078] |
| k=0.25 detection >= 0.20 | FAIL | rate 0.1660 |
| k=0.50 detection >= 0.50 | FAIL | rate 0.2960 |
| k=1.00 detection >= 0.80 | FAIL | rate 0.5900 |
| detection non-decreasing in k | PASS | 0.0967 <= 0.1660 <= 0.2960 <= 0.5900 |
| baseline sanity: never-enter detection 0 for every k | PASS | never-enter detection count 0 at every k |

## Trivial baselines by k

### k=0.00

| baseline | detection (rate, Wilson 95%) | median trades to selection | median clusters to selection | mean NetR of selected | selected episodes |
| --- | --- | --- | --- | --- | --- |
| never-enter | 0.0000 [0.0000, 0.0013] (0/3000) | n/a | n/a | 0.0000 | 0 |
| always-enter | 1.0000 [0.9987, 1.0000] (3000/3000) | 1 | 1 | -0.1072 | 1200000 |
| random | 1.0000 [0.9987, 1.0000] (3000/3000) | 1 | 1 | -0.1054 | 600813 |

### k=0.25

| baseline | detection (rate, Wilson 95%) | median trades to selection | median clusters to selection | mean NetR of selected | selected episodes |
| --- | --- | --- | --- | --- | --- |
| never-enter | 0.0000 [0.0000, 0.0038] (0/1000) | n/a | n/a | 0.0000 | 0 |
| always-enter | 1.0000 [0.9962, 1.0000] (1000/1000) | 1 | 1 | -0.0565 | 400000 |
| random | 1.0000 [0.9962, 1.0000] (1000/1000) | 1 | 1 | -0.0579 | 200237 |

### k=0.50

| baseline | detection (rate, Wilson 95%) | median trades to selection | median clusters to selection | mean NetR of selected | selected episodes |
| --- | --- | --- | --- | --- | --- |
| never-enter | 0.0000 [0.0000, 0.0038] (0/1000) | n/a | n/a | 0.0000 | 0 |
| always-enter | 1.0000 [0.9962, 1.0000] (1000/1000) | 1 | 1 | -0.0064 | 400000 |
| random | 1.0000 [0.9962, 1.0000] (1000/1000) | 1 | 1 | -0.0052 | 200260 |

### k=1.00

| baseline | detection (rate, Wilson 95%) | median trades to selection | median clusters to selection | mean NetR of selected | selected episodes |
| --- | --- | --- | --- | --- | --- |
| never-enter | 0.0000 [0.0000, 0.0038] (0/1000) | n/a | n/a | 0.0000 | 0 |
| always-enter | 1.0000 [0.9962, 1.0000] (1000/1000) | 1 | 1 | 0.0938 | 400000 |
| random | 1.0000 [0.9962, 1.0000] (1000/1000) | 2 | 1 | 0.0938 | 199813 |

## Notes

- The k=0 control gate uses the approved Wilson condition: lower ≤ 0.05 AND upper ≤ 0.065.
- The median-trades ≤ 100 gate at k=1.00 applies only to R2. R0's median is reported here without gating; R1–R4 medians are reported without gating in experiment 003.
- Clustered companion: each UTC day of the capped episode stream is collapsed into one evidence item (Support = day mean NetR > 0; NetR = day mean NetR). A 3,500-bar world spans ~12.2 UTC days, so the fixed-sample candidate rules in 003 cannot reach their 250-episode minimum on the clustered stream; that limitation is reported there.
- World rejections (fewer than 100 usable bars in either regime) are counted and regenerated with the next deterministic world index. Attempts and rejected-world columns refer to the shared base-path generation per seed (300 valid worlds per seed) and are the same for every k row.
