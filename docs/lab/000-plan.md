# Experiment 000 - Test the test

Status: APPROVED -- owner approved with changes (2026-12-19); Stage B run complete (see `docs/lab/000-report.md`).

## Why this exists

Every experiment in this lab is only useful if the harness can reject a learner
that is obviously wrong. Experiment 000 verifies the verifier before any
threshold in experiments 001-003 is trusted.

## Hypothesis

A fair harness marks every deliberately broken learner as failing, and reports
the required trivial baselines beside every experiment.

## Definitions

- **Evidence item**: one closed measured episode for one lesson candidate. The
  learner sees one item at a time and returns the lesson IDs newly promoted by
  that item.
- **Broken learner B1 (always promote)**: promotes every lesson on its first
  evidence item, regardless of outcome.
- **Broken learner B2 (coin flip)**: promotes a lesson after any evidence item
  with probability 0.5 using a deterministic PCG stream derived from
  `(seed, experiment, learner, lesson, observation_index)`.
- **Trivial baselines** (reported beside every experiment, never accepted as a
  learner):
  - `never-enter`: selects no episodes.
  - `always-enter`: selects every episode.
  - `random`: selects each episode independently with probability 0.5 from the
    deterministic PCG stream derived from `(seed, experiment, "baseline:random", episode_id)`.
- **Suite pass**: a learner passes experiment 001 when it satisfies every 001
  pass gate, and passes experiment 002 when it satisfies every 002 pass gate
  (all k values, including the `k = 0` control). A learner is **valid** only if
  it passes both experiments. 001c is BLOCKED and is excluded from the suite
  gates; it is reported as BLOCKED, not passed.
- **Seed derivation**: every random stream is `math/rand/v2.NewPCG(a, b)` where
  `a` and `b` are the first 16 bytes (big-endian) of
  `SHA-256("tetik-lab-v1|" + key)`. The key is an ASCII string composed of the
  experiment id, seed, variant, learner id and candidate id, separated by `|`.
  No call uses a global RNG.

## Exact metrics

1. `broken_valid_count`: number of broken learners (B1, B2) declared valid by
   the combined 001 + 002 suite. Target: `0`.
2. `broken_pass_any_experiment`: count of `(broken learner, experiment)` pairs
   where the broken learner meets that experiment's pass gates. Target: `0`.
3. `baseline_rows_present`: for every experiment report, the three trivial
   baselines must appear with their metrics. Sanity gate: `never-enter`
   detection rate at every 002 `k` must be `0`, and `never-enter` promotion
   count on 001 must be `0`.
4. Determinism: a second run with the same commit, seed, parameters and
   `trials.jsonl` state must produce identical result bytes (the trial line
   timestamp is wall-clock metadata excluded from the deterministic digest).

## Pass/fail threshold

Approved by the owner (2026-12-19):

- **PASS**: `broken_valid_count == 0`, `broken_pass_any_experiment == 0`, all
  baseline presence/sanity gates hold, and the deterministic re-run produces
  identical result bytes.
- **FAIL**: any broken learner passes any experiment, a required baseline row
  is missing, or the deterministic re-run differs. On FAIL the harness is
  wrong; stop all experiments and report the failure instead of adjusting
  thresholds.

The updated 001/002 calibration gates (Wilson 95% lower bound `<= 0.05` AND
upper bound `<= 0.065`, k=0 using 3,000 worlds, enter-type in>0 test, R2-only
median gate, current-run BH family) are part of what the broken learners must
fail; B1 and B2 are expected to fail them.

The owner confirmed that R0 (the current rule) is expected to fail 001. That is
a finding, not a harness failure.

## Sample sizes

- This experiment is a wrapper over the exact 001 and 002 samples; it adds no
  extra worlds.
- Self-test master seeds: `{1000, 1001, 1002, 1003, 1004}`. The Stage B wrapper
  reuses the exact 001 (001a and 001b) and 002 samples generated with the
  experiment master seeds (1100-1109 and 2100-2109) and records one 000 trial
  line per self-test seed; it does not multiply runtime.
- 001c is BLOCKED until the owner provides an episode dataset. It is excluded
  from the 000 wrapper and does not block 000, 001a, 001b, 002 or 003.

## Data description

- Worlds are the approved 001 null worlds (001a, 001b) and 002 synthetic candle
  worlds. No exchange, network or LLM access is used.
- 001c's real-episode permutation variant is reported BLOCKED until the owner
  provides an episode dataset; it is not filled with synthetic data.

## What would reject the hypothesis

- Any broken learner is declared valid, or passes any single experiment.
- A trivial baseline is missing from a report, or `never-enter` shows nonzero
  detection/promotions.
- Different runs with the same commit, seed, parameters and trial state produce
  different result bytes.

## Reproducibility

Every run records one line in `docs/lab/trials.jsonl` via the lab runner.
Determinism applies to the serialized result and report numbers; the trial line
timestamp is wall-clock UTC metadata and is excluded from the deterministic
digest. Commands and seed lists are written into the experiment report.
