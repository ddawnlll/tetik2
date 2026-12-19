# Experiment 002 - Planted pattern

Status: PROPOSED -- owner must approve. Do not run until approved.

## Hypothesis

A learner with a useful rule detects a real planted edge in realistic 5-minute
candles, detects stronger edges more often and sooner, and does not detect the
`k = 0` control beyond the approved false-positive budget. The current rule's
behaviour is measured here as the baseline.

## Synthetic world (proposed specification)

- **Bars**: 5-minute candles, 4,000 bars per independent world before burn-in
  (500 bars discarded), so 3,500 usable bars per world.
- **Returns**: `r_t = mu_regime + sigma_t * z_t`, where `z_t` is a standardized
  Student-t variate with `df = 4` (unit variance, fat tails).
- **Volatility clustering**: GARCH(1,1) with `alpha = 0.08`, `beta = 0.90`,
  persistence 0.98. `omega` is set per regime so the unconditional variance
  equals the regime target variance. `sigma_0` is the regime unconditional
  standard deviation.
- **Regimes**: at least two Markov regimes, PROPOSED `{calm, stressed}` with
  5-minute log-return standard deviations `0.0015` and `0.0035`, drifts
  `+0.00002` and `-0.00003`, and per-bar switch probability `0.002`. Both
  regimes must appear in every world; worlds with fewer than 100 bars in either
  regime are rejected and regenerated with the next deterministic world index
  (the rejection is counted and reported).
- **Condition X**: an observable setup marker independent of past returns. On
  any eligible bar, X fires with probability `pX = 0.20`; after a fire the next
  `H = 6` bars are ineligible, so setups do not overlap. The marker is part of
  the synthetic data and is known to the world, not inferred by the learner.
- **Planted edge**: on bars where X fires, the next `H = 6` bars' log return
  has mean `+k * R_unit` added (via a deterministic planted component on the
  forward window, without changing the candle generation of the conditioning
  bar). `R_unit = 0.005` in log-return units (50 bps). Gross `k` values are
  PROPOSED `{0.0, 0.25, 0.50, 1.00}`; `k = 0.0` is the control.
- **Net return per episode**: `NetR = (log(close_{t+H}) - log(close_t)) / R_unit - c`,
  with round-trip fee-plus-slippage cost PROPOSED `c = 0.10` R (10 bps of
  notional at 50 bps R unit). The same cost is charged inside and outside the
  condition. Support for binary-evidence learners is `NetR > 0`.
- **Timestamps and clusters**: bars have synthetic UTC timestamps starting at
  2025-01-06T00:00:00Z in 5-minute steps. `cluster` is the UTC day index
  `floor(epoch_ms / 86_400_000)`. Same-day setups form one cluster.

## Exact metrics

For each `k` and each learner rule:

1. `detection_rate`: fraction of worlds where the lesson is ever promoted by
   evidence cap `N = 400` setups (or fewer if a world ends first).
2. `median_trades_to_detection`: median number of setup trades (evidence
   items) until first promotion, over detected worlds. Reported as `n/a` when
   detection rate is 0.
3. `median_clusters_to_detection`: median number of distinct UTC-day clusters
   containing evidence up to first promotion.
4. **Clustered companion result**: collapse each UTC day into one evidence item
   (support if the day's mean `NetR > 0`, otherwise contradict) and apply the
   same learner; report `clustered_detection_rate` and median day-clusters.
   Primary metrics use the unclustered per-trade stream (what the current code
   does); the clustered result is reported beside it for every row.
5. Trivial baseline rows (`random`, `always-enter`, `never-enter`) with
   detection rate and net-R summaries.

## Pass/fail threshold

PROPOSED -- owner must approve:

- **Control**: at `k = 0.0`, `detection_rate <= 0.05` with 95% Wilson upper
  bound `<= 0.065`.
- **Monotonicity**: `detection_rate` is non-decreasing in `k`, and
  `median_trades_to_detection` is non-increasing across `k` where defined.
- **Large edge**: at `k = 1.00`, `detection_rate >= 0.80` and
  `median_trades_to_detection <= 100`.
- **Medium edge**: at `k = 0.50`, `detection_rate >= 0.50`.
- **Small edge**: at `k = 0.25`, `detection_rate >= 0.20`.
- Baseline sanity: `never-enter` detection rate is 0 for every `k`.

A rule passes 002 only if all of the above hold, including the control and
baseline rows. The current rule R0 is measured against the same gates.

## Sample sizes

- PROPOSED 100 worlds per master seed, 10 master seeds, so 1,000 worlds per
  `k` (4,000 worlds total for the four `k` values).
- Worlds are shared across `k` for variance reduction: the same underlying
  price path seed is used for each world index across `k`, with the planted
  mean added by `k`. Results are reported both per `k` and paired across `k`.
- Rejected worlds (missing a regime) are counted; the runner advances the
  deterministic world index until 1,000 valid worlds exist, up to a cap of
  2,000 attempts, then fails the run as a data generation error.

## Seeds

- Master seeds: PROPOSED `{2100, 2101, 2102, 2103, 2104, 2105, 2106, 2107, 2108, 2109}`.
- Per-world stream key: `002|world|seed|world_index`.
- Per-baseline stream key: `002|baseline|seed|world_index|baseline_name`.
- Same seed and parameters must reproduce identical candles, episodes, metrics
  and report tables.

## Data description

- All candles are generated in-process by the lab `World` implementation using
  only the Go standard library. No exchange access, network, files or LLM calls
  occur.
- The world exposes the known ground truth: condition X membership, planted
  gross `k`, net episode returns, timestamps and UTC-day clusters.

## What would reject the hypothesis

- Any rule (including R0) promoting at `k = 0` above the control budget.
- A rule failing to detect `k = 1.00` at the approved rate/speed, or
  detection rates not ordered with edge size.
- A clustered result that reverses the detection conclusion for the large edge.
- Experiment 000 failing.

Report every failure plainly; do not tune parameters after seeing results.

## Reproducibility

Every run appends one line to `docs/lab/trials.jsonl`. Report tables include
the exact command, seed, parameters, and threshold verdict next to each number.
