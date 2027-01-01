import { describe, expect, it, vi } from 'vitest';
import { isAndroidApp, nativeHttpRequest } from './platform';
import { apiFetchJson, apiLogin, probePaperControls } from '../data/api';

describe('Android native bridge adapter', () => {
  it('routes requests through window.TetikAndroid when present without touching browser fetch', async () => {
    const mockFetch = vi.fn();
    vi.stubGlobal('fetch', mockFetch);

    const requestAsync = vi.fn((reqId: string, path: string, method: string, body: string) => {
      queueMicrotask(() => {
        if (path === '/api/login' && method === 'POST') {
          expect(JSON.parse(body)).toEqual({ username: 'tetik', password: 'pw' });
          window.__tetikNativeResponse?.(
            reqId,
            200,
            JSON.stringify({ token: 'ephemeral-tok', expires_at_ms: 99999 }),
            '',
          );
        } else if (path === '/api/halt' && method === 'GET') {
          window.__tetikNativeResponse?.(reqId, 405, '', '');
        } else if (path === '/api/shadow' && method === 'GET') {
          window.__tetikNativeResponse?.(
            reqId,
            200,
            JSON.stringify({ available: true, age_ms: 500, fresh: true, path: '', state: {}, error: null }),
            '',
          );
        }
      });
    });

    (window as unknown as { TetikAndroid?: unknown }).TetikAndroid = {
      getState: () =>
        JSON.stringify({
          serverUrl: 'https://tetik.example.ts.net',
          allowCleartextLocal: false,
          hasSession: false,
          notifications: { permissionGranted: true, enabled: true, realtimeService: false, lastError: '' },
        }),
      setServerConfig: () => JSON.stringify({ ok: true }),
      setTheme: () => {},
      hapticConfirm: () => {},
      clearSession: () => {},
      setSessionToken: () => {},
      setNotificationsEnabled: () => {},
      setRealtimeService: () => {},
      requestNotificationPermission: () => {},
      sendTestNotification: () => {},
      requestAsync,
    };

    try {
      expect(isAndroidApp()).toBe(true);
      const loginRes = await apiLogin('tetik', 'pw');
      expect(loginRes).toEqual({ kind: 'ok', token: 'ephemeral-tok', expiresAtMs: 99999 });
      expect(await probePaperControls('__native__')).toBe('enabled');
      const shadowRes = await apiFetchJson('/api/shadow', '__native__');
      expect(shadowRes.kind).toBe('ok');
      const direct = await nativeHttpRequest('/api/shadow', 'GET', undefined, 2000);
      expect(direct.status).toBe(200);
      expect(mockFetch).not.toHaveBeenCalled();
    } finally {
      delete (window as unknown as { TetikAndroid?: unknown }).TetikAndroid;
      vi.unstubAllGlobals();
    }
  });
});
