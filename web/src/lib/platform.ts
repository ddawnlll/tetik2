// Thin platform adapter separating standard browser execution from the Tetik2 Android WebView shell.
// When running inside Android, API requests, session tokens (Keystore-encrypted), server URL,
// theme chrome, haptics, and push notification settings are delegated to native Kotlin.

import type { ThemeMode } from '../data/types';

export interface AndroidNotificationSettings {
  permissionGranted: boolean;
  enabled: boolean;
  realtimeService: boolean;
  lastError: string;
}

export interface AndroidStateSnapshot {
  serverUrl: string;
  allowCleartextLocal: boolean;
  hasSession: boolean;
  notifications: AndroidNotificationSettings;
}

export interface NativeHttpResult {
  status: number;
  body: string;
  error: string;
}

interface TetikAndroidInterface {
  getState(): string;
  setServerConfig(url: string, allowCleartextLocal: boolean): string;
  setTheme(theme: string): void;
  hapticConfirm(): void;
  clearSession(): void;
  setSessionToken(token: string): void;
  setNotificationsEnabled(enabled: boolean): void;
  setRealtimeService(enabled: boolean): void;
  requestNotificationPermission(): void;
  sendTestNotification(): void;
  requestAsync(
    reqId: string,
    path: string,
    method: string,
    body: string,
    timeoutMs: number,
  ): void;
}

declare global {
  interface Window {
    TetikAndroid?: TetikAndroidInterface;
    __tetikNativeResponse?: (reqId: string, status: number, body: string, error: string) => void;
    __tetikNativeNavigate?: (route: string) => void;
    __tetikNativeStateChanged?: () => void;
  }
}

const pending = new Map<string, (res: NativeHttpResult) => void>();
let reqCounter = 0;

function ensureNativeCallbacks(): void {
  if (typeof window === 'undefined') return;
  if (!window.__tetikNativeResponse) {
    window.__tetikNativeResponse = (reqId, status, body, error) => {
      const resolve = pending.get(reqId);
      if (!resolve) return;
      pending.delete(reqId);
      resolve({ status, body, error });
    };
  }
}

export function isAndroidApp(): boolean {
  return typeof window !== 'undefined' && typeof window.TetikAndroid !== 'undefined';
}

export function getAndroidState(): AndroidStateSnapshot | null {
  const bridge = typeof window !== 'undefined' ? window.TetikAndroid : undefined;
  if (!bridge) return null;
  try {
    return JSON.parse(bridge.getState()) as AndroidStateSnapshot;
  } catch {
    return null;
  }
}

export function saveAndroidServerConfig(
  url: string,
  allowCleartextLocal: boolean,
): { ok: boolean; error?: string; normalizedUrl?: string } {
  const bridge = typeof window !== 'undefined' ? window.TetikAndroid : undefined;
  if (!bridge) return { ok: false, error: 'Android köprüsü bulunamadı.' };
  try {
    return JSON.parse(bridge.setServerConfig(url, allowCleartextLocal)) as {
      ok: boolean;
      error?: string;
      normalizedUrl?: string;
    };
  } catch {
    return { ok: false, error: 'Sunucu adresi kaydedilemedi.' };
  }
}

export function saveAndroidSessionToken(token: string): void {
  if (!isAndroidApp()) return;
  if (token) window.TetikAndroid?.setSessionToken(token);
  else window.TetikAndroid?.clearSession();
}

export function clearAndroidSession(): void {
  window.TetikAndroid?.clearSession();
}

export function syncNativeTheme(theme: ThemeMode): void {
  window.TetikAndroid?.setTheme(theme);
}

export function triggerHapticConfirm(): void {
  window.TetikAndroid?.hapticConfirm();
}

export function setAndroidNotificationsEnabled(enabled: boolean): void {
  window.TetikAndroid?.setNotificationsEnabled(enabled);
}

export function setAndroidRealtimeService(enabled: boolean): void {
  window.TetikAndroid?.setRealtimeService(enabled);
}

export function requestAndroidNotificationPermission(): void {
  window.TetikAndroid?.requestNotificationPermission();
}

export function sendAndroidTestNotification(): void {
  window.TetikAndroid?.sendTestNotification();
}

export function nativeHttpRequest(
  path: string,
  method: 'GET' | 'POST' | 'DELETE',
  body: string | undefined,
  timeoutMs: number,
): Promise<NativeHttpResult> {
  const bridge = typeof window !== 'undefined' ? window.TetikAndroid : undefined;
  if (!bridge) {
    return Promise.resolve({ status: 0, body: '', error: 'Android köprüsü yok' });
  }
  ensureNativeCallbacks();
  const reqId = `r${++reqCounter}`;
  return new Promise<NativeHttpResult>((resolve) => {
    const timer = globalThis.setTimeout(() => {
      pending.delete(reqId);
      resolve({ status: 0, body: '', error: 'İstek zaman aşımına uğradı' });
    }, timeoutMs + 1000);
    pending.set(reqId, (res) => {
      globalThis.clearTimeout(timer);
      resolve(res);
    });
    bridge.requestAsync(reqId, path, method, body ?? '', timeoutMs);
  });
}
