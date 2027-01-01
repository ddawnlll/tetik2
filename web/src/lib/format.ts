// Integer fixed-point money and Turkish locale formatters.
// Money values (micro-USDT, ticks, lots) are kept as integers and formatted
// using BigInt arithmetic without float64 conversion.

export const MINUS = '\u2212'; // Unicode minus (−)

function addThousandsSep(intPart: string): string {
  return intPart.replace(/\B(?=(\d{3})+(?!\d))/g, '.');
}

/**
 * Formats a scaled integer value (value / 10^scale) with `decimals` fraction digits
 * using half-away-from-zero integer rounding and Turkish separators ('.' thousands, ',' decimal).
 */
export function formatFixedInt(
  value: number | bigint,
  scale: number,
  decimals: number,
  signed = false,
): string {
  const v = typeof value === 'bigint' ? value : BigInt(Math.trunc(value));
  const negative = v < 0n;
  const abs = negative ? -v : v;

  let scaled: bigint;
  if (decimals >= scale) {
    scaled = abs * 10n ** BigInt(decimals - scale);
  } else {
    const divisor = 10n ** BigInt(scale - decimals);
    const half = divisor / 2n;
    scaled = (abs + half) / divisor;
  }

  const prefix =
    scaled === 0n ? '' : negative ? MINUS : signed ? '+' : '';

  if (decimals === 0) {
    return prefix + addThousandsSep(scaled.toString());
  }

  const factor = 10n ** BigInt(decimals);
  const whole = scaled / factor;
  const frac = (scaled % factor).toString().padStart(decimals, '0');
  return `${prefix}${addThousandsSep(whole.toString())},${frac}`;
}

/** Formats micro-USDT (1e-6 USDT) into Turkish USDT display text. */
export function formatMicroUsdt(
  micro: number | bigint,
  decimals = 2,
  signed = false,
): string {
  return formatFixedInt(micro, 6, decimals, signed);
}

/** Formats BTCUSDT price ticks (1e-1 USDT) with explicit decimals (default 1). */
export function formatTicks(ticks: number | bigint, decimals = 1): string {
  return formatFixedInt(ticks, 1, decimals, false);
}

/** Formats BTCUSDT price ticks, omitting ',0' when on a whole dollar. */
export function formatTickLevel(ticks: number | bigint): string {
  const v = typeof ticks === 'bigint' ? ticks : BigInt(Math.trunc(ticks));
  return formatFixedInt(v, 1, v % 10n === 0n ? 0 : 1, false);
}

/** Formats BTCUSDT quantity lots (1e-3 BTC) in Turkish notation (e.g. '0,003'). */
export function formatLots(lots: number | bigint): string {
  return formatFixedInt(lots, 3, 3, false);
}

/** Formats lots for Go API fixed.Parse(value, 3) with ASCII dot (e.g. '0.003'). */
export function formatLotsApi(lots: number | bigint): string {
  const v = typeof lots === 'bigint' ? lots : BigInt(Math.trunc(lots));
  const abs = v < 0n ? -v : v;
  const whole = abs / 1000n;
  const frac = (abs % 1000n).toString().padStart(3, '0');
  return `${v < 0n ? '-' : ''}${whole.toString()}.${frac}`;
}

/** Formats a display decimal number (non-money metrics like R-multiples, percentages, scores). */
export function formatDecimal(n: number, decimals = 2): string {
  const fixed = Math.abs(n).toFixed(decimals);
  const [intPart = '0', fracPart] = fixed.split('.');
  return addThousandsSep(intPart) + (fracPart ? ',' + fracPart : '');
}

/** Formats a signed non-money decimal number with '+' or Unicode minus. */
export function formatSignedDecimal(n: number, decimals = 2): string {
  const rounded = Number(n.toFixed(decimals));
  const sign = rounded < 0 ? MINUS : rounded > 0 ? '+' : '';
  return sign + formatDecimal(n, decimals);
}

/** Formats a percentage in Turkish order: sign before '%', e.g. '+%1,8', '−%0,9'. */
export function formatPercent(n: number, decimals = 1, signed = true): string {
  if (!signed) {
    return '%' + formatDecimal(n, decimals);
  }
  return formatSignedDecimal(n, decimals).replace(/^([+\u2212]?)/, '$1%');
}

/** Formats altcoin prices with magnitude-appropriate precision (demo/non-BTC display). */
export function formatAltPrice(p: number): string {
  const d = p > 1000 ? 1 : p > 100 ? 2 : p > 10 ? 3 : p > 1 ? 4 : 5;
  return formatDecimal(p, d);
}

/** Semantic tone for a micro-USDT PnL value (matching design ±0.004 USDT threshold). */
export type Tone = 'up' | 'dn' | 'ink' | 'mut';

export function microPnlTone(micro: number | bigint, muted = false): Tone {
  if (muted) return 'mut';
  const v = typeof micro === 'bigint' ? micro : BigInt(Math.trunc(micro));
  if (v < -4000n) return 'dn';
  if (v > 4000n) return 'up';
  return 'ink';
}

export function decimalPnlTone(n: number, muted = false): Tone {
  if (muted) return 'mut';
  if (n < -0.004) return 'dn';
  if (n > 0.004) return 'up';
  return 'ink';
}

export function toneClass(tone: Tone): string {
  return `c-${tone}`;
}

const timeFmtTR = new Intl.DateTimeFormat('tr-TR', {
  timeZone: 'Europe/Istanbul',
  hour: '2-digit',
  minute: '2-digit',
  hour12: false,
});

const dateTimeFmtTR = new Intl.DateTimeFormat('tr-TR', {
  timeZone: 'Europe/Istanbul',
  day: 'numeric',
  month: 'long',
  hour: '2-digit',
  minute: '2-digit',
  hour12: false,
});

const dayNumFmtTR = new Intl.DateTimeFormat('tr-TR', {
  timeZone: 'Europe/Istanbul',
  day: 'numeric',
});

export function formatTimeTR(ms: number): string {
  return timeFmtTR.format(new Date(ms));
}

export function formatDateTimeTR(ms: number): string {
  return dateTimeFmtTR.format(new Date(ms));
}

export function formatDayNumberTR(ms: number): string {
  return dayNumFmtTR.format(new Date(ms));
}

/** Formats an age duration in milliseconds into concise Turkish text. */
export function formatAgeTR(ageMs: number): string {
  const safe = Math.max(0, Math.floor(ageMs));
  const sec = Math.floor(safe / 1000);
  if (sec < 60) return `${sec} sn`;
  const min = Math.floor(sec / 60);
  if (min < 60) return `${min} dk`;
  const hr = Math.floor(min / 60);
  const remMin = min % 60;
  if (hr < 24) return remMin > 0 ? `${hr} sa ${remMin} dk` : `${hr} sa`;
  const days = Math.floor(hr / 24);
  return `${days} gün`;
}

export function formatBytesTR(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${formatDecimal(bytes / 1024, 1)} KB`;
  return `${formatDecimal(bytes / (1024 * 1024), 1)} MB`;
}

/**
 * Computes the UTC day key (floor(ms / 86_400_000)), which aligns with
 * 00:00 UTC / 03:00 Turkey time per Kurallar.dc.html and guard_state.
 */
export function utcDayIndex(ms: number): number {
  return Math.floor(ms / 86_400_000);
}
