// Typed HTTP client for existing `tetik console` loopback / HTTPS remote API endpoints.
// Never sends orders. Reads panels, writes API keys through /api/setup (see setup.ts)
// and invokes existing --paper-controls endpoints when authorized.
// Inside the Android app, requests route through native Kotlin (Keystore-backed Bearer token).

import { isAndroidApp, nativeHttpRequest } from '../lib/platform';

export interface ApiShadowOrder {
  Direction: number;
  Lots: number;
  Entry: number;
  Stop: number;
  Target: number;
  Leverage: number;
  Kind: string;
}

export interface ApiShadowState {
  mode?: string;
  symbol?: string;
  started_ms?: number;
  updated_ms?: number;
  state_version?: number;
  model?: string;
  effort?: string;
  scalp?: boolean;
  pending?: ApiShadowOrder | null;
  feed?: {
    last_kline_ms?: number;
    stale?: boolean;
    gaps?: number;
  };
  account?: {
    wallet_micro_usdt?: number;
    equity_micro_usdt?: number | null;
    realized_pnl_micro_usdt?: number;
    fees_paid_micro_usdt?: number;
    funding_micro_usdt?: number | null;
  };
  position?: {
    side?: string;
    qty_lots?: number;
    entry_ticks?: number;
    mark_ticks?: number;
    stop_ticks?: number;
    target_ticks?: number;
    leverage?: number;
    unrealized_micro_usdt?: number;
  } | null;
  last_decision?: {
    at_ms?: number;
    model?: string;
    text?: string;
    truncated?: boolean;
  } | null;
  guard?: {
    halted?: boolean;
    entries_enabled?: boolean;
    denials?: unknown;
    last_denial?: unknown;
  };
  counters?: {
    wakes?: number;
    tool_calls?: number;
    llm_calls?: number;
    llm_errors?: number;
    model_disabled?: boolean;
    feed_failures?: number;
    model_failures?: number;
    model_retry_at_ms?: number | null;
    model_error?: { reason?: string; limit?: string; resets_at_ms?: number } | null;
    entry_attempts?: number;
    entries_denied?: unknown;
  };
}

export interface ApiShadowView {
  available: boolean;
  age_ms: number | null;
  fresh: boolean;
  path: string;
  state: ApiShadowState | null;
  error: string | null;
}

export interface ApiStateView {
  mode: string;
  halted: boolean;
  agent: {
    thread_tokens: number;
    compact_at: number;
    budget_level: string;
    condition: string;
    last_wake: string;
    halted: boolean;
  };
  position: {
    side: string | null;
    lots: number;
    entry: string | null;
    stop: string | null;
    target: string | null;
    unrealized_micro_usdt: number;
  } | null;
  balance_micro_usdt: number;
  open_episodes: number;
  unavailable: string[];
}

export interface ApiSystemView {
  feed: string;
  ledger_bytes: number;
  llm: string;
  clock_skew_ms: number;
  event_count: number;
  last_event: string | null;
  unavailable: string[];
}

export interface ApiEpisodeRow {
  id: number;
  opened_at: number | null;
  closed_at: number | null;
  net_micro_usdt: number | null;
  setup: string;
  side: string | null;
  r_multiple: number | null;
}

export interface ApiBoardRow {
  id: number;
  desk_id: number | null;
  at: number | null;
  author: string | null;
  kind: string | null;
  round: number | null;
  body: unknown;
}

export interface ApiVerdictRow {
  role: string | null;
  model: string | null;
  direction: string | null;
  p_win: number | null;
  round: number | null;
  outcome_hit: number | null;
}

export interface ApiDeskView {
  desk: {
    id: number;
    trigger_id: string | null;
    dossier_id: number | null;
    started_at: number | null;
    ended_at: number | null;
    decision: string | null;
  };
  board: ApiBoardRow[];
  verdicts: ApiVerdictRow[];
}

export interface ApiSourceCardRow {
  source: string;
  mode: string | null;
  calls: number | null;
  timely_r_mean: number | null;
  followable_r_mean: number | null;
  followable_r_lcb: number | null;
  halflife_s: number | null;
  deleted_or_edited: number | null;
  updated_at: number | null;
}

export interface ApiLearnView {
  lessons: Array<{
    id: number;
    text: string | null;
    scope: string | null;
    status: string | null;
    support: number | null;
    contradict: number | null;
  }>;
  arms: Array<{
    id: string;
    description: string | null;
    started_at: number | null;
    status: string | null;
  }>;
  experiments: Array<{
    id: number;
    hypothesis: string | null;
    metric: string | null;
    expected: string | null;
    result: string | null;
  }>;
}

export interface ApiActionResponse {
  command?: string;
  message?: string;
  restart_required?: boolean;
}

export interface ApiLoginResponse {
  token: string;
  expires_at_ms: number;
}

export type LoginOutcome =
  | { kind: 'ok'; token: string; expiresAtMs: number }
  | { kind: 'invalid'; message?: string }
  | { kind: 'rate_limited'; message?: string }
  | { kind: 'not_configured' }
  | { kind: 'network_error'; error: string };

export async function apiLogin(
  username: string,
  password: string,
  fetchImpl?: typeof fetch,
): Promise<LoginOutcome> {
  if (!fetchImpl && isAndroidApp()) {
    const res = await nativeHttpRequest(
      '/api/login',
      'POST',
      JSON.stringify({ username, password }),
      DEFAULT_TIMEOUT_MS,
    );
    if (res.error && res.status === 0) {
      return { kind: 'network_error', error: res.error };
    }
    let parsed: { token?: string; expires_at_ms?: number; error?: string } | undefined;
    try {
      if (res.body) parsed = JSON.parse(res.body) as typeof parsed;
    } catch {
      parsed = undefined;
    }
    if (res.status >= 200 && res.status < 300 && parsed?.token) {
      return { kind: 'ok', token: parsed.token, expiresAtMs: parsed.expires_at_ms ?? 0 };
    }
    if (res.status === 404) return { kind: 'not_configured' };
    if (res.status === 429) return { kind: 'rate_limited', message: parsed?.error };
    if (res.status === 401 || res.status === 400) {
      return { kind: 'invalid', message: parsed?.error };
    }
    return { kind: 'network_error', error: `HTTP ${res.status}` };
  }

  const fetchFn = fetchImpl ?? fetch;
  const controller = new AbortController();
  const timer = globalThis.setTimeout(() => controller.abort(), DEFAULT_TIMEOUT_MS);
  try {
    const res = await fetchFn('/api/login', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ username, password }),
      cache: 'no-store',
      signal: controller.signal,
    });
    let parsed: { token?: string; expires_at_ms?: number; error?: string } | undefined;
    try {
      const text = await res.text();
      if (text) parsed = JSON.parse(text) as typeof parsed;
    } catch {
      parsed = undefined;
    }
    if (res.ok && parsed?.token) {
      return {
        kind: 'ok',
        token: parsed.token,
        expiresAtMs: parsed.expires_at_ms ?? 0,
      };
    }
    if (res.status === 404) return { kind: 'not_configured' };
    if (res.status === 429) return { kind: 'rate_limited', message: parsed?.error };
    if (res.status === 401 || res.status === 400) {
      return { kind: 'invalid', message: parsed?.error };
    }
    return { kind: 'network_error', error: `HTTP ${res.status}` };
  } catch (err) {
    return {
      kind: 'network_error',
      error: err instanceof Error ? err.message : 'Bağlantı hatası',
    };
  } finally {
    globalThis.clearTimeout(timer);
  }
}

export async function apiLogout(
  token: string,
  fetchImpl?: typeof fetch,
): Promise<void> {
  if (!fetchImpl && isAndroidApp()) {
    await nativeHttpRequest('/api/logout', 'POST', undefined, DEFAULT_TIMEOUT_MS);
    return;
  }
  if (!token) return;
  const fetchFn = fetchImpl ?? fetch;
  const controller = new AbortController();
  const timer = globalThis.setTimeout(() => controller.abort(), DEFAULT_TIMEOUT_MS);
  try {
    await fetchFn('/api/logout', {
      method: 'POST',
      headers: { Authorization: `Bearer ${token}` },
      cache: 'no-store',
      signal: controller.signal,
    });
  } catch {
    // best-effort revocation
  } finally {
    globalThis.clearTimeout(timer);
  }
}

export type FetchOutcome<T> =
  | { kind: 'ok'; status: number; data: T }
  | { kind: 'unauthorized' }
  | { kind: 'not_found'; data?: T }
  | { kind: 'http_error'; status: number; data?: T }
  | { kind: 'network_error'; error: string };

const DEFAULT_TIMEOUT_MS = 4000;

export async function apiFetchJson<T>(
  path: string,
  token: string,
  options: {
    method?: 'GET' | 'POST' | 'DELETE';
    body?: string;
    timeoutMs?: number;
    fetchImpl?: typeof fetch;
  } = {},
): Promise<FetchOutcome<T>> {
  const timeoutMs = options.timeoutMs ?? DEFAULT_TIMEOUT_MS;
  const method = options.method ?? 'GET';

  if (!options.fetchImpl && isAndroidApp()) {
    const res = await nativeHttpRequest(path, method, options.body, timeoutMs);
    if (res.error && res.status === 0) {
      return { kind: 'network_error', error: res.error };
    }
    if (res.status === 401) return { kind: 'unauthorized' };
    let parsed: T | undefined;
    try {
      if (res.body) parsed = JSON.parse(res.body) as T;
    } catch {
      parsed = undefined;
    }
    if (res.status === 404) return { kind: 'not_found', data: parsed };
    if (res.status >= 200 && res.status < 300) {
      if (parsed === undefined) return { kind: 'http_error', status: res.status };
      return { kind: 'ok', status: res.status, data: parsed };
    }
    return { kind: 'http_error', status: res.status, data: parsed };
  }

  const fetchFn = options.fetchImpl ?? fetch;
  const controller = new AbortController();
  const timer = globalThis.setTimeout(() => controller.abort(), timeoutMs);
  try {
    const headers: Record<string, string> = {
      Authorization: `Bearer ${token}`,
    };
    if (options.body !== undefined) {
      headers['Content-Type'] = 'application/json';
    }
    const res = await fetchFn(path, {
      method,
      headers,
      body: options.body,
      cache: 'no-store',
      signal: controller.signal,
    });
    if (res.status === 401) {
      return { kind: 'unauthorized' };
    }
    let parsed: T | undefined;
    try {
      const text = await res.text();
      if (text) parsed = JSON.parse(text) as T;
    } catch {
      parsed = undefined;
    }
    if (res.status === 404) {
      return { kind: 'not_found', data: parsed };
    }
    if (res.ok) {
      if (parsed === undefined) {
        return { kind: 'http_error', status: res.status };
      }
      return { kind: 'ok', status: res.status, data: parsed };
    }
    return { kind: 'http_error', status: res.status, data: parsed };
  } catch (err) {
    return {
      kind: 'network_error',
      error: err instanceof Error ? err.message : 'Bağlantı hatası',
    };
  } finally {
    globalThis.clearTimeout(timer);
  }
}

/**
 * Probes whether --paper-controls is enabled without mutating state.
 * In Go console.go:
 *   - --paper-controls enabled  => GET /api/halt returns 405 Method Not Allowed (Allow: POST)
 *   - --paper-controls disabled => GET /api/halt returns 404 Not Found
 */
export async function probePaperControls(
  token: string,
  fetchImpl?: typeof fetch,
): Promise<'enabled' | 'disabled' | 'unauthorized' | 'error'> {
  if (!fetchImpl && isAndroidApp()) {
    const res = await nativeHttpRequest('/api/halt', 'GET', undefined, DEFAULT_TIMEOUT_MS);
    if (res.status === 401) return 'unauthorized';
    if (res.status === 405) return 'enabled';
    if (res.status === 404) return 'disabled';
    return 'error';
  }
  const fetchFn = fetchImpl ?? fetch;
  const controller = new AbortController();
  const timer = globalThis.setTimeout(() => controller.abort(), DEFAULT_TIMEOUT_MS);
  try {
    const res = await fetchFn('/api/halt', {
      method: 'GET',
      headers: { Authorization: `Bearer ${token}` },
      cache: 'no-store',
      signal: controller.signal,
    });
    if (res.status === 401) return 'unauthorized';
    if (res.status === 405) return 'enabled';
    if (res.status === 404) return 'disabled';
    return 'error';
  } catch {
    return 'error';
  } finally {
    globalThis.clearTimeout(timer);
  }
}
