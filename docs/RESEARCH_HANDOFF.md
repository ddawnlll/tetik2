# Tetik2 Quantitative Research Handoff & Institutional Memory

**Last updated:** 2026-12-29 (Phase 4 — Autonomous AI Trader, Persistent Expert Registry, Causal SQLite Memory & Real-LLM `$100.00` Arena Complete)  
**Branch:** `feat/quant-architecture-and-safety-fixes` (PR #38)  
**Safety posture:** **ZERO live exchange writes.** `tetik core` remains disabled fail-closed. All verified modules operate strictly in offline lab, event-driven replay (`tetik ai-arena`), or public read-only forward paper mode (`tetik ai-paper`, `tetik micro100-paper`, `exchange_writes = 0`).

---

## 0A. Phase 4 Pivot: True Autonomous AI Trader, Dynamic Expert Registry & Real-LLM `$100.00` Arena

To align Tetik2 with its core vision—an autonomous, tool-using, experience-accumulating AI trader that dynamically orchestrates strategies rather than running one frozen formula—we built four modular Go packages (`internal/experts`, `internal/memory`, `internal/aitrader`, `internal/arena`) plus `tetik ai-arena` and `tetik ai-paper`:

1. **Dynamic Persistent Expert Registry (`internal/experts/`):**
   - Registers 9 independent strategy experts behind a unified `Expert` interface with continuous causal shadow-equity, Sharpe, drawdown, win-rate, and per-regime tracking (`bull_trend`, `bear_trend`, `range_chop`, `high_vol_shock`).
   - **23-Month Real Causal Shadow Leaderboard (`2025-01-01..2026-11-30`, 100 symbols, ADV-taker):**
     - `kyle_slow_mn` (`active`): **`$100 -> $6,480.95` (`+6,381%`, Sh `+3.13`, DD `36.2%`)**
     - `rs_leaders_mom` (`experimental`, **NEW**): **`$100 -> $2,084.81` (`+1,985%`, Sh `+2.03`, DD `45.8%`)**
     - `kyle_fast_72h` (`watch`, `>=$400`): **`$100 -> $818.48` (`+718%`, Sh `+2.82`, DD `42.5%`)**
     - `broad_trend_60` (`active`): **`$100 -> $210.37` (`+110%`, Sh `+1.90`, DD `55.6%`)**
     - `funding_crowd_fade` (`experimental`): `$43.27` (`-56.7%`, Sh `+0.34`, DD `86.6%`)
     - `range_mean_revert` (`falsified` control): `$3.31` (`-96.7%`, Sh `+0.18`)
     - `low_vol_defensive` (`watch`): `$1.12` (`-98.9%`, Sh `-1.47`)
   - **Online Dynamic Mathematical MoE (`DynamicMathMoEWeights`):** Smooth Bayesian Sharpe shrinkage across Top-3 non-falsified, capital-eligible experts with online pruning of negative experimental sleeves (`>= 60` steps, `Sharpe < 0`).
2. **Persistent Causal AI Memory (`internal/memory/`):**
   - SQLite WAL database pre-seeded with 13 durable Phase 1–3 research knowledge entries (`verified_edge`, `capital_physics`, `risk_rule`, `falsified`).
   - Tracks `trade_episodes` (strictly causal `resolved_ms <= asOfMS`), append-only `reflections`, evolving `playbook_notes`, and append-only `strategy_hypotheses`.
3. **Tool-Using Autonomous AI Traders (`internal/aitrader/`):**
   - Gives **DeepSeek V4.1 Flash (`high`)**, **Muse Ember 1.1 Max (`max`)**, and **Hierarchical AI Council** (DeepSeek Strategist + Muse Risk Skeptic) 14 live tools (`get_portfolio_state`, `get_market_overview`, `scan_symbols`, `inspect_symbol`, `get_expert_catalog`, `get_expert_leaderboard`, `get_expert_signal_detail`, `search_knowledge`, `recall_memory`, `simulate_allocation`, `record_reflection`, `update_playbook`, `propose_hypothesis`, `commit_portfolio_decision`).
   - Preserves `reasoning_content` across multi-turn tool loops; tracks **real OpenCode Go gateway billing (`usage.opencode.list_cost`, `allowance`)** separately from pure trading equity (`EquityGrossOfLLMUSD` vs `EquityNetOfLLMUSD`). Hard capital/leverage/MIN_NOTIONAL/stop/liquidation limits stay strictly outside LLM authority in Go.

### 0A.1 Deterministic Benchmarks (`real_llm_used = false`, Exact `$100.00` Start, ADV-Taker)

| Window | `algo_optslow_baseline` | **`dynamic_math_moe`** | Key Finding |
| --- | ---: | ---: | --- |
| **23m (`2025-01..2026-11`)** | `$641.25` (Sh `2.78`, DD `16.5%`, `195` stops) | **`$693.25` (Sh `3.27`, DD `17.2%`, `181` stops)** | **`+$51.99` & `+0.49` Sharpe!** Auto-promoted `rs_leaders_mom` & `kyle_fast_72h` after `$400+` |
| **HO 2026 (`2026-01..2026-11`, Fresh `$100`)** | `$125.28` (Sh `1.01`, DD `22.2%`, `85` stops) | `$112.19` (Sh `0.59`, **DD `21.4%`, `56` stops**) | Lower DD & 34% fewer stop-outs |
| **53m (`2022-07..2026-11`, Fresh `$100`)** | `$217.17` (DD `22.2%`, `183` stops, latched) | **`$219.63`** (DD `22.4%`, **`126` stops**, latched) | 31% fewer stop-outs; both safely latched at 22% hard DD cap |

### 0A.2 REAL-LLM Event-Driven Arena (`real_llm_used = true`, `2026-08-01..2026-11-30`, Exact `$100.00` Start, Maker Mode)

**15/15 wakes succeeded with `llm_fallbacks = 0` (`129` real API calls total, `< $0.10` real billed cost total!):**

| Architecture | Type | End Net `$` | Gross-of-LLM `$` | Alpha vs Algo | Sharpe | MaxDD `%` / `$` | Cash% | Calls / Real Cost `$` / Fallbacks |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| **`dynamic_math_moe`** | Deterministic | **`$106.07`** | `$106.07` | **`+$0.82`** | `0.51` | `13.59%` / `$14.24` | `5.7%` | `0` / `$0.0000` / `0` |
| **`algo_optslow_baseline`** | Deterministic | **`$105.25`** | `$105.25` | `—` | **`0.60`** | `19.91%` / `$24.32` | `15.6%` | `0` / `$0.0000` / `0` |
| `ai_hybrid_council` *(DS+Muse)* | **REAL LLM** | `$91.28` | `$91.35` | `-$13.91` | `-1.02` | **`12.15%` / `$12.63`** | `14.8%` | `76` / **`$0.0645`** / `0` |
| `ai_muse_manager` *(Max)* | **REAL LLM** | `$89.74` | `$89.75` | `-$15.50` | `-1.87` | `15.95%` / `$16.56` | `75.4%` | `31` / **`$0.0111`** / `0` |
| `ai_deepseek_manager` *(High)* | **REAL LLM** | `$89.14` | `$89.16` | `-$16.09` | `-2.06` | `14.43%` / `$14.78` | `68.9%` | `22` / **`$0.0180`** / `0` |

- **Honest Scientific Insights from Real-LLM Run:**
  1. **Event-driven LLM token cost is tiny — NOT the blocker:** Real DeepSeek cost **`$0.0180`** (5 wakes, `22` calls), real Muse cost **`$0.0111`** (5 wakes, `31` calls), and real Council cost **`$0.0645`** (5 wakes, `76` calls) — `~$0.05–$0.20/mo`, NOT `$5–$60/mo`!
  2. **Decision Alpha & Behavioral Biases are the real gap:** All 3 AI arms avoided `broad_trend_60` (anchoring on `AntiRegimes: ["range_chop"]`), tightened stops (`10–12%` by Muse, contradicting Phase 3 knowledge), raised cash to `40–50%` during the August pullback, exhausted `max-wakes=5` on `08-05..08-16`, and missed the Sep–Nov rebound.
  3. **Genuine Downside Control & Autonomous Research:** `ai_hybrid_council` achieved the **lowest MaxDD (`12.15%`) of all 5 arms**, while DeepSeek autonomously **discovered the `simulate_allocation` vs realized T1 book discrepancy** (`1.404x` intended vs `0.746x` realized), saved **8 concrete playbook notes**, and queued a **falsifiable volatility-capped `kyle_slow_mn` hypothesis** (`>250%` ann vol / `>+100bp/7d` funding pre-filter).

### 0A.3 Commands (`exchange_writes = 0`)

```sh
# Deterministic 23-month comparison (Algo vs DynamicMathMoE):
go run ./cmd/tetik ai-arena --use-llm=false --start 2025-01-01 --end 2026-11-30 --max-symbols 100 --deepseek=false --muse=false --council=false

# Real-LLM event-driven $100.00 arena (requires OPENCODE_GO_API_KEY in env):
go run ./cmd/tetik ai-arena --use-llm=true --start 2026-08-01 --end 2026-11-30 --max-symbols 80 --wake-hours 504 --max-wakes 5 --maker=true

# Real-time public read-only $100.00 forward paper arena (zero live writes):
go run ./cmd/tetik ai-paper --once --dir var/ai-paper --top-k 40 --use-llm=false
```

---

---

## 0. Phase 3 Mission Pivot: Exact `$100.00 USDT` Starting Capital (Primary Architecture)

Starting in Phase 3, Tetik2's primary mission was redesigned from the ground up around **exact `$100.00 USDT` real starting capital** (never scaling down large-account results). Every backtest below begins at **exact `$100.00 USDT`**, enforces live Binance `fapi/v1/exchangeInfo` (`MIN_NOTIONAL` `$5 / $20 / $50`, `minQty`, `stepSize`) rejecting illegal orders, charges **ADV-tiered taker spread+slippage (`7–25 bps/side`)** or **realistic OHLC trade-through passive maker (`Bin_Maker +2bp`, `Hybrid_MkTkr`, `HL_Maker -2bp`)**, models **intra-bar `High`/`Low` hard stop-loss (`20%` + `15 bp` stop slippage)**, enforces **1.0% Maintenance Margin cross-margin liquidation & bankruptcy (`< $5` = bankrupt)**, deducts real **LLM API dollar costs**, and runs **3,000-path 7-day block-bootstrap 12-month Ruin Monte Carlo (`P(min < $25)` & `P(DD > 30%)`)**.

### 0.1 Structural Physics of a `$100.00 USDT` Account (Advantages vs. Disadvantages)

- **Genuine `$100` Advantages:**
  1. **Zero Market Impact in Mid/Small-Cap Perps (`$1M–$25M/day ADV`):** `$11–$25` clip sizes can enter/exit top-of-book passively without moving the quote or leaking inventory.
  2. **100% USDT Cash Optionality:** Unlike institutional mandates, a `$100` wallet can go 100% flat in USDT with zero friction during dead-dispersion or BTC crash-shock regimes (`MICRO100_1_CashOpt_DispKyle` sits `18–31%` in cash).
  3. **Organic Capital-Tier Compounding:** Position count and eligible universe scale automatically with equity (`T1 $100: 7–8L + 7–8S`, `$5` alts only -> `T2 $200: 14–18/side`, unlocks `$20` ETH -> `T3 $400: 22L+22S`, unlocks `$50` BTC and optional Multi-Speed `72h` sleeve -> `T4/T5 $800/$1,500+`).
- **Structural `$100` Disadvantages (Empirically Proven):**
  1. **Exchange Minimums Exclude BTC/ETH & Starve Naive 50–80 Position Portfolios:** Unmodified `B0_OldFull80` suffers `61.8%–71.4%` order rejections at `$100`.
  2. **Small-Basket Concentration Noise Trap (2026 Holdout Discovery):** Fast `72h` flow with `12h` rebalancing (`MICRO100_3_MultiSpd_MetaMoE`) compounded `$100 -> $1,320.04` (`BinMk`) / `$2,441.75` (`HLMk`) over 53m — **gaining `+47.4%` (`$895.77 -> $1,320.04`) in 2026** once equity had grown to `$896` (`30–38` diversified positions). **YET starting cold at `$100.00` in Jan 2026 (`5.0` positions only)**, the exact same fast sleeve was whipsawed down to `$67.22` (`DD 48.0%`, `8m` losing streak)! **Rule enforced in Go (`internal/moe/micro100.go`):** Keep `T1–T2 ($100–$399)` strictly on **Slow Multi-Horizon (`7d/14d/30d`) 24h-rebalanced**; unlock `72h` Multi-Speed ONLY at `T3+ (>= $400)`.
  3. **Fixed Dollar LLM Cost Ruin Trap:** On `$100.00`, even `$5.00/mo` (`16c/day`) in LLM API calls is a `-60%/yr` guaranteed drag that drives the account to **`$0.00` bankrupt** during its first flat stretch; `$60/mo` bankrupts `$100` in `< 2` months! Only **`$0.00/mo` pure deterministic Go quant** (or `<= $0.50/mo` ultra-sparse event-only veto) survives.
  4. **Cannot Exclude Large-Cap Leaders & Cannot Use Tight `5–8%` Stops:** Restricting the universe to `$500k–$25M` mid/small caps failed IS (`$74.31–$78.12`, `DD 38–42%`) because cross-sectional Kyle needs liquid leader longs vs weak alt shorts. Tight `5–8%` directional stops got wick-shredded (`$53–$70`, `DD 41–52%`), whereas `20%` catastrophic intra-bar squeeze stops + causal 20–22% vol-targeting + smooth DD scaling + `$7` pre-trade compaction achieved `0` liquidations and `0.0%` ruin.

### 0.2 Audited Exact `$100.00 USDT` Validation Matrix (Every Split Starts at Exact `$100.00`)

| Candidate & Execution | IS 30m (`22–24`) | OOS-1 12m (`2025` Fresh `$100`) | Untouched HO 11m (`2026` Fresh `$100`) | Full 53m (`$100 -> $X`) | Full 53m Mo% / Sh | Max DD `%` / `$` | Min Eq `$` / LoseMo | Rej% / Cash% | Liq / MC Ruin% |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| **`MICRO100_2_OptSlow_MetaMoE` (Recommended `$100` Core)** `ADV_Taker` | `$244.06` | `$206.48` (`+6.23%/m`) | **`$103.92`** (`+0.35%/m`) | **`$711.95`** | `+3.77%` / `1.80` | `20.8%` / `$138.72` | `$97.05` / `3m` | `17.2%` / `0.2%` | `0` / `0.0%` |
| `MICRO100_2_OptSlow_MetaMoE` `Hybrid_MkTkr` | `$253.56` | `$210.02` (`+6.38%/m`) | **`$109.78`** (`+0.85%/m`) | **`$1,108.47`** | `+4.64%` / `2.10` | `22.4%` / `$138.92` | `$96.72` / `2m` | `16.2%` / `0.0%` | `0` / `0.0%` |
| `MICRO100_2_OptSlow_MetaMoE` `Bin_Maker(+2bp)` | `$246.94` | `$209.16` (`+6.34%/m`) | **`$135.07`** (`+2.77%/m`, Sh `1.17`) | **`$832.13`** | `+4.08%` / `1.93` | `21.4%` / `$149.47` | `$97.35` / `2m` | `16.9%` / `0.0%` | `0` / `0.0%` |
| `MICRO100_2_OptSlow_MetaMoE` `HL_Maker(-2bp)` | `$256.20` | `$214.34` (`+6.56%/m`) | **`$125.18`** (`+2.06%/m`) | **`$1,026.65`** | `+4.49%` / `2.08` | `20.4%` / `$134.54` | `$97.87` / `2m` | `17.1%` / `0.0%` | `0` / `0.0%` |
| **`MICRO100_1_CashOpt_DispKyle` (Cash-Optional Core)** `ADV_Taker` | `$217.89` | `$194.89` (`+5.72%/m`) | **`$115.13`** (`+1.29%/m`) | **`$336.78`** | `+2.32%` / `1.20` | `24.8%` / `$96.65` | `$95.55` / `3m` | `37.3%` / `27.0%` | `0` / `0.0%` |
| `MICRO100_1_CashOpt_DispKyle` `Hybrid_MkTkr` | `$331.60` | `$209.69` (`+6.36%/m`) | **`$131.03`** (`+2.49%/m`, Sh `1.10`) | **`$700.86`** | `+3.74%` / `1.85` | `20.8%` / `$157.88` | `$96.48` / `3m` | `31.4%` / `27.0%` | `0` / `0.0%` |
| `MICRO100_1_CashOpt_DispKyle` `Bin_Maker(+2bp)` | `$248.87` | `$164.59` (`+4.24%/m`) | **`$118.25`** (`+1.54%/m`) | **`$487.34`** | `+3.03%` / `1.52` | `19.7%` / `$92.00` | `$96.48` / `3m` | `35.9%` / `27.0%` | `0` / `0.0%` |
| `MICRO100_1_CashOpt_DispKyle` `HL_Maker(-2bp)` | `$302.67` | `$170.54` (`+4.55%/m`) | **`$129.99`** (`+2.41%/m`) | **`$719.62`** | `+3.79%` / `1.88` | `19.9%` / `$152.36` | `$96.66` / `3m` | `31.2%` / `27.0%` | `0` / `0.0%` |
| `MICRO100_3_MultiSpd_MetaMoE` *(Tier 3+ `$400+` Only!)* `Bin_Maker` | `$418.91` | `$216.11` (`+6.63%/m`) | `$67.22` *(fails cold `$100`!)* | **`$1,320.04`** | `+4.99%` / `2.18` | `20.4%` / `$322.38` | `$91.96` / `2m` | `16.7%` / `0.0%` | `0` / `0.0%` |
| `MICRO100_3_MultiSpd_MetaMoE` *(Tier 3+ `$400+` Only!)* `HL_Maker` | `$642.88` | `$260.95` (`+8.32%/m`) | `$111.58` (`+1.00%/m`) | **`$2,441.75`** | `+6.21%` / `2.57` | `18.1%` / `$510.47` | `$92.27` / `2m` | `12.9%` / `0.0%` | `0` / `0.0%` |
| `B0_OldFull80_At100` *(Auto-compacted in engine; 62–71% rej)* `ADV_Taker` | `$221.20` | `$392.82` (`+12.08%/m`) | `$114.77` (`+1.26%/m`) | `$1,201.60` | `+4.80%` / `1.97` | `23.1%` / `$156.32` | `$89.42` / `4m` | `61.8%` / `0.0%` | `0` / `0.0%` |

- **Exact 53m Dollar Attribution (`Start + Gross + Funding - Fees = End`, exact to `$0.01`):**
  - `MICRO100_2_OptSlow_MetaMoE (ADV_Taker)`: `$100.00 + $642.11 gross + $138.18 funding - $168.33 fees = $711.95` (12m MC Median `$153.6`, P05 `$102.9`, `P(DD>30%) = 1.3%`).
  - `MICRO100_2_OptSlow_MetaMoE (Hybrid_MkTkr)`: `$100.00 + $879.91 gross + $191.15 funding - $62.59 fees = $1,108.47` (12m MC Median `$170.9`, P05 `$110.2`, `P(DD>30%) = 0.8%`).
  - `MICRO100_1_CashOpt_DispKyle (Hybrid_MkTkr)`: `$100.00 + $477.64 gross + $183.63 funding - $60.42 fees = $700.86` (`27.0%` in 100% USDT cash, 12m MC Median `$155.5`, P05 `$104.2`, `P(DD>30%) = 1.2%`).
  - `MICRO100_3_MultiSpd_MetaMoE (Bin_Maker, Tier 3+ scale)`: `$100.00 + $1,100.31 gross + $275.88 funding - $156.15 fees = $1,320.04` (at `$0/mo` LLM) -> `$1,149.00` (`$0.50/mo` DeepSeek veto, `$26.88` paid) -> **`$0.00` BANKRUPT** (`$5.00/mo` active API, `$118.07` paid) -> **`$0.00` BANKRUPT** (`$60.00/mo` fixed sub, `$97.83` paid in `< 2m`).
- **Failed Phase 3 `$100` Hypotheses (Do Not Repeat):** Mid/small-cap-only exclusion of leaders (`M1A/M1C`: `$74–$78`, `DD 38–42%`); tight `5–8%` breakout stops (`M2A/M2B/M2C`: `$53–$70`, `DD 41–52%`); over-gated 7-condition 99%-cash LLM snipers (`LLM_Muse_M1/M2/M3`, `LLM_DS_M1/M2/M3`, `FundSniper`: `$83.73–$106.43`, `Sh -0.83..+0.26`); 72h fast flow on cold `< $400` accounts (`HO26 $65–$88`, `DD 30–49%`).

### 0.3 Real-Time `$100.00 USDT` Forward Paper Validator (`tetik micro100-paper`)

Implemented in `internal/moe/micro100.go`, `internal/runtime/micro100_paper.go`, `cmd/tetik/main.go`, and `cmd/lab/main.go` (`lab micro100-replay`). Runs 3 `$100.00`-native arms in parallel (`micro100_slow_moe`, `micro100_cashopt_moe`, and equity-adaptive `micro100_multispd_moe` which enforces Slow at `< $400` and unlocks `72h` Multi-Speed only at `>= $400`) on strictly closed live public Binance OHLC + real taker flow + funding + live `exchangeInfo`, with intra-bar `High`/`Low` hard stops, 1% MMR liquidation checks, optional `--llm-cost-day-usd` tracking, atomic state persistence, and **`exchange_writes = 0`**:

```sh
# Single live public read-only $100.00 USDT forward paper check (zero keys, zero writes):
go run ./cmd/tetik micro100-paper --once --dir var/micro100-paper --start-usd 100 --top-k 60

# Continuous hourly $100.00 USDT forward paper soak (restart-safe, ADV-tiered taker default; add --maker for VIP0 maker):
go run ./cmd/tetik micro100-paper --interval 1h --dir var/micro100-paper --start-usd 100 --top-k 60

# Offline deterministic replay & full CI:
go run ./cmd/lab micro100-replay --in snapshots.json
bash scripts/ci.sh
```

---

---

## 1. Executive Summary & Honest Return Frontier

Across two autonomous quantitative research phases covering **59 months (`2022-01`..`2026-11`)**, **249 survivorship-free Binance USDT-M perpetuals + Spot + exact funding + premium index (including 10 delisted contracts and ADR 0016 non-crypto exclusions)**, **16 Hyperliquid + 23 Bybit cross-venue historical funding/premium series (`2024-01`..`2026-11`)**, **43,080 hourly Deribit BTC & ETH DVOL bars**, **31 DeFiLlama causal daily protocol fee series**, and **110+ falsifiable experiments**, we established the following verifiable facts without relaxing risk ceilings (`MaxDD <= 20%`, hard gross leverage `<= 2.5x–3.0x`, `12%` daily loss breaker, zero lookahead):

1. **Prior Baseline Falsified:** The prior 15-major slow daily `TSMOM(20,60)` baseline (`B1_PREV_TSMOM15`) returned **`-4.5%` total (`-0.09%/mo`, `Sharpe 0.16`, `Max DD 62.7%`)** across the full 53-month window (`2022-07`..`2026-11`), losing money in 2022, 2023, and 2024 before catching the 2026 bear trend.
2. **Primary Structural Alpha Discovered & Holdout-Verified (`Kyle's Lambda Order Flow`):** Slow multi-horizon (`7d/14d/30d`) volume-normalized signed taker flow (`sum(2*TakerBuyQV - QV) / (Trail30dQV/720 * H)`) across dynamic Top-80 crypto perpetuals (`>= $5M/day ADV`), exact iterative `[1, beta]` dollar- and BTC-beta-neutralized (`Beta = 0.00`), survived:
   - Full 53m (`2022-07..2026-11`): **`+1,057.1%` (`+4.73%/mo` Taker 20bps / `+5.00%/mo` Maker, `Sharpe 2.14`, `DSR 0.980`, `95% CI [1.21, 2.99]`, 5/5 positive years)**;
   - `12h` execution delay (`2025 Sharpe 3.38`), `60 bps RT` nuclear costs (`2025 Sharpe 2.35`), broad symbol participation (`95/179` symbols profitable in 2025), and both long and short legs profitable.
   - **Capacity caveat:** Alpha concentrates in liquid mid-caps (Rank 31–80, `$5M–$25M/day ADV`, 2025 Sharpe `3.24`) while mega-cap Top-30 softens (`Sharpe 0.50–0.76`). Best suited for `$500–$2M` accounts, not `$500M` institutional books.
3. **Phase 1 Portfolio Champions (53 Months, 20bps Conservative Taker / Realistic Maker):**
   - `FINAL_2_PERP_ONLY_MoE_2.5x` (100% USD-M Futures: Kyle Flow MN + Broad Top-60 Trend, Hard Gross `<= 2.5x`): **`+468.7%` (`+3.33%/mo` Taker / `+3.88%/mo` Maker, `Sharpe 1.81 / 2.08`, `Max DD 14.6%`, `DSR 0.914`, 5/5 positive years)**; Untouched 2026 Holdout: `Sharpe 1.72` (40bp stress `1.26`, Maker `2.06`, `DD 9.8%` while BTC fell `-37.1%`).
   - `FINAL_4_UNIFIED_GROWTH_MoE_3.0x` (`30%` Two-Tier Cash-Carry + `50%` Kyle Flow MN + `20%` Broad Trend, Hard Gross `<= 3.0x`): **`+482.9%` (`+3.38%/mo` Taker / `+3.98%/mo` Maker, `Sharpe 2.10 / 2.44`, `Max DD 13.8%`, `DSR 0.977`, `95% CI [1.19, 2.97]`, 5/5 positive years)**; Untouched 2026 Holdout: `Sharpe 1.97` (40bp stress `1.45`, Maker `2.35`, `DD 6.4%`).
4. **Phase 2 Breakthroughs (Verified on Sealed OOS-1 `2025` & Untouched Holdout `2026`):**
   - **Realistic Passive Maker Execution (`OHLC trade-through + adverse selection`) Unlocks Multi-Speed (`72h`) Kyle Flow:** Under conservative `20bps` Taker, `72h` Kyle Flow (`12h` rebal) lagged (`Full 53m Sh 1.09, +2.38%/mo`; `HO 2026 Sh 0.64`). Under realistic passive limit execution with `1.5bp` trade-through and realized 1h adverse selection (`-2.1bp` to `-3.4bp`), **Binance VIP0 Maker (`+2bps`)** lifted it to `Full 53m Sh 1.84 (+4.32%/mo)` and `HO 2026 Sh 1.41 (+3.10%/mo)`, while **Hyperliquid Maker Rebate (`-2bps`)** lifted it to **`Full 53m Sh 2.42 (+5.85%/mo)`** and **`HO 2026 Sh 1.96 (+4.46%/mo)`** (corr to Slow Kyle `0.54–0.64`).
   - **Cross-Venue `Binance <-> Hyperliquid` Funding & Basis Arbitrage (`CV_BinHL_Slow72h`, 16 overlapping coins, exact `HL_prem - Bin_prem` basis MtM):** Positive in every split at realistic maker (`2 bps` net): `IS 2024 Sh 13.63 (+1.38%/mo, DD 0.3%)` -> `OOS-1 2025 Sh 5.29 (+0.26%/mo, DD 0.4%)` -> `HO 2026 Sh 3.70 (+0.08%/mo, DD 0.1%)` -> **`Full 35m Sh 7.98 (+0.59%/mo, +22.9% total, DD 0.4%, Corr to Kyle +0.03)`**. Crucially, spreads compressed dramatically from 2024 (`AvgLev 1.19x`) to 2026 (`0.17x`), making cross-venue arb **strictly Maker-only** (`Taker 12.5bps` collapsed to `Sh -0.13` in 2026).
   - **Phase 2 Next-Gen Portfolio (`P2_MultiSpeed_CV_3.0x` = Cross-Venue Arb + Multi-Speed Slow/72h Kyle + Broad Trend, Hard Gross `<= 3.0x`, smooth DD scaling):**
     - **Binance VIP0 Realistic Maker:** `OOS-1 2025 Sh 2.93 (+4.95%/mo, DD 8.6%)`, **`HO 2026 Sh 2.15 (+3.43%/mo, +45.0%, DD 9.5%)`**, `Full 35m Sh 2.29 (+3.56%/mo, +240.7%, DD 15.7%, DSR 0.912)` — outperforming every Phase 1 portfolio on both 2025 OOS-1 and 2026 Holdout.
     - **Hyperliquid `-2bp` Maker Rebate:** `OOS-1 2025 Sh 3.26 (+5.53%/mo, DD 8.2%)`, **`HO 2026 Sh 2.45 (+3.95%/mo, +53.1%, DD 8.8%, 95% CI [0.81, 4.11])`**, `Full 35m Sh 2.55 (+4.03%/mo, +298.3%, DD 14.7%, DSR 0.965)`.
   - **Deribit DVOL VRP Gate (`Z_VRP > 0.8`) Validated vs Unconditional Placebo:** Gating short high-idiosyncratic-vol / long low-idio-vol alts by Deribit BTC `DVOL - 14d Parkinson RV` beat the unconditional placebo by `+1.13` to `+2.83` Sharpe points in **all three splits** (`Full 53m Maker Sh +0.94 vs -0.79`, `OOS-1 2025 +1.95 vs -0.88`, `HO 2026 +0.12 vs -1.49`, `Corr to Kyle -0.04`). Kept as an optional low-DD stabilizer (`P2_5Pillar` cut `HO 2026 DD` to `5.5%`), not a primary return driver.
5. **Honest Frontier Assessment (`10%/mo` and `30–40%/mo`):**
   - Under hard non-relaxable risk ceilings (`MaxDD <= 20%`, hard gross leverage `<= 3.0x`, `12%` daily breaker, zero overfitting), the **empirically proven sustainable frontier is `+3.3% to +4.0%/month` geometric net** (`+48% to +60%/year`, `Sharpe 2.1–2.55`, `Max DD 13–15%`) with realistic maker execution, reaching **`+4.5% to +5.5%/month`** in high-dispersion years (`2025`).
   - **Sustainable `+10%/month` (`+214%/year`, Calmar `> 10`)** and **`+30–40%/month` (`+2,230%–5,570%/year`)** are **NOT achievable** under `<= 3.0x` gross leverage and `<= 20%` MaxDD with public OHLCV/funding/DVOL signals. Reaching `10%+/mo` without hidden blowup leverage requires infrastructure outside public 1h bars: sub-second co-located L2/L3 order-book market making, high-frequency statistical arbitrage with VIP/MM fee rebates, or proprietary event/options volatility desks.

---

## 2. Independent Return Math Audit & Reconciliation of Kyle Flow 2026 Discrepancy

In Phase 2, we independently audited every return identity (`prod(1 + r_m) - 1 == TotalRetPct` and `(1 + TotalRetPct)^(1/N) - 1 == MonthlyGeom`) and reconciled the apparent discrepancy on `FINAL_1_KYLE_MN_STANDALONE` in 2026 (`+32.83%` / `+2.61%/mo` standalone Holdout vs `+56.89%` / `+4.18%/mo` continuous 53m year-2026).

### 2.1 Minor Alignment Bug Caught & Fixed
- **Root cause:** `RunCashCarryTwoTier` appended the final day to `DailyReturns` without appending the final day's `EquityPoint` to `EquityCurveDaily`. Because `CARRY_2T` sorted first alphabetically in `RunFixedBudgetMoE` / `RunCausalMoEPortfolio`, the final day (`2026-11-30`, `2025-12-31`, `2024-12-31`) was omitted from the last month's `mEnd[mk]` while still compounded in total equity, creating a `~0.20 pp` drift on `FINAL_3` and `FINAL_4`.
- **Fix:** Appended the final `EquityPoint` in `RunCashCarryTwoTier` and selected the longest reference curve defensively. Post-fix identity drift dropped to `0.00–0.04 pp` across every single split (`<= 0.02%` relative rounding on 53-month compounded series).

### 2.2 Exact Reconciliation of `FINAL_1_KYLE_MN_STANDALONE` 2026 (`+32.83%` vs `+56.89%`)

| Variant | Window | Warm State? | DD Throttle | Total Ret | Monthly Geom | Sharpe | Max DD |
| --- | --- | --- | --- | ---: | ---: | ---: | ---: |
| `FINAL_1` Continuous 53m (Calendar 2026) | `2026-01-01..11-30` | Yes | ON | `+56.89%` | `+4.18%` | `2.00` | `13.6%` |
| `FINAL_1` Continuous 53m (Post-Embargo) | `2026-01-08..11-30` | Yes | ON | `+59.19%` | `+4.32%` | `2.09` | `12.3%` |
| `FINAL_1` Cold Standalone Holdout | `2026-01-08..11-30` | No | ON | `+32.83%` | `+2.61%` | `1.26` | `18.0%` |
| `FINAL_1` Cold Standalone Jan 01 | `2026-01-01..11-30` | No | ON | `+39.50%` | `+3.07%` | `1.45` | `18.3%` |
| `KYLE_MN` Continuous (DD Throttle OFF) | `2026-01-08..11-30` | Yes | OFF | `+59.22%` | `+4.32%` | `1.80` | `13.5%` |
| `KYLE_MN` Cold Standalone (DD Throttle OFF) | `2026-01-08..11-30` | No | OFF | `+54.84%` | `+4.05%` | `1.71` | `16.6%` |
| `FINAL_2_PERP_ONLY_MoE` Warm vs Cold | `2026-01-08..11-30` | Yes / No | ON | `+37.82% / +40.63%` | `+2.96% / +3.15%` | `1.72 / 1.72` | `9.9% / 9.8%` |
| `FINAL_4_UNIFIED_GROWTH` Warm vs Cold | `2026-01-08..11-30` | Yes / No | ON | `+38.36% / +40.88%` | `+3.00% / +3.17%` | `1.98 / 1.97` | `6.8% / 6.4%` |

- **Exact mechanism (`24.06 pp` gap):** No arithmetic error existed. The gap was caused by **start-date path dependence of the discrete step-function drawdown throttle (`8% -> 0.75x`, `12% -> 0.50x`, `18% -> 0.25x`)** combined with a cold 48h vol-targeting buffer:
  - In the continuous 53m run, `FINAL_1` entered January 2026 **already in an `-11.23%` drawdown from December 2025** (`0.75x` pre-throttled), limiting its Jan 8–31 loss to `-6.62%` and keeping it clear of the `0.25x` trap during the Feb–May recovery (`+2.60%, +3.64%, +2.44%, +14.28%`).
  - The cold-start standalone run began at `peak = 1.00` (un-throttled `1.00x` + initial entry fee + uncalibrated 48h vol buffer) directly into the January dip (`-11.58%`), triggering the hard `0.50x/0.25x` throttle trap across Feb–May (`+0.23%, -3.00%, +0.08%, +0.48%`). Once recovered in June, Sep–Nov converged to bit-exact equality (`+18.87%, +0.71%, +5.48%`).
  - Turning `DDThrottle=OFF` proves warm (`+59.22%`) and cold (`+54.84%`) converge to identical monthly returns from April onward (`4.38 pp` = one-time entry fee + 48h warmup). Diversified portfolios (`FINAL_2`, `FINAL_4`) kept DD `< 10%` and showed `< 2.8 pp` warm-vs-cold invariance.
- **Architectural fix adopted:** Phase 2 portfolios use **smooth linear drawdown scaling** (`6% DD -> 1.00x` ramping linearly to `18% DD -> 0.35x`) instead of hard cliffs.

---

## 3. Failed & Falsified Hypotheses Registry (Do Not Repeat)

Every rejected hypothesis below was empirically falsified on strict Discovery IS (`<= 2024-12-31`) or sealed OOS/Holdout splits with zero lookahead:

| Phase | Hypothesis / Mechanism | Empirical Result | Exact Failure Mechanism |
| --- | --- | --- | --- |
| P1 | 4h/6h/24h Cross-Sectional Residual Reversal | Gross 0bp Sharpe `-1.52 / -0.47` | **Wrong-signed even before fees**; crypto short-horizon flow is persistent, not mean-reverting |
| P1 | Spot-minus-Perp Taker Flow Lead | Gross 0bp Sharpe `-0.45` | Price discovery lives in perps; subtracting perp flow destroyed signal (summing Spot+Perp helped) |
| P1 | Perp Taker Flow Fade (`S18`) | Gross 0bp Sharpe `-1.08` | Aggressive perp flow is informed, not noise |
| P1 | BTC/ETH 2h–3h Lead-Lag Catchup | Gross 0bp Sharpe `-1.10` | Arbitraged within seconds/minutes; 1h bars only capture reversal |
| P1 | 18-Coin OI + Top-Trader vs Retail L/S (`2023–2024`) | Net 20bps Sharpe `-1.10` to `+0.37` | No stable cross-sectional net edge after costs |
| P1 | Low-Vol Quality / Lottery Pump Decay | Net 20bps Sharpe `-1.04` | Shorting high-vol alts without DVOL gating gets crushed in alt rallies |
| P1 | Prior 15-Major `TSMOM(20,60)` Baseline | Full 53m `-4.5%`, `DD 62.7%`, `Sh 0.16` | Concentrated 15-coin directional whipsaw lost `-46%` across 2022–2024 |
| P2 | Fast 24h Kyle Flow (`6h` rebal) on Binance VIP0 Maker | BinMaker Sharpe `-0.32`, Fee `+60%` | `+2bp` maker fee + `-3.5bp` 1h adverse selection kills ultra-fast rebalancing |
| P2 | 6h Basis Reversion on Binance VIP0 Maker | BinMaker Sharpe `-0.47`, Fee `+87.2%` | Only positive under `-2bp` HL rebate (`Sh +2.15`, rebate-dependent `-86.2%` fee) |
| P2 | Funding-Settlement Clock Avoidance (`00/08/16 UTC`) | Real Maker Sh `-0.96 / -0.55` vs `S+4h` Placebo `-1.50 / -0.71` | Negative in BOTH signs (`+D` & `-D`); adverse selection `-0.8` to `-10.8 bps`; already priced at 1h scale |
| P2 | Post-Listing Dilution Cohort LS (`PL1`, Age 3–45d) | Gross `-0.68`, Maker `-0.73`, Adv `-23.8 bps` | Long bottom tercile catches falling knives; passive quotes filled by toxic informed listing flow |
| P2 | Post-Listing Beta-Hedged Short (`PL3`, Age 7–90d) | IS `+0.75` (`DD 35%`), **HO 2026 `-2.30` (Adv `-44.6bp`)** | Squeeze tail variance + beta estimation error destroyed OOS holdout |
| P2 | Deribit DVOL VRP 8h Mom/Rev (`DV2`) & ETH/BTC Fade (`DV3A`) | Maker Sharpe `-0.89` / `-1.14` | DVOL is an implied-vol level, not directional order flow; 8h turnover (`0.97/d`) bled fees |
| P2 | 2-Factor PCA Residual Reversion (`DV4A`) | Maker Sharpe `-0.23`, `DD 54.8%` | Rotating factor-loading estimation error + `1.19/d` turnover |
| P2 | Orthogonalized Whale-Ticket Interaction (`MC1`, `trade_count`) | Gross `+0.98`, Taker `-0.61`, Maker `+0.32` | Positive gross signal too weak to beat turnover + `-2.6bp` adverse selection |
| P2 | Amihud Illiquidity Shock (`MC2`) | Maker Sharpe `-0.58` / `0.00` | No net alpha in either direction |
| P2 | DeFiLlama 48h-Lagged Protocol Fee Growth (`FD1`) | IS `+0.68`, OOS-1 `+0.53`, **HO 2026 `-1.53`** | Failed untouched 2026 holdout (`Full 53m Sh +0.31`) |

---

## 4. DeepSeek V4.1 Flash (`high`) vs Muse Ember 1.1 (`max`) — Empirical Benchmarks & Autonomous Quant Debate

### 4.1 Blinded Zero-Leakage Live Trading Benchmarks (2025 OOS-1, Anonymized)
- **Weekly MoE Risk Router (23 anonymized 2025 weeks):**
  - Quantitative Causal Risk-Parity: **`Sharpe +2.25`, `Max DD 1.32%`** (Winner)
  - DeepSeek V4.1 Flash (`high`): `Sharpe +1.73`, `Max DD 4.21%`, `5.12s/call`, `100%` valid JSON
  - Muse Ember 1.1 (`max`): `Sharpe +1.71`, `Max DD 3.42%`, `69.6%` win rate, `37.05s/call`, `100%` valid JSON
  - Equal-Weight Naive Baseline: `Sharpe +1.21`, `Max DD 5.81%`
- **Cross-Sectional Asset Picker (16 anonymized 10-asset 2025 snapshots, 24h net after 20bps):**
  - Quantitative Kyle Flow: **`+94.3 bps/snapshot` (`+15.09%` cumulative, `Sharpe +1.28`, `62.5%` win)**
  - DeepSeek V4.1 Flash (`high`): `-25.9 bps/snap` (`-4.14%`, `Sharpe -0.79`, `32.8s`)
  - Muse Ember 1.1 (`max`): `-44.7 bps/snap` (`-7.14%`, `Sharpe -0.98`, `34.2s`, `3` truncations)
- **Operational conclusion:** Do **NOT** use LLMs for direct cross-sectional asset picking. Use deterministic Go quant engines for asset selection and sizing; use DeepSeek/Muse for **offline autonomous hypothesis generation, adversarial peer review, failure post-mortems, and optional low-frequency risk governance**.

### 4.2 Phase 2 Autonomous 3-Round Quant Debate (`Round A -> Round B Peer Critique -> Round C Failure Learning`)
- **Round A (Independent Ideation):** Both models generated 5 orthogonal designs across Cross-Venue Arb, Funding-Settlement Microstructure, Post-Listing Dilution, Deribit DVOL/PCA, and Whale-Ticket Decomposition (`finish_reason=stop`, zero truncation at `max_tokens=24000`).
- **Round B (Adversarial Peer Review):**
  - Muse caught DeepSeek's `24h` cross-venue hold horizon bug (`5.5 bps` gross < basis noise), `1.5*sigma` cascade-only passive offset, and `$3 < $5` small-account min-notional bug.
  - DeepSeek caught Muse's isolated two-venue margin trap, internal `S-2h`/`S-1h` timing mismatch, and predicted that Muse's Long bottom-tercile leg in `PL1` would catch falling knives — **later proven 100% true empirically (`PL1 -0.73` vs `PL3 +0.75` on IS)**.
- **Round C (Empirical Failure Learning, IS-Only):** Both models independently rejected all post-listing, settlement-clock, PCA, and DVOL directional losers, identified the funding path-integral advantage of `72h` slow sticky cross-venue holding (`CV3`) over `24h` (`CV1`) and 3-venue Bybit churn (`CV4`), warned accurately that `74%` of 2024 CV3 profit came from high-funding months and would compress OOS (confirmed: `1.38%/mo` -> `0.26%/mo` -> `0.08%/mo`), and independently concluded sustainable return under `MaxDD <= 20%` and `Gross <= 3.0x` cannot reach `10%/mo` from public bar signals alone.

---

## 5. Real Small-Account Feasibility Matrix (`$20`, `$100`, `$500`, `$1,000`)

Simulated using live Binance `fapi/v1/exchangeInfo` (`216` panel perps at `$5 MIN_NOTIONAL`, `5` at `$20` [ETH/SOL/LINK/etc.], `1` at `$50` [BTC]) and exact `LOT_SIZE` (`minQty`, `stepSize`) floor quantization without relaxing risk limits:

| Capital | Unmodified Full-80 Kyle / Perp MoE | Capital-Adaptive Concentrated Variant | Cash-and-Carry (`Unified MoE`) | Honest Verdict |
| ---: | --- | --- | --- | --- |
| **`$20`** | `100.0%` orders rejected (`0.00x` lev, `$20 -> $20`) | `95–99%` rejected (`$20 -> $13.36`, `DD 41–44%`: first drawdown pushes `$7` leg below `$5 MIN_NOTIONAL` death spiral) | **Impossible** (`$6` budget < `$10` minimum paired Spot+Perp leg) | **INFEASIBLE** on Binance multi-symbol perps |
| **`$100`** | **SOLVED IN PHASE 3 (See Section 0):** Unmodified Full-80 still suffers `62–71%` order rejections, and cold `$100` fast-72h fails 2026 (`$67`). However, **`$100`-Native Optimal-Packed Slow MoE (`MICRO100_2_OptSlow_MetaMoE`)** & **Cash-Optional Slow (`MICRO100_1_CashOpt_DispKyle`)** with `$7` compaction, causal 20–22% vol-targeting, smooth DD scaling, and `20%` intra-bar squeeze stops cut rejections to `16–26%` (`0%` in live smoke), stay profitable across **IS + 2025 OOS-1 + untouched 2026 Holdout** on all 4 execution models (`$100 -> $712–$1,108` over 53m, `0` liquidations, `0.0%` MC ruin, `$0/mo` LLM cost required). | Cash-and-Carry (`Unified MoE`) remains impaired at `$100` (`$30` budget = 1–2 alt pairs, no BTC/ETH); unlock Spot+Perp carry & Multi-Speed `72h` only after compounding past `$400–$500`. | **VIABLE VIA PHASE 3 `MICRO100` ARCHITECTURE** (`tetik micro100-paper`) |
| **`$500`** | Perp-Only MoE Full53m `Sh 1.85 (+4.55%/mo, DD 20.0%, 28% rej)` | **VIABLE:** Adaptive Kyle `HO26 Sh 2.41 (+4.73%/mo, DD 9.5%, 47 pos)`; Adaptive Perp MoE `HO26 Sh 1.67 (+3.17%/mo, DD 12.1%, 56 pos)` | Alt-only carry viable (`$150` budget = 5–8 alt pairs; BTC still excluded) | **MINIMUM VIABLE THRESHOLD** for Perp-Only MoE & Adaptive Kyle |
| **`$1,000`** | Clean (`7.5–15.5%` rej); Full53m Perp MoE `Sh 1.67 (+4.04%/mo, DD 20.3%)` | **VIABLE:** Adaptive Kyle `Full53m Sh 2.01 ($1k->$6.59k, 2.3% rej)`, `HO26 Sh 1.91 (DD 9.3%)`; Adaptive Perp MoE `HO26 Sh 1.73 (+3.28%/mo, DD 12.9%, 9.2% rej)` | Alt + ETH/SOL carry viable (`$300` budget; BTC needs `>=$1,500` for clean 30% carry sleeve) | **RECOMMENDED MINIMUM** for full multi-symbol paper -> future demo progression |

---

## 6. Production Go Modules & Multi-Symbol Forward Paper Comparator Runbook

All holdout-verified engines are implemented in idiomatic, race-checked, fail-closed Go under `internal/moe/`, `internal/runtime/`, `cmd/tetik/`, and `cmd/lab/`:

- `internal/moe/kyle_flow.go`: Holdout-verified slow multi-horizon (`7d/14d/30d`) Kyle's Lambda engine (`ComputeKyleFlowWeights`), exact iterative `[1, beta]` dollar- & BTC-beta-neutral projection, ADR 0016 `NonCryptoExcluded` filter, fail-closed on missing taker buy volume.
- `internal/moe/risk_parity.go`: Causal Risk-Parity / Fixed-Budget MoE allocator (`AllocateRiskParityMoE`, hard gross ceiling `<= 3.0x`, monotonic DD throttle + `20%` hard halt) and Two-Tier Spot+Perp Cash-and-Carry selector (`SelectCashCarryLegs`).
- `internal/moe/paper_comparator.go` + `internal/runtime/moe_paper.go`: **3-arm Multi-Symbol Forward Paper Trading Comparator (`tetik moe-paper`)** running:
  1. `kyle_standalone` (Hard Gross `<= 2.0x`)
  2. `perp_only_moe` (KyleFlow MN + Broad Top-60 Trend, Hard Gross `<= 2.5x`)
  3. `unified_growth_moe` (30% Two-Tier Carry + 50% KyleFlow MN + 20% Broad Trend, Hard Gross `<= 3.0x`)
  simultaneously on identical public closed 1h Binance Futures + Spot bars, live `exchangeInfo` `MIN_NOTIONAL` / `LOT_SIZE` quantization, exact funding settlements, `12%` daily loss breaker, restart-safe atomic persistence (`state.json`, `comparison.json`, `steps.jsonl`), and **`exchange_writes = 0`**.

### Running the Multi-Symbol Forward Paper Comparator (100% Public Read-Only)

```sh
# Single read-only step against live public Binance Futures + Spot data (zero API keys, zero writes):
go run ./cmd/tetik moe-paper --once --dir var/moe-paper --capital-usd 1000 --top-k 40 --cost-bps 10 --quantize=true

# Continuous hourly forward paper soak (restart-safe, resumes from var/moe-paper/state.json):
go run ./cmd/tetik moe-paper --interval 1h --dir var/moe-paper --capital-usd 1000 --top-k 40 --cost-bps 10 --quantize=true

# Offline deterministic replay & unit verification (zero network):
go run ./cmd/lab moe-paper-replay --in snapshots.json
bash scripts/ci.sh
```

---

## 7. Next Research & Engineering Frontier

1. **Multi-Month Forward Paper Soak:** Run `tetik moe-paper` continuously across `kyle_standalone`, `perp_only_moe`, and `unified_growth_moe` at `$500` and `$1,000` capital tiers to gather live forward slippage, funding accrual, and maker fill telemetry before any demo-exchange review.
2. **Productionizing Passive Maker Execution & Multi-Speed (`72h`) Kyle Flow:** Build a dedicated read-only WebSocket L2 top-of-book recorder (`bookTicker` + `aggTrade`) to validate live queue-position fill rates and exact maker-vs-taker slippage on `72h` + `SlowMH` Kyle Flow (which achieved `HO 2026 Sh 2.15–2.45` in bar-level maker simulation).
3. **Cross-Venue Public Feed Expansion (Read-Only):** Add a read-only Hyperliquid `meta` + `fundingHistory` observer alongside Binance in `tetik moe-paper` to live-track real-time `Binance <-> Hyperliquid` funding spreads and basis dispersion without committing exchange capital.
4. **Never Relax Guardrails:** Keep `tetik core` disabled fail-closed until multi-month forward paper evidence, separate risk-envelope ADR approval for multi-symbol perp trading, and explicit owner sign-off exist.
