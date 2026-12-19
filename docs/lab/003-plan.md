# Experiment 003 - Candidate rules

Status: APPROVED -- owner approved with changes (2026-12-19); Stage B run complete (see `docs/lab/003-report.md`).

## Hypothesis

Candidate rules R1-R4 can reduce false promotion on null worlds toward the
approved budget while retaining useful detection power on planted patterns.
This experiment compares the false-promotion versus detection trade-off; it
does not select the rule that moves on to v3. The owner decides.

## Candidate rules

All rules receive the same observation streams with identical seeds from
experiments 001 and 002, use net returns `NetR` after fees for effect rules,
and treat a lesson's proposed direction as `+1` (take-setup orientation) unless
the lesson metadata carries `direction = -1` (skip-setup orientation). Let
`mu_in` be mean `NetR` inside condition X and `mu_out` mean `NetR` outside.

**Fees (approved change 2)**: the in-minus-out difference cancels the
round-trip cost. For enter-type lessons (`direction = +1`), R1-R4 must also
require the in-condition mean net return `> 0` using a one-sided one-sample
t-test at the same alpha as the rule's difference test. Promotion requires both
tests. Both tests are reported separately for every rule (difference-only pass
rate, in-condition `> 0` pass rate, and combined promotion). For skip lessons
(`direction = -1`) the difference test uses direction-adjusted net returns; the
in-condition diagnostic is reported but the extra in>0 gate is not applied.

- **R0 (current baseline)**: promote after any evidence item when
  `evidence = support + contradict >= 10` and
  `learning.Confidence(support, contradict) > 0.5`. Re-checked after every
  item, cap `N = 400` items.
- **R1 (fixed pre-registered sample, no peeking)**: one-sided Welch t-test of
  `H0: mu_in - mu_out <= 0` on net `NetR` (direction-adjusted). Decision is
  made once when at least `N_in = 50` in-condition and `N_out = 200`
  out-of-condition episodes have arrived (`n = 250` total), or at `N = 400`
  if the world ends with fewer. Promote iff the one-sided p-value
  `<= alpha = 0.05` AND, for enter-type lessons, the in-condition one-sided
  mean `> 0` t-test p-value `<= 0.05`. No decisions before the fixed sample is
  complete. Sample sizes `N_in = 50`, `N_out = 200`, `alpha = 0.05`.
- **R2 (R1 plus sequential alpha spending, peeking allowed)**: same Welch test
  at pre-registered looks after `n = 100, 150, 200, 250, 300, 350, 400` total
  episodes, subject to minimum `N_in = 20`, `N_out = 40` at a look. Spending
  function: Lan-DeMets O'Brien-Fleming-like one-sided
  `alpha(t) = erfc(1.959964 / sqrt(2 * t))` with `t = n / 400`; at a look
  promote iff the one-sided p-value `<= alpha(t_n) - alpha(t_prev)` AND, for
  enter-type lessons, the in-condition one-sided mean `> 0` t-test p-value is
  `<=` the same incremental threshold. The cumulative spend reaches
  `alpha = 0.05` at `n = 400`. Owner answer 5: Lan-DeMets OBF-type spending is
  approved. The incremental alpha per look is conservative (strictly smaller
  than the cumulative boundary `alpha(t_n)`; e.g. at `n=250`, incremental
  0.00759 versus cumulative 0.01317) and is documented as such in the report.
- **R3 (R1 plus Benjamini-Hochberg)**: use R1's fixed-sample one-sided p-value.
  At decision time compute `M` = the number of distinct candidate ids within the
  same experiment and rule family in the current run (approved change 4).
  Synthetic candidates from other experiments never enter the family. Apply
  Benjamini-Hochberg at `q = 0.05` over the `M` candidates in that family;
  promote iff the BH rejection holds AND, for enter-type lessons, R1's
  in-condition mean `> 0` test passes at alpha 0.05. Candidate id is
  `(experiment id, variant, seed, world/lesson index)`; duplicate reruns of the
  same candidate id do not increase `M`. `docs/lab/trials.jsonl` remains the
  append-only audit log and is **not** an input to R3 or R4.
- **R4 (R3 plus two-window confirmation)**: R3 promotion is provisional until
  the same fixed-sample effect holds in two separate chronological windows.
  Owner answer 7: the strict variant is approved. Split the first 250 episodes
  by timestamp into two equal windows (first 125, last 125). Each window must
  have at least `N_in >= 20` and `N_out >= 40`; in each window the
  direction-adjusted `mu_in - mu_out > 0` and the one-sided Welch p-value
  `<= 0.05`; for enter-type lessons each window must also pass the in-condition
  mean `> 0` one-sided t-test at alpha 0.05. If either window has too few
  episodes or fails, do not promote.

## Exact metrics

For R0-R4 on every 001 variant and every 002 `k`:

1. `false_promotion_rate` at fixed decisions: R0 at `n in {10, 30, 50, 100}`;
   R1 and R3 and R4 at `n = 250`; R2 at each look up to `n = 400`. Both the
   difference-only pass rate and the combined promotion rate (difference plus
   enter-type in>0 gate) are reported; for enter-type lessons the in>0 test
   pass rate is reported separately as well.
2. `ever_promoted_rate` under re-checking through the rule's cap.
3. `detection_rate` on 002 for each `k` (control included), with clustered
   companion result as defined in 002; the difference-only, in>0-only and
   combined detection rates are reported separately.
4. `median_trades_to_detection` and `median_clusters_to_detection` for detected
   worlds.
5. Trade-off table rows: null false promotion versus 002 detection and median
   trades at each `k`, with the same seeds and with and without UTC-day
   clustering.
6. Trivial baseline rows (`random`, `always-enter`, `never-enter`) beside every
   table.
7. For R3/R4: record `M`, the BH rank threshold, and the `trials.jsonl` SHA-256
   used for the run's audit trail (the file is not an input to R3/R4).

## Pass/fail threshold

Approved by the owner with changes 1, 2, 3 and 4:

- **Null calibration gate** (per rule): on 001a and 001b (001c is BLOCKED and
  excluded from the gate), `false_promotion_rate` at the rule's fixed decision
  point and `ever_promoted_rate` each must satisfy **Wilson 95% lower bound
  `<= 0.05` AND Wilson upper bound `<= 0.065`**. For R0 every fixed `n` gate
  and ever[400] applies; for R2 the final look `n=400` / ever gate applies.
- **002 control gate**: `detection_rate` at `k = 0.0` must satisfy
  **Wilson 95% lower bound `<= 0.05` AND Wilson upper bound `<= 0.065`**.
- **002 detection gates**: at `k = 1.00` detection `>= 0.80`; at `k = 0.50`
  detection `>= 0.50`; at `k = 0.25` detection `>= 0.20`; detection
  non-decreasing in `k`. The median-trades `<= 100` gate at `k = 1.00`
  applies **only to R2** (approved change 3); for fixed-n rules R1, R3, R4 and
  for R0 the median is reported without gating. Median non-increasing across
  `k` where defined is likewise reported for all rules and gated only for R2.
- **Rule verdict**: a rule is `PASS` only if all gates hold for both 001 and
  002 with both unclustered and clustered metrics reported. R0 is included as
  the baseline; its expected null failure is reported, not hidden. 001c is
  BLOCKED and excluded; it does not block any other experiment.
- No rule is automatically selected. The report ends with one explicit
  one-line decision per rule and leaves v3 promotion to the owner.

## Sample sizes

- Identical to 001 and 002: 001a/001b use 2,000 lessons per master seed x 10
  seeds x 400 items = 20,000 lessons per variant; 001c is BLOCKED (no
  permutations are run); 002 uses 300 worlds per master seed at `k = 0`
  (3,000 worlds) and 100 per master seed at each of `k = 0.25, 0.50, 1.00`
  (1,000 worlds each, 6,000 world-k candidates total), shared across rules and
  paired across `k` by world index.
- Rule evaluation does not draw additional random numbers beyond the shared
  episode streams; only deterministic test computations differ between rules.

## Seeds

- Master seeds: `{3100, 3101, 3102, 3103, 3104, 3105, 3106, 3107, 3108, 3109}`.
- World and lesson streams use the same per-variant/per-world key scheme as
  001 and 002, with the 003 master seed as the seed component. A paired report
  also includes the exact 001/002 seed mapping so each row can be regenerated
  from the 001/002 commands.
- Per-seed valid worlds: 300 at `k = 0.0`, 100 at each other `k`; base paths
  are shared across `k` per world index with the planted mean added by `k`.

## Data description

- Reuses the 001 null worlds (fair, biased base rate; real-structure
  permutation 001c is BLOCKED) and the 002 planted-pattern synthetic candle
  worlds.
- `docs/lab/trials.jsonl` is an append-only audit log. It is **not** an input
  to R3/R4: the BH family is the distinct candidate ids within the same
  experiment and rule family in the current run. Rerunning the same candidate
  id does not increase `M`. The trials file is hashed into the report after the
  run for audit only.
- No exchange, network, LLM or new dependency is used.

## What would reject the hypothesis

- Every rule fails the null calibration gate or the 002 detection gates, so
  the claim that a rule can be both calibrated and sensitive is rejected.
- A rule passes 001 or 002 only when clustering is ignored and fails the
  clustered conclusion, or its R3/R4 result depends on hidden state not
  recorded in the current-run family.
- Experiment 000 fails for any reason.

The report must present failures as plainly as successes.

## Reproducibility

Every rule/variant/seeded run appends one line to `docs/lab/trials.jsonl`.
Reports include the exact command, seed, parameters, `M` count, BH rank
threshold, tables and threshold verdicts so every number can be regenerated.
