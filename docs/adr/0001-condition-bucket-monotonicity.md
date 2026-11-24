# ADR 0001: Condition bucket monotonicity (`Bad` must not be downgraded to `Medium`)

- Status: accepted (Go divergence from Rust `tetik@5a54282`)
- Date: 2026-11-24
- Affects: `internal/guard/condition.go`, `testdata/rust/refusals.json` (`condition_sleep_bad_scorecard_medium`)

## Context

In `ddawnlll/tetik` (`main` `5a54282`), `crates/guard/src/condition.rs:10-52` evaluates sleep deficit first and scorecard score second:

```rust
Some(slept) if slept < cfg.bad_sleep_minutes => {
    bucket = Condition::Bad;
    reasons.push("sleep_deficit".to_owned());
}
...
Some(passed) if passed < cfg.medium_scorecard_below => {
    bucket = Condition::Medium;
    reasons.push("scorecard_weak".to_owned());
}
```

When `slept_minutes < 240` (e.g. `180`, which sets `bucket = Condition::Bad`) AND `scorecard_passed` is in `[3, 4]` (e.g. `4`, which matches `< medium_scorecard_below`), Rust overwrites `Condition::Bad` with `Condition::Medium`. That weakens a hard entry block (0% size) into a 50% size reduction.

## Decision

Go `internal/guard/condition.go:43` (`bucket = max(bucket, Medium)`) is strictly safer and matches the module contract ("A worse bucket can only shrink or stop new entries").

1. Keep `testdata/rust/refusals.json` unedited (it faithfully records Rust's `medium` output for `condition_sleep_bad_scorecard_medium`).
2. Keep Go's monotonic `max(bucket, Medium)` behavior returning `Condition::Bad`.
3. Assert exact Rust parity for all other condition cases, and explicitly assert `Bad` (with ADR 0001 reference) for `condition_sleep_bad_scorecard_medium`.
