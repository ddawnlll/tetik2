// Credential setup state. The server stores the keys and only ever returns whether one exists,
// its last four characters and when it changed. Values are never kept here or in browser storage.

import { useEffect, useRef, useState } from 'preact/hooks';
import { apiFetchJson, type FetchOutcome } from './api';

export type CredentialId = 'opencode-go' | 'gemini-app' | 'deepseek-direct' | 'cliproxy' | 'binance-demo';

export interface CredentialStatus {
  id: CredentialId;
  configured: boolean;
  hint: string;
  updated_ms: number | null;
}

export interface CredentialInfo {
  id: CredentialId;
  name: string;
  about: string;
  needsSecret: boolean;
}

export const MODEL_PROVIDERS: readonly CredentialInfo[] = [
  {
    id: 'opencode-go',
    name: 'OpenCode Go',
    about: 'Yalnızca config/models.toml bu sağlayıcıyı seçerse kullanılır.',
    needsSecret: false,
  },
  {
    id: 'gemini-app',
    name: 'Gemini geçidi',
    about: 'Paper ve masa bunu kullanır. Google anahtarı değil, sunucudaki geçidin anahtarıdır.',
    needsSecret: false,
  },
  {
    id: 'deepseek-direct',
    name: 'DeepSeek',
    about: 'Yalnızca config/models.toml bu sağlayıcıyı seçerse kullanılır.',
    needsSecret: false,
  },
  {
    id: 'cliproxy',
    name: 'CLIProxy',
    about: 'Sunucudaki yerel vekil. Yalnızca config/models.toml seçerse kullanılır.',
    needsSecret: false,
  },
];

export const BINANCE_DEMO: CredentialInfo = {
  id: 'binance-demo',
  name: 'Binance demo',
  about:
    'Yalnızca demo-fapi.binance.com anahtarı. Gerçek hesap anahtarı girme; canlı işlem bu sürümde kapalı.',
  needsSecret: true,
};

export type SetupResult = { ok: true } | { ok: false; error: string };

export interface SetupController {
  /** loading: not asked yet. unavailable: this server cannot store keys. */
  phase: 'loading' | 'ready' | 'unavailable';
  reason: string;
  items: readonly CredentialStatus[];
  save: (id: CredentialId, key: string, secret: string) => Promise<SetupResult>;
  remove: (id: CredentialId) => Promise<SetupResult>;
}

interface SetupResponse {
  credentials?: CredentialStatus[];
  error?: string;
}

const DISABLED_REASON =
  'Bu sunucuda anahtar girişi kapalı. Konsolu --secrets-dir seçeneğiyle başlatınca açılır.';

export function describeOutcome(res: FetchOutcome<SetupResponse>): string {
  switch (res.kind) {
    case 'ok':
      return res.data.credentials ? '' : 'Sunucudan beklenmeyen yanıt geldi.';
    case 'unauthorized':
      return 'Oturum süresi doldu. Yeniden giriş yap.';
    case 'not_found':
      return DISABLED_REASON;
    case 'http_error':
      return res.data?.error ?? `Sunucu hatası: HTTP ${res.status}`;
    case 'network_error':
      return `Sunucuya ulaşılamadı: ${res.error}`;
  }
}

export function useLiveSetup(token: string, onUnauthorized: () => void): SetupController {
  const [state, setState] = useState<Pick<SetupController, 'phase' | 'reason' | 'items'>>({
    phase: 'loading',
    reason: '',
    items: [],
  });
  const alive = useRef(true);

  const apply = (res: FetchOutcome<SetupResponse>, first: boolean): SetupResult => {
    if (res.kind === 'unauthorized') onUnauthorized();
    const error = describeOutcome(res);
    if (alive.current) {
      if (res.kind === 'ok' && res.data.credentials) {
        setState({ phase: 'ready', reason: '', items: res.data.credentials });
      } else if (first) {
        setState({ phase: 'unavailable', reason: error, items: [] });
      }
    }
    return error ? { ok: false, error } : { ok: true };
  };

  useEffect(() => {
    alive.current = true;
    void apiFetchJson<SetupResponse>('/api/setup', token).then((res) => {
      if (alive.current) apply(res, true);
    });
    return () => {
      alive.current = false;
    };
  }, [token]);

  return {
    ...state,
    save: async (id, key, secret) =>
      apply(
        await apiFetchJson<SetupResponse>(`/api/setup/${id}`, token, {
          method: 'POST',
          body: JSON.stringify(secret ? { key, secret } : { key }),
        }),
        false,
      ),
    remove: async (id) =>
      apply(await apiFetchJson<SetupResponse>(`/api/setup/${id}`, token, { method: 'DELETE' }), false),
  };
}

/** Demo mode sends nothing: it only marks the entry as configured and drops the typed value. */
export function useDemoSetup(): SetupController {
  const [items, setItems] = useState<CredentialStatus[]>(() =>
    [...MODEL_PROVIDERS, BINANCE_DEMO].map((c) => ({
      id: c.id,
      configured: false,
      hint: '',
      updated_ms: null,
    })),
  );
  const mark = async (id: CredentialId, configured: boolean): Promise<SetupResult> => {
    setItems((prev) =>
      prev.map((c) =>
        c.id === id ? { ...c, configured, updated_ms: configured ? Date.now() : null } : c,
      ),
    );
    return { ok: true };
  };
  return {
    phase: 'ready',
    reason: '',
    items,
    save: (id) => mark(id, true),
    remove: (id) => mark(id, false),
  };
}
