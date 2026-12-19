# Experiment 003 - Candidate rules

Status: PROPOSED -- owner must approve. Do not run until approved.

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

- **R0 (current baseline)**: promote after any evidence item when
  `evidence = support + contradict >= 10` and
  `learning.Confidence(support, contradict) > 0.5`. Re-checked after every
  item, cap `N = 400` items.
- **R1 (fixed pre-registered sample, no peeking)**: one-sided Welch t-test of
  `H0: mu_in - mu_out <= 0` on net `NetR` (direction-adjusted). Decision is
  made once when at least `N_in = 50` in-condition and `N_out = 200`
  out-of-condition episodes have arrived (`n = 250` total), or at `N = 400`
  if the world ends with fewer. Promote iff the one-sided p-value
  `<= alpha = 0.05`. No decisions before the fixed sample is complete.
  PROPOSED sample sizes `N_in = 50`, `N_out = 200`, `alpha = 0.05`.
- **R2 (R1 plus sequential alpha spending, peeking allowed)**: same Welch test
  at pre-registered looks after `n = 100, 150, 200, 250, 300, 350, 400` total
  episodes, subject to minimum `N_in = 20`, `N_out = 40` at a look. Spending
  function: Lan-DeMets O'Brien-Fleming-like one-sided
  `alpha(t) = erfc(1.959964 / sqrt(2 * t))` with `t = n / 400`; at a look
  promote iff the one-sided p-value `<= alpha(t_n) - alpha(t_prev)`. The
  cumulative spend reaches `alpha = 0.05` at `n = 400`. PROPOSED.
- **R3 (R1 plus Benjamini-Hochberg)**: use R1's fixed-sample one-sided p-value.
  At promotion time compute `M`, the number of distinct candidate ids ever
  recorded in `docs/lab/trials.jsonl` up to the start of the current trial.
  Include the current candidate and all prior candidates with their recorded
  p-values (missing/incomplete p-values are treated as `1.0`). Sort the `M`
  p-values ascending; rank `r` passes if `p <= (r / M) * q` with PROPOSED
  `q = 0.05`. Candidate id is
  `(experiment id, variant, seed, world/lesson index)`; duplicate reruns of the
  same candidate id do not increase `M`. PROPOSED.
- **R4 (R3 plus two-window confirmation)**: R3 promotion is provisional until
  the same fixed-sample effect holds in two separate chronological windows.
  Split the first 250 episodes by timestamp into two equal windows (first 125,
  last 125). Each window must have at least `N_in >= 20` and `N_out >= 40`;
  in each window the direction-adjusted `mu_in - mu_out > 0` and the one-sided
  Welch p-value `<= 0.05`. If either window has too few episodes or fails,
  do not promote. PROPOSED.

## Exact metrics

For R0-R4 on every 001 variant and every 002 `k`:

1. `false_promotion_rate` at fixed decisions: R0 at `n in {10, 30, 50, 100}`;
   R1 and R3 at `n = 250`; R2 at each look up to `n = 400`; R4 at `n = 250`
   with both windows.
2. `ever_promoted_rate` under re-checking through the rule's cap.
3. `detection_rate` on 002 for each `k` (control included), with clustered
   companion result as defined in 002.
4. `median_trades_to_detection` and `median_clusters_to_detection` for detected
   worlds.
5. Trade-off table rows: null false promotion versus 002 detection and median
   trades at each `k`, with the same seeds and with and without UTC-day
   clustering.
6. Trivial baseline rows (`random`, `always-enter`, `never-enter`) beside every
   table.
7. For R3/R4: record `M`, the BH rank threshold, and the trials.jsonl SHA-256
   used for the run.

## Pass/fail threshold

PROPOSED -- owner must approve:

- **Null calibration gate** (per rule): on 001a, 001b and 001c (where not
  blocked), `false_promotion_rate <= 0.05` at the rule's fixed decision point
  and `ever_promoted_rate <= 0.05`, each with 95% Wilson upper bound `<= 0.065`.
- **002 control gate**: `detection_rate <= 0.05` at `k = 0.0` with Wilson
  upper bound `<= 0.065`.
- **002 detection gates**: at `k = 1.00` detection `>= 0.80` and median
  trades `<= 100`; at `k = 0.50` detection `>= 0.50`; at `k = 0.25` detection
  `>= 0.20`; detection non-decreasing in `k`.
- **Rule verdict**: a rule is `PASS` only if all gates hold for both 001 and
  002 with both unclustered and clustered metrics reported. R0 is included as
  the baseline; its expected null failure is reported, not hidden.
- No rule is automatically selected. The report ends with one explicit
  one-line decision per rule and leaves v3 promotion to the owner.

## Sample sizes

- Identical to 001 and 002: 001a/001b use 2,000 lessons per master seed x 10
  seeds; 001c uses 1,000 permutations per master seed x 10 seeds when data is
  available; 002 uses 1,000 worlds per `k` x 4 `k` values, shared across rules.
- Rule evaluation does not draw additional random numbers beyond the shared
  episode streams; only deterministic test computations differ between rules.

## Seeds

- Master seeds: PROPOSED `{3100, 3101, 3102, 3103, 3104, 3105, 3106, 3107, 3108, 3109}`.
- World and lesson streams use the same per-variant/per-world key scheme as
  001 and 002, with the 003 master seed as the seed component. A paired
  report also includes the exact 001/002 seed mapping so each 003 row can be
  regenerated from the 001/002 commands.

## Data description

- Reuses the 001 null worlds (fair, biased base rate, real-structure
  permutation) and the 002 planted-pattern synthetic candle worlds.
- Uses `docs/lab/trials.jsonl` only for R3/R4 multiple-testing counts. The
  trials file is append-only and is hashed into every report. Rerunning the
  same candidate id does not increase `M`, but the timestamp line still
  records the run.
- No exchange, network, LLM or new dependency is used.

## What would reject the hypothesis

- Every rule fails the null calibration gate or the 002 detection gates, so
  the claim that a rule can be both calibrated and sensitive is rejected.
- A rule passes 001 or 002 only when clustering is ignored and fails the
  clustered conclusion, or its R3/R4 result depends on hidden state not
  recorded in trials.jsonl.
- Experiment 000 fails for any reason.

The report must present failures as plainly as successes.

## Reproducibility

Every rule/variant/seeded run appends one line to `docs/lab/trials.jsonl`.
Reports include the exact command, seed, parameters, trials.jsonl hash, `M`
count, tables and threshold verdicts so every number can be regenerated.
