# Experiment 002 - Planted pattern

Status: APPROVED -- owner approved with changes (2026-12-19); Stage B run complete (see `docs/lab/002-report.md`).

## Hypothesis

A learner with a useful rule detects a real planted edge in realistic 5-minute
candles, detects stronger edges more often and sooner, and does not detect the
`k = 0` control beyond the approved false-positive budget. The current rule's
behaviour is measured here as the baseline.

## Synthetic world (approved as proposed)

- **Bars**: 5-minute candles, 4,000 bars per independent world before burn-in
  (500 bars discarded), so 3,500 usable bars per world.
- **Returns**: `r_t = mu_regime + sigma_t * z_t`, where `z_t` is a standardized
  Student-t variate with `df = 4` (unit variance, fat tails).
- **Volatility clustering**: GARCH(1,1) with `alpha = 0.08`, `beta = 0.90`,
  persistence 0.98. `omega` is set per regime so the unconditional variance
  equals the regime target variance. `sigma_0` is the regime unconditional
  standard deviation.
- **Regimes**: at least two Markov regimes, `{calm, stressed}` with 5-minute
  log-return standard deviations `0.0015` and `0.0035`, drifts `+0.00002` and
  `-0.00003`, and per-bar switch probability `0.002`. Both regimes must appear
  in every world; worlds with fewer than 100 usable bars in either regime are
  rejected and regenerated with the next deterministic world index (the
  rejection is counted and reported).
- **Condition X**: an observable setup marker independent of past returns. On
  any eligible bar, X fires with probability `pX = 0.20`; after a fire the next
  `H = 6` bars are ineligible, so setups do not overlap. The marker is part of
  the synthetic data and is known to the world, not inferred by the learner.
- **Planted edge**: on bars where X fires, the next `H = 6` bars' log return
  has mean `+k * R_unit` added (via a deterministic planted component on the
  forward window, without changing the candle generation of the conditioning
  bar). `R_unit = 0.005` in log-return units (50 bps). Gross `k` values are
  `{0.0, 0.25, 0.50, 1.00}`; `k = 0.0` is the control.
- **Net return per episode**: `NetR = (log(close_{t+H}) - log(close_t)) / R_unit - c`,
  with round-trip fee-plus-slippage cost `c = 0.10` R (10 bps of notional at
  50 bps R unit). The same cost is charged inside and outside the condition.
  Support for binary-evidence learners is `NetR > 0`.
- **Timestamps and clusters**: bars have synthetic UTC timestamps starting at
  2025-01-06T00:00:00Z in 5-minute steps. `cluster` is the UTC day index
  `floor(epoch_ms / 86_400_000)`. Same-day setups form one cluster.
- **Stage B operational definition of the episode stream** (needed to execute
  the approved world consistently with R1-R4's in/out samples): usable bars are
  walked chronologically from bar index 500 in steps of `H+1 = 7` bars. At each
  decision bar, X fires with probability 0.20 (an in-condition episode);
  otherwise the bar is an out-of-condition comparison episode. Whichever the
  case, the next `H = 6` bars are ineligible, so episode windows never overlap
  and no out-of-condition window contains a planted bar. With base log returns
  over the next 6 bars, `NetR = (sum of base forward returns)/R_unit + inCondition*k - c`;
  `Support = NetR > 0`. The planted component is not fed back into GARCH, so
  the same base price path is shared across `k` per world index. Each world has
  500 possible episode slots; the first 400 are used (`N = 400`). The
  in-condition fraction is 0.20, matching R1's `N_in=50` / `N_out=200` at
  `n=250`.

## Exact metrics

For each `k` and each learner rule:

1. `detection_rate`: fraction of worlds where the lesson is ever promoted by
   evidence cap `N = 400` episodes (or fewer if a world ends first).
2. `median_trades_to_detection`: median number of setup trades (evidence
   items) until first promotion, over detected worlds. Reported as `n/a` when
   detection rate is 0.
3. `median_clusters_to_detection`: median number of distinct UTC-day clusters
   containing evidence up to first promotion.
4. **Clustered companion result**: collapse each UTC day of the capped episode
   stream into one evidence item (support if the day's mean `NetR > 0`,
   otherwise contradict) and apply the same learner; report
   `clustered_detection_rate` and median day-clusters. Primary metrics use the
   unclustered per-trade stream; the clustered result is reported beside it for
   every row.
5. Trivial baseline rows (`random`, `always-enter`, `never-enter`) with
   detection rate and net-R summaries.

## Pass/fail threshold

Approved by the owner with changes 1 and 3:

- **Control**: at `k = 0.0`, `detection_rate` satisfies
  **Wilson 95% lower bound `<= 0.05` AND Wilson upper bound `<= 0.065`**
  (replaces the point-estimate `<= 0.05` wording). The `k = 0` sample is
  3,000 worlds (300 × 10 seeds).
- **Monotonicity**: `detection_rate` is non-decreasing in `k`. The median
  `trades_to_detection` non-increasing across `k` where defined is reported for
  every rule and gated only for R2 (change 3).
- **Large edge**: at `k = 1.00`, `detection_rate >= 0.80`. The gate
  `median_trades_to_detection <= 100` applies **only to R2** (change 3). For
  fixed-n rules (R1, R3, R4) and R0 the median is reported but not gated.
- **Medium edge**: at `k = 0.50`, `detection_rate >= 0.50`.
- **Small edge**: at `k = 0.25`, `detection_rate >= 0.20`.
- **Baseline sanity**: `never-enter` detection rate is 0 for every `k`.
- Owner answers 4 and 8: world parameters and baseline definitions are
  approved as defined above.

A rule passes 002 only if all of the above hold, including the control and
baseline rows. The current rule R0 is measured against the same gates (but is
not gated on median trades, since the median gate applies only to R2).

## Sample sizes

- 10 master seeds. At `k = 0.0`: **300 worlds per master seed × 10 seeds =
  3,000 worlds** (approved change 1). At each of `k = 0.25, 0.50, 1.00`: 100
  worlds per master seed × 10 seeds = 1,000 worlds per `k`. Total 6,000 world-k
  candidates.
- Worlds are shared across `k` for variance reduction: for each seed, 300 valid
  base price paths are generated; `k = 0` uses all 300 and each `k > 0` uses the
  first 100. The same underlying price path is used for each world index across
  `k`, with the planted mean added by `k`. Results are reported per `k` and are
  paired across `k` by world index.
- Rejected worlds (fewer than 100 usable bars in either regime) are counted;
  the runner advances the deterministic world index until the required valid
  worlds exist, up to a cap of 2,000 attempts per 1,000 valid worlds (6,000
  attempts for the 3,000 valid `k = 0` worlds), then fails the run as a data
  generation error.
- **Clustered companion implementation note**: 3,500 usable bars at 5-minute
  steps span about 12.2 UTC days, so a day-collapsed stream has at most ~13
  items per world. Fixed-n rules R1-R4 require 250 episodes (and R4 window
  minima of 40 out-of-condition episodes), which cannot be reached on the
  clustered stream; their clustered detection is reported as 0 with the cause
  "insufficient day clusters" rather than being silently omitted. R0 and the
  baselines can decide on the day stream.

## Seeds

- Master seeds: `{2100, 2101, 2102, 2103, 2104, 2105, 2106, 2107, 2108, 2109}`.
- Per-world stream key: `002|world|seed|attempt_index`.
- Per-baseline stream key: `002|<seed>|baseline:random|w<world_index>|k<k_index>|e<episode_index>`
  (the approved tuple `(seed, experiment, "baseline:random", episode_id)`).
- Per-seed valid worlds: 300 at `k = 0.0` and 100 at each other `k` (indexed by
  valid-world order; rejected attempts do not consume a valid world index).
- Same seed and parameters must reproduce identical candles, episodes, metrics
  and report tables.

## Data description

- All candles are generated in-process by the lab `World` implementation using
  only the Go standard library. No exchange access, network, files or LLM calls
  occur.
- The world exposes the known ground truth: condition X membership, planted
  gross `k`, net episode returns, timestamps and UTC-day clusters.
- World rng draw order per base world: initial regime draw, then for each of
  4,000 bars a regime-switch draw (from bar 1), the standardized t(4) shock
  draws, then after burn-in the 500 episode-grid X-fire draws (p=0.20).

## What would reject the hypothesis

- Any rule (including R0) promoting at `k = 0` above the control budget.
- A rule failing to detect `k = 1.00` at the approved rate, or the R2-only
  median-trades gate failing for R2, or detection rates not ordered with edge
  size.
- A clustered result that reverses the detection conclusion for the large edge
  (reported explicitly; fixed-n rules are structurally unable to reach their
  sample on a ~13-day day-collapsed stream).
- Experiment 000 failing.

Report every failure plainly; do not tune parameters after seeing results.

## Reproducibility

Every run appends one line to `docs/lab/trials.jsonl`. Report tables include
the exact command, seed, parameters, and threshold verdict next to each number.
