# ADR 0022: Advisory desk, public news and radar in the console

Status: **requested by the owner on 2026-12-31** ("run everything"). The choices below were made by the implementer and need the owner's review.

## Decision

1. `tetik desk` convenes after each 1h close (4h until 2027-01-01, changed because the owner found the desk too quiet; about $0.3 a day): structure, setup, flow and news answer separately, then the skeptic attacks the leading thesis. It writes `desks`, `board`, `verdicts` and model usage to the paper ledger.
2. The desk has **no authority**. It is a separate process without tools or exchange credentials. The Trader, the guard and the paper book do not read its result.
3. Code computes the decision. A lean needs two of the three directional analysts on one side, a skeptic who gives the thesis at least 0.5, and a news risk state other than `avoid`. Anything missing gives "Beklemede". The 0.5 limit is not calibrated.
4. An answer must match `verdict.json` and use level ids of the dossier. An invalid answer gets one correction. Every billed answer is charged to the shared budget, and the desk stops at budget pressure `slow`.
5. `tetik news-sync` archives four public RSS feeds as `rss:` sources in context mode. Headlines are untrusted: only the news analyst sees them, it may not give a direction, and its output is limited to `normal`, `elevated` or `avoid`.
6. `radar live` runs without its paper book and without the news flag. The console reads its report file (`--radar-report`) and may fetch public candles (`--market-data`). Both are read-only.

7. A scheduled review has no trigger. The setup analyst must mark it unknown instead of refusing a side because of it; before this, a lean needed structure and flow to agree every time. Order rules did not change.

## Not covered

- Telegram and X sources stay off. The configured channel has no public preview, and the others need an account.
- The source analyst is not called, because no audited external call exists.
- Radar scores are heuristic points, not probabilities. Research so far found no lasting edge.
