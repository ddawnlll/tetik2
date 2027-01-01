import { describe, expect, it } from 'vitest';
import { buildPath, isDemoSearch, parseRoute } from './router';

describe('History API route parser and builder', () => {
  it('maps all 7 screens and preserves ?demo query', () => {
    expect(parseRoute('/')).toEqual({ screen: 'bugun', coin: 'SOL' });
    expect(parseRoute('/radar')).toEqual({ screen: 'radar', coin: 'SOL' });
    expect(parseRoute('/coin/eth')).toEqual({ screen: 'coin', coin: 'ETH' });
    expect(parseRoute('/kaynaklar')).toEqual({ screen: 'kaynak', coin: 'SOL' });
    expect(parseRoute('/masa')).toEqual({ screen: 'masa', coin: 'SOL' });
    expect(parseRoute('/gecmis')).toEqual({ screen: 'gecmis', coin: 'SOL' });
    expect(parseRoute('/ayarlar')).toEqual({ screen: 'ayar', coin: 'SOL' });

    expect(buildPath('coin', 'btc', '?demo')).toBe('/coin/BTC?demo');
    expect(buildPath('masa', 'SOL', '?demo')).toBe('/masa?demo');
    expect(isDemoSearch('?demo')).toBe(true);
    expect(isDemoSearch('?demo=1&tema=acik')).toBe(true);
    expect(isDemoSearch('')).toBe(false);
  });
});
