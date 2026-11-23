# 0007: Question: maintenance margin in the crash-stop distance

- Status: open question for the owner; no guard change until answered
- Card: #110 (T19-fix-2)
- Date: 2026-11-15
- Decided by: owner. This ADR records a proposal and the decisions needed.

## Context

The crash stop is the fallback protection for an entry that reaches the guard
without a stop. `guard::envelope::crash_stop` currently places the stop at
`fraction * entry / leverage` in ticks, with a ceiling division
(`crates/guard/src/envelope.rs:25-57`). That treats the liquidation distance as
`entry / leverage`, which is only the initial-margin distance.

For an isolated long, the exchange liquidates at approximately

```text
liq_price ≈ entry * (1 - 1 / leverage + maintenance_margin_rate)
```

so the true distance is `entry * (1 / leverage - maintenance_margin_rate)`.
The current formula ignores the maintenance margin and can place a "protective"
stop beyond the liquidation price, especially at high leverage. Issue #110
records the 20x and 125x examples.

The pieces already exist:

- `config::Envelope::maintenance_margin_rate()` is an optional owner-set value
  (`crates/config/src/envelope.rs:53,111-118,162-168`).
- `config/envelope.toml` does not set it today.
- The doctor fetches `/fapi/v1/leverageBracket`, reads the first bracket's
  `maintMarginRatio` for the symbol, and compares it with the owner value at
  six decimal places (`crates/exec/src/doctor.rs:186-198,263-301,461-497`).
- The doctor passes when the key is unset; it fails only when the owner value is
  set and the bracket is unreadable or mismatched
  (`crates/exec/src/doctor.rs:266-301`).

The crash stop is used in two places, so both are in scope:

- an entry that supplies no stop: `crates/guard/src/check.rs:240-247`;
- the upper bound for a `set_stop` management call:
  `crates/guard/src/check.rs:153-159`.

## Proposed integer formula

All values are integers. No float is used to compute a price or a quantity.

Let:

- `E` = entry price in ticks (`Price::ticks()`, positive `i64`);
- `L` = leverage (`u32`, positive);
- `F` = the crash-stop fraction in parts per million, floored:
  `F = floor(crash_stop_fraction_of_liq * 1_000_000)`, `0 < F <= 1_000_000`;
- `M` = the maintenance margin rate in parts per million, **ceiled**:
  `M = ceil(maintenance_margin_rate * 1_000_000)`, `0 < M < 1_000_000`.

The ceiling on `M` is deliberate: it makes the assumed liquidation distance
shorter, never longer. The floor on `F` and on the final distance makes the
stop closer to the entry, never farther.

Compute in `i128`:

```text
room_ppm = 1_000_000 - L * M
```

If `room_ppm <= 0`, there is no room between entry and liquidation; return
`None` and let the guard deny the unprotected entry.

Otherwise:

```text
numerator   = E * F * room_ppm
denominator = 1_000_000 * L * 1_000_000
distance    = floor(numerator / denominator)     // integer division, positive
```

If `distance <= 0`, return `None`; the stop would round onto the entry and is
not a usable protection.

Finally:

```text
long stop  = E - distance
short stop = E + distance
```

`room_ppm` is the ppm-scaled form of `L * (1 / L - M / 1_000_000)`. The
resulting `distance` is therefore the floored crash fraction of the true
liquidation distance, not of the initial-margin distance. The current helper
`fraction_ppm` rounds to nearest; this proposal needs an explicit floor/ceil
conversion for `F` and `M`, or an exact decimal path that proves the direction.

## Data source and cache policy

The proposal is that the owner sets `maintenance_margin_rate` in
`config/envelope.toml`, and the live gate verifies it against the exchange:

1. At startup or when `tetik-cli doctor` runs, fetch
   `/fapi/v1/leverageBracket` once, select the first bracket for `BTCUSDT`
   (`crates/exec/src/doctor.rs:461-487`), and compare its `maintMarginRatio`
   with the owner value at the approved precision.
2. The guard uses the immutable owner value loaded from `config/envelope.toml`.
   The guard performs no network read, so replay and live use the same number.
3. The exchange value is a gate, not a per-order input. It is not refreshed
   inside the run loop. A restart or a new doctor run is required after an
   exchange bracket change.
4. If the bracket cannot be read, the response is malformed, the symbol is
   absent, or the value differs from the owner value, the live gate stays
   closed. No unprotected entry is allowed on an unverified rate.

The alternative is to make the exchange bracket the authoritative source and
cache it in the guard. That would add a mutable, time-dependent value to a
currently pure guard check and would need a freshness policy. It is listed as
an owner decision below; this ADR does not choose it.

## Missing or mismatched bracket

- **Live gate:** closed. The process may not start live trading with an
  unverified maintenance-margin rate.
- **Unprotected entry:** denied, because a crash stop cannot be shown to be
  inside liquidation without `M`. The proposed stable clause is
  `maintenance_margin_unavailable` (naming is an owner decision). The absence
  must not be treated as `M = 0`.
- **Analysis:** unaffected; the agent can still read the dossier and plan.
- **Existing position:** the owner must decide whether `set_stop` remains
  allowed when `M` is missing. Denying it would conflict with ADR 0005's rule
  that protection and position management are unconditional. A conservative
  fallback is to allow only stops at least as tight as the current mmr-free
  crash bound, and to use the tighter mmr-aware bound when `M` is available.
- **Demo versus live:** the owner must decide whether a missing key blocks
  unprotected demo entries too, or only closes the live gate. The crash-stop
  arithmetic has the same problem in both environments.

## Consequences

- The crash stop moves closer to the entry whenever `M > 0`; at high leverage
  it can become very tight or disappear, in which case the entry is denied
  rather than protected by an unreachable stop.
- `set_stop`'s upper bound becomes tighter. A management stop that was legal
  under the old bound can be refused `stop_beyond_crash`.
- The doctor's `maintenance_margin_not_set` check currently passes. Making the
  key required would turn that into a blocking live-gate failure.
- The formula must be covered by a proptest that the stop is always inside the
  exchange liquidation price for every allowed leverage and rate, the 20x and
  125x cases from #110, and the no-room denial case.

## Owner decisions needed

1. Approve the formula and the rounding directions: `M` ceiled, `F` floored,
   final distance floored.
2. Choose the authoritative source: owner-set `config/envelope.toml` value
   verified by the doctor (proposed), or the exchange bracket cached by the
   guard.
3. Choose the precision and exact conversion for `M` (for example, six decimal
   places, ceiled) and whether the same precision is used for `F`.
4. Decide whether `maintenance_margin_rate` becomes required for all
   environments, only for live, or remains optional with unprotected entries
   denied when absent.
5. Decide what happens to `set_stop` and other management actions when `M` is
   missing or mismatched, given ADR 0005.
6. Decide the stable refusal clause for a missing rate and whether the doctor's
   unset-key check should fail or warn.
7. Authorize the exact files: `crates/guard/src/envelope.rs`,
   `crates/guard/src/check.rs`, `config/envelope.toml`, the doctor/gate
   comparison if it changes, and the guard tests. Any envelope value change
   remains owner-signed.
