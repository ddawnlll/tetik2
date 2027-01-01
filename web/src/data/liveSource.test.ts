import { describe, expect, it, vi } from 'vitest';
import {
  buildLiveModel,
  STALE_THRESHOLD_MS,
  type LiveActions,
  type LiveSnapshot,
  type LiveUiState,
} from './liveSource';
import { apiFetchJson, probePaperControls } from './api';

const BASE_UI: LiveUiState = {
  coinSym: 'BTC',
  radarTab: 'candidates',
  selectedEpisodeId: null,
  selectedDeskRole: '',
  addingAccount: false,
  haltMessage: null,
  maxSizeLots: null,
  maxSizeMessage: null,
};

const NOOP_ACTIONS: LiveActions = {
  onNavigate: () => {},
  onSelectRadarTab: () => {},
  onSelectEpisode: () => {},
  onSelectDesk: () => {},
  onSelectDeskRole: () => {},
  onStartAddAccount: () => {},
  onCancelAddAccount: () => {},
  onTriggerHaltOrResume: () => {},
  onSetMaxSize: () => {},
  onLogout: () => {},
};

function makeSnap(overrides: Partial<LiveSnapshot> = {}): LiveSnapshot {
  return {
    shadow: null,
    shadowError: null,
    state: null,
    system: null,
    episodes: null,
    board: null,
    desk: null,
    selectedDeskId: null,
    sources: null,
    learn: null,
    ledgerAvailable: false,
    controlsAvailable: false,
    lastSuccessAtMs: 1_700_000_000_000,
    disconnected: false,
    disconnectError: null,
    ...overrides,
  };
}

describe('liveSource fail-closed mapping', () => {
  it('shows unavailable fields as Ölçülmedi instead of filling zeros or demo data', () => {
    const model = buildLiveModel(
      makeSnap({
        ledgerAvailable: true,
        state: {
          mode: 'paper',
          halted: false,
          agent: {
            thread_tokens: 0,
            compact_at: 0,
            budget_level: '',
            condition: '',
            last_wake: '',
            halted: false,
          },
          position: null,
          balance_micro_usdt: 0,
          open_episodes: 0,
          unavailable: [
            'agent.thread_tokens',
            'agent.compact_at',
            'agent.budget_level',
            'agent.condition',
            'agent.last_wake',
            'position.stop',
            'position.target',
          ],
        },
        system: {
          feed: 'missing',
          ledger_bytes: 4096,
          llm: 'not_measured',
          clock_skew_ms: 0,
          event_count: 2,
          last_event: 'human',
          unavailable: ['clock_skew_ms', 'llm'],
        },
      }),
      1_700_000_000_000,
      BASE_UI,
      NOOP_ACTIONS,
    );

    expect(model.isDemo).toBe(false);
    expect(model.today.equityMicroUsdt).toBeNull();
    expect(model.today.equityUnavailableText).toBe('Ölçülmedi');
    expect(model.today.hasPosition).toBe(false);
    expect(model.coin.ticket.disabled).toBe(true);
    expect(model.coin.ticket.canHold).toBe(false);
    expect(model.coin.ticket.disabledReason).toContain('Elle işlem açma');

    const agentGroup = model.settings.systemGroups.find((g) => g.title === 'Ajan');
    expect(agentGroup?.rows.find((r) => r.key === 'Durum / koşul')?.value).toBe('Ölçülmedi');
    const procGroup = model.settings.systemGroups.find((g) => g.title === 'Süreçler');
    expect(procGroup?.rows.find((r) => r.key === 'Saat farkı')?.value).toBe('Ölçülmedi');
  });

  it('says running only while a fresh state proves it', () => {
    const now = 1_700_000_000_000;
    const status = (shadow: LiveSnapshot['shadow']) =>
      buildLiveModel(makeSnap({ shadow }), now, BASE_UI, NOOP_ACTIONS).settings.selectedAccount.rows.find(
        (r) => r.label === 'Durum',
      )?.value;
    const view = (age: number) => ({
      available: true,
      age_ms: age,
      fresh: age <= STALE_THRESHOLD_MS,
      path: 'state.json',
      state: { updated_ms: now - age },
      error: null,
    });
    expect(status(null)).toBe('Güncel durum yok');
    expect(status(view(STALE_THRESHOLD_MS + 1))).toBe('Güncel durum yok');
    expect(status(view(1000))).toBe('Çalışıyor');
  });

  it('dims values and displays age when shadow data is older than 90 seconds', () => {
    const now = 1_700_000_200_000;
    const model = buildLiveModel(
      makeSnap({
        lastSuccessAtMs: now,
        shadow: {
          available: true,
          age_ms: STALE_THRESHOLD_MS + 35_000,
          fresh: false,
          path: 'var/shadow-go/state.json',
          error: null,
          state: {
            mode: 'shadow',
            symbol: 'BTCUSDT',
            updated_ms: now - (STALE_THRESHOLD_MS + 35_000),
            account: {
              wallet_micro_usdt: 100_000_000,
              equity_micro_usdt: 101_500_000,
              realized_pnl_micro_usdt: 500_000,
            },
            position: {
              side: 'long',
              qty_lots: 3,
              entry_ticks: 684_120,
              mark_ticks: 689_515,
              stop_ticks: 678_100,
              target_ticks: 699_800,
              leverage: 5,
              unrealized_micro_usdt: 1_500_000,
            },
          },
        },
      }),
      now,
      BASE_UI,
      NOOP_ACTIONS,
    );

    expect(model.today.dimmed).toBe(true);
    expect(model.headerAccount.dimmed).toBe(true);
    expect(model.today.equityMicroUsdt).toBe(101_500_000);
    expect(model.alert?.title).toContain('Veri eski');
    expect(model.alert?.detail).toContain('2 dk');
    expect(model.today.balanceLabel).toContain('2 dk eski');
  });

  it('retains last values dimmed with age when connection drops', () => {
    const lastOk = 1_700_000_000_000;
    const now = lastOk + 185_000; // 3 dk 5 sn later
    const model = buildLiveModel(
      makeSnap({
        lastSuccessAtMs: lastOk,
        disconnected: true,
        disconnectError: 'Failed to fetch',
        shadow: {
          available: true,
          age_ms: 1000,
          fresh: true,
          path: 'var/shadow-go/state.json',
          error: null,
          state: {
            mode: 'shadow',
            symbol: 'BTCUSDT',
            updated_ms: lastOk - 1000,
            account: {
              wallet_micro_usdt: 25_000_000,
              equity_micro_usdt: 25_000_000,
              realized_pnl_micro_usdt: 0,
            },
          },
        },
      }),
      now,
      BASE_UI,
      NOOP_ACTIONS,
    );

    expect(model.today.dimmed).toBe(true);
    expect(model.today.equityMicroUsdt).toBe(25_000_000);
    expect(model.alert?.title).toContain('Bağlantı koptu');
    expect(model.alert?.detail).toContain('3 dk eski');
  });

  it('disables halt and max_size with a reason when --paper-controls is absent', () => {
    const model = buildLiveModel(
      makeSnap({ controlsAvailable: false }),
      1_700_000_000_000,
      BASE_UI,
      NOOP_ACTIONS,
    );

    expect(model.halt.available).toBe(false);
    expect(model.halt.disabledReason).toContain('--paper-controls');
    expect(model.settings.maxSize.available).toBe(false);
    expect(model.settings.maxSize.disabledReason).toContain('--paper-controls');
  });

  it('never marks system halted until server state reports halted even when haltMessage is set', () => {
    const model = buildLiveModel(
      makeSnap({
        controlsAvailable: true,
        state: {
          mode: 'paper',
          halted: false,
          agent: {
            thread_tokens: 0,
            compact_at: 0,
            budget_level: '',
            condition: '',
            last_wake: '',
            halted: false,
          },
          position: null,
          balance_micro_usdt: 19_000_000,
          open_episodes: 0,
          unavailable: [],
        },
      }),
      1_700_000_000_000,
      { ...BASE_UI, haltMessage: 'Durdurma isteği alındı' },
      NOOP_ACTIONS,
    );

    expect(model.halt.available).toBe(true);
    expect(model.halt.halted).toBe(false);
    expect(model.statusStrip).toBe('Durdurma isteği alındı');
  });

  it('maps real ledger panels (sources, episodes, lessons, desk) faithfully', () => {
    const now = 1_700_000_000_000;
    const model = buildLiveModel(
      makeSnap({
        ledgerAvailable: true,
        sources: [
          {
            source: 'x:fixture',
            mode: 'context',
            calls: 12,
            timely_r_mean: 0.2,
            followable_r_mean: -0.05,
            followable_r_lcb: -0.4,
            halflife_s: 3600,
            deleted_or_edited: 1,
            updated_at: now,
          },
        ],
        episodes: [
          {
            id: 7,
            opened_at: now - 3600_000,
            closed_at: now - 1000,
            net_micro_usdt: -420_000,
            setup: 'sweep_reversal',
            side: 'short',
            r_multiple: -0.8,
          },
        ],
        learn: {
          lessons: [
            {
              id: 1,
              text: 'Test hypothesis',
              scope: '1h',
              status: 'hypothesis',
              support: 2,
              contradict: 1,
            },
          ],
          arms: [],
          experiments: [],
        },
        board: [
          {
            id: 1,
            desk_id: 42,
            at: now - 5000,
            author: 'structure',
            kind: 'Verdict',
            round: 1,
            body: { summary: 'Yapı yukarı' },
          },
        ],
        selectedDeskId: 42,
        desk: {
          desk: {
            id: 42,
            trigger_id: 'close_4h',
            dossier_id: 10,
            started_at: now - 10_000,
            ended_at: now - 2_000,
            decision: 'wait',
          },
          board: [
            {
              id: 1,
              desk_id: 42,
              at: now - 5000,
              author: 'structure',
              kind: 'Verdict',
              round: 1,
              body: { summary: 'Yapı yukarı' },
            },
          ],
          verdicts: [
            {
              role: 'structure',
              model: 'deepseek-v4.1-flash',
              direction: 'long',
              p_win: 0.58,
              round: 1,
              outcome_hit: null,
            },
          ],
        },
      }),
      now,
      BASE_UI,
      NOOP_ACTIONS,
    );

    expect(model.sources.sources).toHaveLength(1);
    expect(model.sources.sources[0]?.name).toBe('x:fixture');
    expect(model.sources.sources[0]?.icon).toBe('x');
    expect(model.history.episodes).toHaveLength(1);
    expect(model.history.episodes[0]?.netMicroUsdt).toBe(-420_000);
    expect(model.history.lessons).toHaveLength(1);
    expect(model.history.lessons[0]?.text).toBe('Test hypothesis');
    expect(model.desk.sessions).toHaveLength(1);
    expect(model.desk.agents.find((a) => a.name === 'Yapı')?.prob).toBe(58);
  });
});

describe('api client auth and control probing', () => {
  it('returns unauthorized on 401 and detects --paper-controls via 405 vs 404', async () => {
    const fetch401 = vi.fn(async () => new Response('{"error":"no"}', { status: 401 })) as unknown as typeof fetch;
    const res401 = await apiFetchJson('/api/shadow', 'bad', { fetchImpl: fetch401 });
    expect(res401.kind).toBe('unauthorized');

    const fetch405 = vi.fn(async () => new Response('', { status: 405 })) as unknown as typeof fetch;
    expect(await probePaperControls('tok', fetch405)).toBe('enabled');

    const fetch404 = vi.fn(async () => new Response('', { status: 404 })) as unknown as typeof fetch;
    expect(await probePaperControls('tok', fetch404)).toBe('disabled');
  });
});
