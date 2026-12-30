import { describe, expect, it } from 'vitest';
import {
  formatAgeTR,
  formatFixedInt,
  formatLots,
  formatLotsApi,
  formatMicroUsdt,
  formatPercent,
  formatTickLevel,
  formatTicks,
  microPnlTone,
  MINUS,
} from './format';

describe('integer money formatting', () => {
  it('formats micro-USDT in Turkish notation without float drift', () => {
    expect(formatMicroUsdt(103_720_000)).toBe('103,72');
    expect(formatMicroUsdt(1_234_567_890_000)).toBe('1.234.567,89');
    expect(formatMicroUsdt(-1_280_000, 2, true)).toBe(`${MINUS}1,28`);
    expect(formatMicroUsdt(300_000, 2, true)).toBe('+0,30');
    expect(formatMicroUsdt(0, 2, true)).toBe('0,00');
  });

  it('rounds half away from zero and avoids negative zero', () => {
    expect(formatMicroUsdt(1_005_000, 2, true)).toBe('+1,01');
    expect(formatMicroUsdt(-1_005_000, 2, true)).toBe(`${MINUS}1,01`);
    expect(formatMicroUsdt(-1_000, 2, true)).toBe('0,00');
    expect(formatMicroUsdt(4_999, 2, true)).toBe('0,00');
    expect(formatMicroUsdt(5_000, 2, true)).toBe('+0,01');
    expect(formatFixedInt(999_999_999_999_990_000n, 6, 2, false)).toBe('999.999.999.999,99');
    expect(formatFixedInt(999_999_999_999_999_000n, 6, 2, false)).toBe('1.000.000.000.000,00');
  });

  it('formats BTCUSDT ticks and levels accurately', () => {
    expect(formatTicks(689_515, 1)).toBe('68.951,5');
    expect(formatTicks(681_400, 1)).toBe('68.140,0');
    expect(formatTickLevel(684_120)).toBe('68.412');
    expect(formatTickLevel(689_515)).toBe('68.951,5');
  });

  it('formats lots for Turkish display and dot-decimal Go API', () => {
    expect(formatLots(3)).toBe('0,003');
    expect(formatLots(1_250)).toBe('1,250');
    expect(formatLotsApi(3)).toBe('0.003');
    expect(formatLotsApi(15)).toBe('0.015');
  });

  it('formats Turkish percentages with sign before percent symbol', () => {
    expect(formatPercent(1.8, 1)).toBe('+%1,8');
    expect(formatPercent(-0.9, 1)).toBe(`${MINUS}%0,9`);
    expect(formatPercent(0.021, 3)).toBe('+%0,021');
    expect(formatPercent(12, 0, false)).toBe('%12');
  });

  it('computes micro-USDT PnL tone using integer thresholds', () => {
    expect(microPnlTone(5_000)).toBe('up');
    expect(microPnlTone(-5_000)).toBe('dn');
    expect(microPnlTone(3_000)).toBe('ink');
    expect(microPnlTone(50_000, true)).toBe('mut');
  });

  it('formats durations into concise Turkish age strings', () => {
    expect(formatAgeTR(45_000)).toBe('45 sn');
    expect(formatAgeTR(120_000)).toBe('2 dk');
    expect(formatAgeTR(5_400_000)).toBe('1 sa 30 dk');
    expect(formatAgeTR(90_000_000)).toBe('1 gün');
  });
});
