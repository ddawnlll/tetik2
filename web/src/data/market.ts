// Radar report, public candles and news posts from the console, mapped for the screens.
// Candle prices become floats here for drawing and percentages only; they are never money.

import { formatAltPrice, formatPercent } from '../lib/format';
import { buildCandlePaths, type CandlePaths } from '../lib/svg';

export interface ApiRadarRow {
  candidate: {
    symbol: string;
    side: string;
    kind: string;
    phase: string;
    axes: { probability: number; direction: number; entry: number; executability: number; trap: number };
    total: number;
    state: string;
    reason: string;
    snapshot: {
      close: number;
      ret_1h_ppm: number;
      ret_4h_ppm: number;
      ret_24h_ppm: number;
      quote_volume_24h: number;
      funding_ppb?: number;
    };
  };
  plan?: { entry_e8: number; stop_e8: number; target_e8: number };
}

export interface ApiRadarView {
  available: boolean;
  at_ms?: number;
  age_ms?: number;
  scanned?: number;
  total?: number;
  candidates?: ApiRadarRow[];
}

export interface ApiCandles {
  symbol: string;
  interval: string;
  /** open time, open, high, low, close, quote volume */
  candles: Array<[number, string, string, string, string, string]>;
}

export interface ApiPostRow {
  source: string;
  id: string;
  at: number | null;
  text: string | null;
}

/** Two missed 15-minute scans. */
export const RADAR_STALE_MS = 35 * 60_000;

export const baseSymbol = (symbol: string): string => symbol.replace(/USDT$/, '');

const PHASES: Record<string, string> = {
  pre: 'Hareket öncesi',
  early: 'Erken',
  continuation: 'Devam',
  exhausted: 'Yorgun',
};
const KINDS: Record<string, string> = {
  listing: 'Yeni listeleme',
  squeeze: 'Sıkışma',
  news: 'Haber',
  organic: 'Hacimli trend',
  trap: 'Tuzak riski',
};
const STATES: Record<string, string> = {
  discovered: 'Bulundu',
  watching: 'İzleniyor',
  ready: 'Hazır',
  triggered: 'Tetiklendi',
  active: 'Açık',
  closed: 'Kapandı',
  expired: 'Süresi doldu',
  rejected: 'Elendi',
};
export const radarPhase = (v: string): string => PHASES[v] ?? v;
export const radarKind = (v: string): string => KINDS[v] ?? v;
export const radarState = (v: string): string => STATES[v] ?? v;

/** Parts per million as a percent text. */
export const percentPpm = (ppm: number): string => formatPercent(ppm / 10_000);

export interface MarketSummary {
  price: number;
  priceText: string;
  r1: number;
  r4: number;
  r24: number;
  volumeText: string;
  paths: CandlePaths;
}

/** Returns null unless there are enough valid candles for the last four hours. */
export function summarizeCandles(view: ApiCandles | null | undefined): MarketSummary | null {
  const rows = (view?.candles ?? []).map((r) => ({
    o: Number(r[1]),
    h: Number(r[2]),
    l: Number(r[3]),
    c: Number(r[4]),
    q: Number(r[5]),
  }));
  if (rows.length < 49 || rows.some((r) => !(r.l > 0 && r.h >= r.l && Number.isFinite(r.h) && r.o > 0 && r.c > 0))) {
    return null;
  }
  const last = rows[rows.length - 1]!.c;
  const change = (bars: number) => {
    const from = rows[Math.max(0, rows.length - bars)]!.o;
    return ((last - from) / from) * 100;
  };
  const shown = rows.slice(-48);
  const hi = Math.max(...shown.map((r) => r.h));
  const lo = Math.min(...shown.map((r) => r.l));
  const volume = rows.reduce((sum, r) => sum + r.q, 0);
  return {
    price: last,
    priceText: formatAltPrice(last),
    r1: change(12),
    r4: change(48),
    r24: change(288),
    volumeText: `${formatAltPrice(Math.round(volume / 1e5) / 10)} mn USDT`,
    paths: buildCandlePaths(
      shown,
      (i) => ((i + 0.5) * 1000) / shown.length,
      (v) => 4 + ((hi - v) / (hi - lo || 1)) * 92,
      12,
    ),
  };
}

const COIN_WORDS: ReadonlyArray<[RegExp, string]> = [
  [/\b(bitcoin|btc)\b/i, 'BTC'],
  [/\b(ethereum|ether|eth)\b/i, 'ETH'],
  [/\b(solana|sol)\b/i, 'SOL'],
  [/\b(xrp|ripple)\b/i, 'XRP'],
  [/\b(dogecoin|doge)\b/i, 'DOGE'],
  [/\b(bnb)\b/i, 'BNB'],
  [/\b(avalanche|avax)\b/i, 'AVAX'],
  [/\b(chainlink)\b/i, 'LINK'],
  [/\b(zcash|zec)\b/i, 'ZEC'],
];

/** The first known coin named in a headline, or an empty string. */
export function headlineCoin(title: string): string {
  let best = '';
  let at = Infinity;
  for (const [re, sym] of COIN_WORDS) {
    const i = title.search(re);
    if (i >= 0 && i < at) {
      at = i;
      best = sym;
    }
  }
  return best;
}

const SOURCE_NAMES: Record<string, string> = {
  'rss:coindesk': 'CoinDesk',
  'rss:cointelegraph': 'Cointelegraph',
  'rss:theblock': 'The Block',
  'rss:decrypt': 'Decrypt',
};
export const sourceName = (id: string): string => SOURCE_NAMES[id] ?? id;
