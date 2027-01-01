import { describe, expect, it } from 'vitest';
import { buildActivity, buildPulse, noteTitle, outageAlert } from './activity';

const NOW = Date.UTC(2027, 0, 1, 8, 50);

describe('agent activity', () => {
  it('names a used-up plan and when it resets', () => {
    const a = outageAlert({ reason: 'provider_quota', limit: 'weekly', resets_at_ms: NOW }, 1, NOW)!;
    expect(a.title).toBe('Ajanlar durdu: Modelin haftalık kotası doldu');
    expect(a.detail).toContain('sıfırlanır');
    expect(outageAlert({ reason: 'provider_failure' }, 2, NOW)).toBeNull();
    expect(outageAlert({ reason: 'provider_failure' }, 3, NOW)).not.toBeNull();
    expect(outageAlert(null, 0, null)).toBeNull();
  });

  it('counts down to the next hourly decision only while the Trader works', () => {
    expect(buildPulse(NOW, NOW, null, null)).toMatchObject({ live: true, next: expect.stringContaining('10 dk') });
    expect(buildPulse(NOW, NOW, null, null, true).next).toContain('dakika');
    expect(buildPulse(NOW, NOW, 'durdu', null)).toEqual({ live: false, text: 'durdu', next: '' });
  });

  it('adds the newest decision once and keeps newest first', () => {
    const items = [{ id: 1, at: 10, kind: 'decision', text: '**No trade — wait.** More.' }];
    expect(buildActivity(items, { at_ms: 10, text: 'same' })).toHaveLength(1);
    const rows = buildActivity(items, { at_ms: 20, text: 'Short açtım. Neden' });
    expect(rows.map((r) => r.title)).toEqual(['Short açtım', 'No trade — wait']);
  });

  it('does not cut a title at a decimal point', () => {
    expect(noteTitle('Hedef 1.5R yakın. Bekle')).toBe('Hedef 1.5R yakın');
  });
});
