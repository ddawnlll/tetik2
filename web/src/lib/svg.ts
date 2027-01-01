// Pure SVG path builders for candlesticks and equity curves.

export interface OhlcCandle {
  o: number;
  h: number;
  l: number;
  c: number;
}

export interface CandlePaths {
  wick: string;
  up: string;
  dn: string;
}

export function buildCandlePaths(
  candles: readonly OhlcCandle[],
  xAt: (index: number) => number,
  yAt: (price: number) => number,
  width: number,
): CandlePaths {
  let wick = '';
  let up = '';
  let dn = '';

  candles.forEach((c, i) => {
    const cx = xAt(i);
    const a = yAt(Math.max(c.o, c.c));
    const b = Math.max(yAt(Math.min(c.o, c.c)), a + 0.5);
    wick += `M${cx.toFixed(1)} ${yAt(c.h).toFixed(2)}V${a.toFixed(2)}M${cx.toFixed(1)} ${b.toFixed(2)}V${yAt(c.l).toFixed(2)}`;
    const rect = `M${(cx - width / 2).toFixed(1)} ${a.toFixed(2)}h${width.toFixed(1)}V${b.toFixed(2)}h${(-width).toFixed(1)}z`;
    if (c.c >= c.o) {
      up += rect;
    } else {
      dn += rect;
    }
  });

  return {
    wick: wick || 'M0 0',
    up: up || 'M0 0',
    dn: dn || 'M0 0',
  };
}

export function sampleCandles(
  priceAt: (h: number) => number,
  h0: number,
  h1: number,
  step: number,
): OhlcCandle[] {
  const out: OhlcCandle[] = [];
  for (let h = h0; h < h1 - 1e-6; h += step) {
    const end = Math.min(h + step, h1);
    const o = priceAt(h);
    const c = priceAt(end);
    let hi = Math.max(o, c);
    let lo = Math.min(o, c);
    for (let k = 1; k < 12; k++) {
      const v = priceAt(h + ((end - h) * k) / 12);
      if (v > hi) hi = v;
      if (v < lo) lo = v;
    }
    out.push({ o, h: hi, l: lo, c });
  }
  return out;
}
