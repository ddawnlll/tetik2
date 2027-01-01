// Model selection for the paper Trader and the desk, from /api/models.

import { useEffect, useRef, useState } from 'preact/hooks';
import { apiFetchJson, type FetchOutcome } from './api';

export type ModelRole = 'trader' | 'desk';
export interface ModelChoice {
  model: string;
  effort: string;
}
export interface ModelOption {
  model: string;
  provider: string;
  efforts: string[];
}
interface ModelsResponse {
  options?: ModelOption[];
  roles?: Record<ModelRole, ModelChoice>;
  error?: string;
}

export interface ModelsController {
  phase: 'loading' | 'ready' | 'unavailable';
  reason: string;
  options: readonly ModelOption[];
  roles: Record<ModelRole, ModelChoice>;
  /** Returns an error text, empty on success. */
  save: (role: ModelRole, choice: ModelChoice) => Promise<string>;
}

const NONE: Record<ModelRole, ModelChoice> = {
  trader: { model: '', effort: '' },
  desk: { model: '', effort: '' },
};

function problem(res: FetchOutcome<ModelsResponse>): string {
  switch (res.kind) {
    case 'ok':
      return res.data.options && res.data.roles ? '' : 'Sunucudan beklenmeyen yanıt geldi.';
    case 'unauthorized':
      return 'Oturum süresi doldu. Yeniden giriş yap.';
    case 'not_found':
      return 'Bu sunucuda model seçimi kapalı.';
    case 'http_error':
      return res.data?.error ?? `Sunucu hatası: HTTP ${res.status}`;
    case 'network_error':
      return `Sunucuya ulaşılamadı: ${res.error}`;
  }
}

/** version changes when the stored keys change, because they decide which models are offered. */
export function useLiveModels(token: string, version: string, onUnauthorized: () => void): ModelsController {
  const [state, setState] = useState<Omit<ModelsController, 'save'>>({
    phase: 'loading',
    reason: '',
    options: [],
    roles: NONE,
  });
  const alive = useRef(true);
  const apply = (res: FetchOutcome<ModelsResponse>, first: boolean) => {
    if (res.kind === 'unauthorized') onUnauthorized();
    const reason = problem(res);
    if (!alive.current) return reason;
    if (res.kind === 'ok' && !reason) {
      setState({ phase: 'ready', reason: '', options: res.data.options!, roles: res.data.roles! });
    } else if (first) {
      setState({ phase: 'unavailable', reason, options: [], roles: NONE });
    }
    return reason;
  };
  useEffect(() => {
    alive.current = true;
    void apiFetchJson<ModelsResponse>('/api/models', token).then((res) => {
      if (alive.current) apply(res, true);
    });
    return () => {
      alive.current = false;
    };
  }, [token, version]);
  return {
    ...state,
    save: async (role, choice) =>
      apply(
        await apiFetchJson<ModelsResponse>('/api/models', token, {
          method: 'POST',
          body: JSON.stringify({ role, ...choice }),
        }),
        false,
      ),
  };
}

export function useDemoModels(): ModelsController {
  const [roles, setRoles] = useState<Record<ModelRole, ModelChoice>>({
    trader: { model: 'gemini-neon', effort: 'high' },
    desk: { model: 'gemini-helium', effort: 'low' },
  });
  return {
    phase: 'ready',
    reason: '',
    options: ['gemini-helium', 'gemini-neon'].map((model) => ({
      model,
      provider: 'gemini-app',
      efforts: ['low', 'medium', 'high'],
    })),
    roles,
    save: async (role, choice) => {
      setRoles((prev) => ({ ...prev, [role]: choice }));
      return '';
    },
  };
}
