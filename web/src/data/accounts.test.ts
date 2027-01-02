import { describe, expect, it } from 'vitest';
import { buildAccounts, closedResult } from './accounts';

const ep = (closed_at: number | null, net: number | null) => ({
  id: closed_at ?? 0, opened_at: 1, closed_at, net_micro_usdt: net, setup: '', side: 'long', r_multiple: null,
});

describe('paper account comparison', () => {
  it('measures the largest fall from the best closed result', () => {
    expect(closedResult([5, -3, -4, 10])).toEqual({ net: 8, wins: 2, drawdown: 7 });
  });

  it('is hidden without the endpoint and never shows a missing value as zero', () => {
    expect(buildAccounts(null, [], null, false, '')).toBeNull();
    const p = buildAccounts({ available: false }, [ep(3, null)], null, null, '')!;
    expect(p.problem).toBe(true);
    expect(p.rows.map((r) => r.netMicro)).toEqual([null, null]);
    expect(p.rows[0]!.open).toBeNull();
  });

  it('shows both accounts, open positions and staleness', () => {
    const view = {
      available: true, age_ms: 1000, config: { start_micro_usdt: 100e6 }, wallet_micro_usdt: 101e6,
      max_drawdown_micro_usdt: 2e6, unrealized_micro_usdt: 5, signals: 2, stats: { trades: 1, wins: 1 },
      positions: [{ symbol: 'SOLUSDT', side: 'short', entry_ms: 1, entry_e8: 1e10, stop_e8: 1.1e10, target_e8: 7e9 }],
      trades: [],
    };
    const p = buildAccounts(view, [ep(2, -4e6), ep(null, null)], null, false, 'gemini-neon')!;
    expect(p.problem).toBe(false);
    expect(p.rows.map((r) => [r.netMicro, r.trades, r.open])).toEqual([[-4e6, 1, 0], [1e6, 1, 1]]);
    expect(p.lines[0]!.title).toBe('SOL Short, açık');
    const both = buildAccounts({ ...view, trend: { ...view, wallet_micro_usdt: 97_000_000 } }, [], null, false, '')!;
    expect(both.rows.map((r) => r.name)).toEqual(['Trader', 'Kural botu', 'Trend botu']);
    expect(both.rows[2]!.netMicro).toBe(-3_000_000);
    expect(new Set(both.lines.map((l) => l.key)).size).toBe(both.lines.length);
    expect(buildAccounts({ ...view, trend: { available: false } }, [], null, false, '')!.status).toContain('Trend botu');
    expect(buildAccounts({ ...view, age_ms: 600_000 }, [], null, false, '')!.status).toContain('durdu');
  });
});
