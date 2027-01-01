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
  const on = view.available && view.config !== undefined && view.wallet_micro_usdt !== undefined;
  const rules: AccountSummary = {
    name: 'Kural botu',
    about: 'Sabit kurallar, 20 coin, 1 saatlik mum',
    netMicro: on ? view.wallet_micro_usdt! - view.config!.start_micro_usdt : null,
    openMicro: on ? (view.unrealized_micro_usdt ?? null) : null,
    trades: on ? (view.stats?.trades ?? null) : null,
    wins: on ? (view.stats?.wins ?? null) : null,
    drawdownMicro: on ? (view.max_drawdown_micro_usdt ?? null) : null,
    open: on ? (view.positions?.length ?? null) : null,
  };
  const age = view.age_ms ?? 0;
  const problem = !on || age > STALE_MS || !!view.last_error;
  return {
    rows: [trader, rules],
    problem,
    status: !on
      ? 'Kural botu henüz ilk sonucunu yazmadı.'
      : age > STALE_MS
        ? `Kural botu ${formatAgeTR(age)} önce durdu.`
        : view.last_error
          ? 'Kural botu piyasa verisini alamıyor, yeni işlem açmıyor.'
          : `Kural botu çalışıyor. Şimdiye kadar ${view.signals ?? 0} sinyal buldu.`,
    note: 'Her saat başı 20 coini tarar; sinyal yoksa işlem açmaz. Geçmiş testte 2025–2026 kârlı, 2023–2025 zararlıydı. En az 20 işlem kapanmadan sonuç çıkarma.',
    lines: [
      ...(view.positions ?? []).map((p) => ({
        key: `o${p.symbol}${p.entry_ms}`,
        sym: base(p.symbol),
        title: `${base(p.symbol)} ${side(p.side)}, açık`,
        detail: `Giriş ${formatAltPrice(p.entry_e8 / 1e8)}, stop ${formatAltPrice(p.stop_e8 / 1e8)}, hedef ${formatAltPrice(p.target_e8 / 1e8)}`,
        pnlMicro: null,
      })),
      ...(view.trades ?? [])
        .slice(-5)
        .reverse()
        .map((t) => ({
          key: `c${t.symbol}${t.exit_ms}`,
          sym: base(t.symbol),
          title: `${base(t.symbol)} ${side(t.side)}, kapandı`,
          detail: `${formatDateTimeTR(t.exit_ms)}, ${REASONS[t.reason] ?? t.reason}`,
          pnlMicro: t.pnl_micro_usdt,
        })),
    ],
  };
}
