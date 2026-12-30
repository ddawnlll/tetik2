import { describe, expect, it, vi } from 'vitest';
import { apiLogin, apiLogout } from '../data/api';

describe('login and logout API client', () => {
  it('returns ephemeral token on 200 and handles 401, 429, 404 cleanly', async () => {
    const okFetch = vi.fn(
      async () => new Response(JSON.stringify({ token: 'abc', expires_at_ms: 999 }), { status: 200 }),
    ) as unknown as typeof fetch;
    expect(await apiLogin('u', 'p', okFetch)).toEqual({ kind: 'ok', token: 'abc', expiresAtMs: 999 });

    const badFetch = vi.fn(
      async () => new Response(JSON.stringify({ error: 'Hatalı' }), { status: 401 }),
    ) as unknown as typeof fetch;
    expect(await apiLogin('u', 'bad', badFetch)).toEqual({ kind: 'invalid', message: 'Hatalı' });

    const rateFetch = vi.fn(
      async () => new Response(JSON.stringify({ error: 'Bekle' }), { status: 429 }),
    ) as unknown as typeof fetch;
    expect(await apiLogin('u', 'p', rateFetch)).toEqual({ kind: 'rate_limited', message: 'Bekle' });

    const missingFetch = vi.fn(
      async () => new Response('{}', { status: 404 }),
    ) as unknown as typeof fetch;
    expect(await apiLogin('u', 'p', missingFetch)).toEqual({ kind: 'not_configured' });

    const outFetch = vi.fn(async () => new Response(null, { status: 204 })) as unknown as typeof fetch;
    await apiLogout('abc', outFetch);
    expect(outFetch).toHaveBeenCalledTimes(1);
  });
});
