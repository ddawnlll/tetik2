// The two 100 USDT paper accounts side by side: the Trader's ledger and the rule book of /api/strategy.

import type { ApiEpisodeRow } from './api';
import { formatAgeTR, formatAltPrice, formatDateTimeTR } from '../lib/format';

interface ApiStrategyPosition {
  symbol: string;
  side: string;
  entry_ms: number;
  entry_e8: number;
  stop_e8: number;
  target_e8: number;
}

export interface ApiStrategyView {
  available: boolean;
  age_ms?: number;
  last_error?: string;
  config?: { start_micro_usdt: number };
  wallet_micro_usdt?: number;
  max_drawdown_micro_usdt?: number;
  unrealized_micro_usdt?: number | null;
  signals?: number;
  stats?: { trades: number; wins: number };
  positions?: ApiStrategyPosition[];
  /** The second rule book: same signals, only with the trend. */
  trend?: ApiStrategyView;
  trades?: Array<ApiStrategyPosition & { exit_ms: number; pnl_micro_usdt: number; reason: string }>;
}

export interface AccountSummary {
  name: string;
  about: string;
  /** Closed trades only, fees and funding included. */
  netMicro: number | null;
  openMicro: number | null;
  trades: number | null;
  wins: number | null;
  drawdownMicro: number | null;
  open: number | null;
}

export interface AccountLine {
  key: string;
  sym: string;
  title: string;
  detail: string;
  pnlMicro: number | null;
}

export interface AccountsPanel {
  rows: readonly AccountSummary[];
  lines: readonly AccountLine[];
  status: string;
  problem: boolean;
  note: string;
}

const STALE_MS = 5 * 60_000;
const REASONS: Record<string, string> = { stop: 'stop', target: 'hedef', time: 'süre doldu' };
const side = (s: string) => (s === 'long' ? 'Long' : 'Short');
const base = (s: string) => s.replace(/USDT$/, '');

/** Net result, wins and largest fall of closed trades, oldest first. */
export function closedResult(pnls: readonly number[]) {
  let net = 0;
  let peak = 0;
  let drawdown = 0;
  let wins = 0;
  for (const p of pnls) {
    net += p;
    if (p > 0) wins++;
    peak = Math.max(peak, net);
    drawdown = Math.max(drawdown, peak - net);
  }
  return { net, wins, drawdown };
}

const isOn = (v: ApiStrategyView) => v.available && v.config !== undefined && v.wallet_micro_usdt !== undefined;

function bookSummary(view: ApiStrategyView, name: string, about: string): AccountSummary {
  const on = isOn(view);
  return {
    name,
    about,
    netMicro: on ? view.wallet_micro_usdt! - view.config!.start_micro_usdt : null,
    openMicro: on ? (view.unrealized_micro_usdt ?? null) : null,
    trades: on ? (view.stats?.trades ?? null) : null,
    wins: on ? (view.stats?.wins ?? null) : null,
    drawdownMicro: on ? (view.max_drawdown_micro_usdt ?? null) : null,
    open: on ? (view.positions?.length ?? null) : null,
  };
}

function bookStatus(view: ApiStrategyView, name: string): { text: string; problem: boolean } {
  const age = view.age_ms ?? 0;
  if (!isOn(view)) return { text: `${name} henüz ilk sonucunu yazmadı.`, problem: true };
  if (age > STALE_MS) return { text: `${name} ${formatAgeTR(age)} önce durdu.`, problem: true };
  if (view.last_error) return { text: `${name} piyasa verisini alamıyor, yeni işlem açmıyor.`, problem: true };
  return { text: `${name} çalışıyor. Şimdiye kadar ${view.signals ?? 0} sinyal buldu.`, problem: false };
}

function bookLines(view: ApiStrategyView, key: string, suffix: string): { at: number; line: AccountLine }[] {
  return [
    ...(view.positions ?? []).map((p) => ({
      at: Infinity,
      line: {
        key: `${key}o${p.symbol}${p.entry_ms}`,
        sym: base(p.symbol),
        title: `${base(p.symbol)} ${side(p.side)}, açık${suffix}`,
        detail: `Giriş ${formatAltPrice(p.entry_e8 / 1e8)}, stop ${formatAltPrice(p.stop_e8 / 1e8)}, hedef ${formatAltPrice(p.target_e8 / 1e8)}`,
        pnlMicro: null,
      },
    })),
    ...(view.trades ?? []).slice(-5).map((t) => ({
      at: t.exit_ms,
      line: {
        key: `${key}c${t.symbol}${t.exit_ms}`,
        sym: base(t.symbol),
        title: `${base(t.symbol)} ${side(t.side)}, kapandı${suffix}`,
        detail: `${formatDateTimeTR(t.exit_ms)}, ${REASONS[t.reason] ?? t.reason}`,
        pnlMicro: t.pnl_micro_usdt,
      },
    })),
  ];
}
export function buildAccounts(
  view: ApiStrategyView | null | undefined,
  episodes: readonly ApiEpisodeRow[] | null,
  traderOpenMicro: number | null,
  traderHasPosition: boolean | null,
  model: string,
): AccountsPanel | null {
  if (!view) return null;
  const closed = episodes
    ?.filter((e) => e.closed_at !== null)
    .sort((a, b) => a.closed_at! - b.closed_at!);
  // A missing result must not count as zero, and a full page may hide older trades.
  const known =
    closed && episodes!.length < 500 && closed.every((e) => e.net_micro_usdt !== null)
      ? closedResult(closed.map((e) => e.net_micro_usdt!))
      : null;
  const trader: AccountSummary = {
    name: 'Trader',
    about: `${model || 'Yapay zekâ modeli'}, yalnızca BTC`,
    netMicro: known?.net ?? null,
    openMicro: traderOpenMicro,
    trades: closed?.length ?? null,
    wins: known?.wins ?? null,
    drawdownMicro: known?.drawdown ?? null,
    open: traderHasPosition === null ? null : traderHasPosition ? 1 : 0,
  };
  const main = bookStatus(view, 'Kural botu');
  const trend = view.trend ? bookStatus(view.trend, 'Trend botu') : null;
  // A healthy pair needs one line; otherwise name the one with the problem.
  const shown = main.problem || !trend?.problem ? main : trend;
  return {
    rows: [
      trader,
      bookSummary(view, 'Kural botu', 'Sabit kurallar, 20 coin, 1 saatlik mum'),
      ...(view.trend ? [bookSummary(view.trend, 'Trend botu', 'Aynı sinyaller, yalnızca BTC trendi yönünde, hedef 5R')] : []),
    ],
    problem: shown.problem,
    status: shown.text,
    note: `Her saat başı 20 coini tarar; sinyal yoksa işlem açmaz. Geçmiş testte 2025–2026 kârlı, 2023–2025 zararlıydı.${view.trend ? ' Trend botu 2021–2026 testinde üç dönemde de artıdaydı, ama 2021–2023 kazancı sıfıra yakındı.' : ''} En az 20 işlem kapanmadan sonuç çıkarma.`,
    lines: [...bookLines(view, 'r', ''), ...(view.trend ? bookLines(view.trend, 't', ' (Trend botu)') : [])]
      .sort((x, y) => (x.at === y.at ? 0 : y.at - x.at))
      .map((x) => x.line),
  };
}
