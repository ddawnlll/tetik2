// History API router for the 7 screens (no router package).

export type ScreenId = 'bugun' | 'radar' | 'coin' | 'kaynak' | 'masa' | 'gecmis' | 'ayar';
export type NavScreenId = Exclude<ScreenId, 'coin'>;

export const SCREEN_ORDER: readonly ScreenId[] = [
  'bugun',
  'radar',
  'coin',
  'kaynak',
  'masa',
  'gecmis',
  'ayar',
];

export const NAV_TABS: ReadonlyArray<{ id: NavScreenId; label: string }> = [
  { id: 'bugun', label: 'Bugün' },
  { id: 'radar', label: 'Radar' },
  { id: 'kaynak', label: 'Kaynaklar' },
  { id: 'masa', label: 'Masa' },
  { id: 'gecmis', label: 'Geçmiş' },
  { id: 'ayar', label: 'Ayarlar' },
];

export interface RouteState {
  screen: ScreenId;
  coin: string;
}

const PATH_TO_SCREEN: Record<string, ScreenId> = {
  '/': 'bugun',
  '/radar': 'radar',
  '/kaynaklar': 'kaynak',
  '/masa': 'masa',
  '/gecmis': 'gecmis',
  '/ayarlar': 'ayar',
};

const SCREEN_TO_PATH: Record<NavScreenId, string> = {
  bugun: '/',
  radar: '/radar',
  kaynak: '/kaynaklar',
  masa: '/masa',
  gecmis: '/gecmis',
  ayar: '/ayarlar',
};

export function parseRoute(pathname: string, fallbackCoin = 'SOL'): RouteState {
  const clean = pathname.replace(/\/+$/, '') || '/';
  if (clean.startsWith('/coin/')) {
    const sym = decodeURIComponent(clean.slice('/coin/'.length)).toUpperCase();
    if (/^[A-Z0-9]{1,12}$/.test(sym)) {
      return { screen: 'coin', coin: sym };
    }
    return { screen: 'coin', coin: fallbackCoin };
  }
  const screen = PATH_TO_SCREEN[clean];
  if (screen) {
    return { screen, coin: fallbackCoin };
  }
  return { screen: 'bugun', coin: fallbackCoin };
}

export function buildPath(screen: ScreenId, coin: string, search: string): string {
  const base =
    screen === 'coin'
      ? `/coin/${encodeURIComponent(coin.toUpperCase())}`
      : SCREEN_TO_PATH[screen];
  return search ? `${base}${search}` : base;
}

export function isDemoSearch(search: string): boolean {
  const params = new URLSearchParams(search);
  return params.has('demo');
}
