# Source specification inventory

Canonical original repository: [`ddawnlll/tetik`](https://github.com/ddawnlll/tetik) (private).

The files under `docs/legacy/` are **read-only snapshots** copied from the original repository at Git commit `5a5428293081c7f8fe1c827316926e8d243c513a`. They are not automatically current or authoritative if the old repository changes.

Prioritize:

1. `DESIGN.md` — overall product and architecture intent; includes superseded Rust-specific implementation plans.
2. `TASKS.md` and `ISSUES.md` — historical tasks, not evidence that everything passed.
3. `STATUS.md` — implementation and acceptance state later than the initial design.
4. `RADAR.md` — radar-specific logic and research.
5. `adr/*.md` — owner decisions and unresolved choices; open ADRs are not approvals.
6. `shadow/acceptance.md` — safety gates and validation expectations.
7. `runbook.md` — operational and systemd behaviors.
8. `config/envelope.toml` — original BTC-only risk envelope; reference only until a Go config parser and guard are validated.

For exact wire/database behavior, refer to the original Rust source and its tests; do not infer a contract from prose alone. Record intentional deviations in an ADR before implementing new live execution paths.

The Rust `README.md` has stale early-phase skeleton language; do not treat it as current implementation status.
