import { describe, expect, it } from 'vitest';
import { headlineCoin, summarizeCandles, type ApiCandles } from './market';
import { buildLiveModel, type LiveActions, type LiveSnapshot, type LiveUiState } from './liveSource';

const NOW = 1_700_000_000_000;
const candles = (n: number, close = '110'): ApiCandles => ({
  symbol: 'BTC',
  interval: '5m',
  candles: Array.from({ length: n }, (_, i) => [i, '100', '120', '90', i === n - 1 ? close : '100', '1000000']),
});
const row = (symbol: string, state: string, total: number) => ({
  candidate: {
    symbol,
    side: 'long',
    kind: 'organic',
    phase: 'early',
    axes: { probability: 50, direction: 60, entry: 70, executability: 80, trap: 10 },
    total,
    state,
    reason: '',
    snapshot: { close: 14_285_000_000, ret_1h_ppm: 18_000, ret_4h_ppm: -46_000, ret_24h_ppm: 62_000, quote_volume_24h: 1 },
  },
});
const model = (over: Partial<LiveSnapshot>) =>
  buildLiveModel(
    {
      shadow: null, shadowError: null, state: null, system: null, episodes: null, board: null, desk: null,
      selectedDeskId: null, sources: null, learn: null, ledgerAvailable: true, controlsAvailable: false,
      lastSuccessAtMs: NOW, disconnected: false, disconnectError: null, ...over,
    },
    NOW,
    {
      coinSym: 'SOL', radarTab: 'candidates', selectedEpisodeId: null, selectedDeskRole: '', addingAccount: false,
      haltMessage: null, maxSizeLots: null, maxSizeMessage: null,
    } satisfies LiveUiState,
    { onNavigate: () => {} } as unknown as LiveActions,
  );

const desk = (verdicts: Array<[string, string | null, number | null]>): Partial<LiveSnapshot> => {
  const board = [
    { id: 3, desk_id: 1, at: NOW, author: 'desk', kind: 'Decision', round: 3, body: { summary: '**Beklemede**\nNeden' } },
    { id: 2, desk_id: 1, at: NOW, author: 'news', kind: 'Verdict', round: 1, body: { summary: 'x', verdict: { evidence: [{ claim: 'elevated' }] } } },
  ];
  return {
    board,
    selectedDeskId: 1,
    desk: {
      desk: { id: 1, trigger_id: 't', dossier_id: null, started_at: NOW, ended_at: NOW, decision: 'Beklemede' },
      board,
      verdicts: verdicts.map(([role, direction, p_win]) => ({ role, model: 'm', direction, p_win, round: 1, outcome_hit: null })),
    },
  };
};

describe('desk and open result', () => {
  it('keeps the last recorded decision after a restart and reports the outage', () => {
    const m = model({
      activity: [{ id: 1, at: NOW, kind: 'decision', text: 'Bekle.' }],
      shadow: {
        available: true, age_ms: 0, fresh: true, path: '', error: null,
        state: { updated_ms: NOW, counters: { model_failures: 1, model_error: { reason: 'provider_quota', limit: 'weekly' } } },
      },
    });
    expect(m.today.reasoning.why).toBe('Bekle.');
    expect(m.alert?.title).toContain('haftalık kotası doldu');
    expect(m.desk.pulse?.live).toBe(false);
  });

  it('explains every desk row and names the decision', () => {
    const d = model(desk([['structure', 'long', 0.47], ['setup', null, null], ['news', null, null]])).desk;
    expect(d.agents.map((a) => [a.name, a.prob, a.sayText])).toEqual([
      ['Yapı', 47, ''],
      ['Kurulum', null, 'yön yok'],
      ['Akış', null, 'yanıt vermedi'],
      ['Haber', null, 'risk yükselmiş'],
      ['Şüpheci', null, 'ortak tez çıkmadı'],
    ]);
    expect(d.sessions[0]!.act).toBe('Beklemede');
    const failed = model(desk([['structure', 'long', 0.5], ['flow', 'long', 0.5]])).desk;
    expect(failed.agents.at(-1)!.sayText).toBe('yanıt vermedi');
  });

  it('shows a zero open result only when the paper state reports no position', () => {
    const shadow = (position: null | undefined | { unrealized_micro_usdt?: number }) =>
      model({
        shadow: { available: true, age_ms: 0, fresh: true, path: '', error: null, state: { updated_ms: NOW, position } },
      }).today.openMicroUsdt;
    expect(shadow(null)).toBe(0);
    expect(shadow(undefined)).toBeNull();
    expect(shadow({})).toBeNull();
    expect(shadow({ unrealized_micro_usdt: -1_250_000 })).toBe(-1_250_000);
    expect(model({}).today.openMicroUsdt).toBeNull();
  });
});

describe('market panels', () => {
  it('summarizes candles and refuses short or invalid series', () => {
    const s = summarizeCandles(candles(289))!;
    expect(s.r1).toBeCloseTo(10);
    expect(s.paths.wick).not.toBe('M0 0');
    expect(summarizeCandles(candles(10))).toBeNull();
    expect(summarizeCandles(candles(289, 'x'))).toBeNull();
    expect(summarizeCandles(null)).toBeNull();
  });

  it('maps the radar and never calls a stale candidate ready', () => {
    const rows = [row('SOLUSDT', 'ready', 75), row('XRPUSDT', 'watching', 50)];
    const fresh = model({ radar: { available: true, at_ms: NOW - 60_000, scanned: 80, candidates: rows } }).radar;
    expect(fresh.candidates.map((c) => [c.sym, c.ready])).toEqual([['SOL', true], ['XRP', false]]);
    expect(fresh.selected?.sym).toBe('SOL');
    expect(fresh.unavailableReason).toBeUndefined();
    const old = model({ radar: { available: true, at_ms: NOW - 3_600_000, scanned: 80, candidates: rows } }).radar;
    expect(old.candidates[0]!.ready).toBe(false);
    expect(old.subtitle).toContain('eski');
  });

  it('tells a disabled radar from one that has not finished a scan', () => {
    expect(model({ radar: null }).radar.unavailableReason).toContain('--radar-report');
    expect(model({ radar: { available: false } }).radar.unavailableReason).toContain('İlk tarama');
  });

  it('shows news as context and links a headline to its first coin', () => {
    expect(headlineCoin('Ether slips as Bitcoin holds')).toBe('ETH');
    expect(headlineCoin('Solar firm resolves claim')).toBe('');
    const m = model({ posts: [{ source: 'rss:coindesk', id: '1', at: NOW, text: 'Solana upgrade\nBody' }] });
    expect(m.sources.posts[0]).toMatchObject({ who: 'CoinDesk', sym: 'SOL', text: 'Solana upgrade' });
    expect(m.sources.selectedPost?.read).toBe('Body');
    expect(m.coin.posts).toHaveLength(1);
  });
});
