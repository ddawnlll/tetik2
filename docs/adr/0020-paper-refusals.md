# 0020 — Exercise refusal paths at their owners

Accepted for offline and paper validation only. No exchange permissions change.

The former guard inventory failed unconditionally and CI excluded it. These Go fixtures exercise the actual dispatchers with fake exchanges and local data. Reference paths below are relative to crates/ in ddawnlll/tetik at 5a5428293081c7f8fe1c827316926e8d243c513a. They document source inspection. There is no claim of binary or wire equivalence.

| Reference | Cases | Go tests |
| --- | --- | --- |
| agent/src/tools/action.rs 1106, 1713–1731, 1971, 2274 | account_unavailable, preflight_required, thesis_required, thesis_unanswered, client_id_invalid, qty_exceeds_position | runtime TestRustPaperRefusals |
| agent/src/tools/preflight.rs 162–167, 300, 362–395 and tools/mod.rs 25 | state_version_required, stale_state_version, preflight_store_unavailable, level_id_required, level_unknown, dossier_unavailable | runtime TestRustPaperRefusals |
| exec/src/lib.rs 150 and sim_exchange.rs 330–353 | post_only_unsupported, post_only_rejected_5022 | execution TestMakerRequiresSupportAndActiveAcknowledgment, binance TestDemoRestartsWithUncertainEntry, replay TestPostOnlyReferenceCrossing |
| exec/src/protect.rs 110, 170–195 | position_unprotected, protection_deadline_slow | execution TestProtectionAlarmAndClose, runtime TestDemoEntrySlowExchange |
| ledger/src/episodes.rs 95–116, 210–224 | chased_entry | learning TestReviewPipelineFullLifecycleAndAppendOnlyTriggers |

Run with `go test -count=1 ./internal/{runtime,learning,execution,binance,replay}` in Bash. No credentials are needed.

BTC shadow entries bind level IDs, checked tick offsets and the book version to one dossier and one preflight. Cancellation requires the pending client ID. The Go tool schema is in prompts/trader_paper.md. Read-only lesson recall is independent of the account. Two warnings require a thesis addressing each code. Go uses opposing 15m and 1h directions and an absent target. Rust also uses an alignment percentage and a missing stop warning. A missing stop always denies entry here. The hourly multi-symbol AI allocator has a separate policy under ADR 0019.

The reference simulator reports -2010 on a crossing maker order. Equality rests. The adapter handles -5022 separately and preserves the lookup journal. Replay applies adverse stops first, limits exits to the open quantity and drops orphan exits. Go measures elapsed time from entry into fill protection including account discovery. A duration over two seconds latches a fault even if protection ultimately succeeds. Emergency cleanup still runs. A close attempt does not establish a flat account.

Chased entry is a retrospective cause tag. Store validated causes atomically with the review. No chase threshold is inferred from the open question in legacy ADR 0008.
