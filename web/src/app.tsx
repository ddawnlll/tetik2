// Top-level application shell: History API navigation, theme, keyboard shortcuts, overlays.

import { useEffect, useRef, useState } from 'preact/hooks';
import { Header } from './components/Header';
import { SearchModal } from './components/SearchModal';
import { TokenGate } from './components/TokenGate';
import { TodayScreen } from './screens/TodayScreen';
import { RadarScreen } from './screens/RadarScreen';
import { CoinScreen } from './screens/CoinScreen';
import { SourcesScreen } from './screens/SourcesScreen';
import { DeskScreen } from './screens/DeskScreen';
import { HistoryScreen } from './screens/HistoryScreen';
import { SettingsScreen } from './screens/SettingsScreen';
import { useDemoSource } from './data/demoSource';
import type { DemoStateKey } from './data/demoData';
import type { AppDataModel, ThemeMode } from './data/types';
import {
  buildPath,
  isDemoSearch,
  NAV_TABS,
  parseRoute,
  SCREEN_ORDER,
  type ScreenId,
} from './lib/router';

const DEMO_STATES: ReadonlySet<string> = new Set([
  'karda',
  'zararda',
  'yok',
  'limit',
  'koptu',
  'bos',
]);

function readInitialTheme(): ThemeMode {
  const params = new URLSearchParams(window.location.search);
  const t = params.get('tema');
  if (t === 'acik') return 'light';
  if (t === 'koyu') return 'dark';
  try {
    const saved = window.localStorage.getItem('tetik_theme');
    if (saved === 'light' || saved === 'dark') return saved;
  } catch {
    // ignore storage errors
  }
  return 'dark';
}

function readInitialDemoState(): DemoStateKey | undefined {
  const raw = new URLSearchParams(window.location.search).get('durum');
  if (raw && DEMO_STATES.has(raw)) return raw as DemoStateKey;
  return undefined;
}

function isReducedMotion(): boolean {
  return (
    typeof window !== 'undefined' &&
    typeof window.matchMedia === 'function' &&
    window.matchMedia('(prefers-reduced-motion: reduce)').matches
  );
}

interface ShellProps {
  model: AppDataModel;
  screen: ScreenId;
  theme: ThemeMode;
  leaving: boolean;
  navigated: boolean;
  dir: 'inr' | 'inl';
  menuOpen: boolean;
  searchOpen: boolean;
  onToggleMenu: () => void;
  onOpenSearch: () => void;
  onCloseSearch: () => void;
  onNavigate: (screen: ScreenId, extra?: { coin?: string }) => void;
  onAddAccount: () => void;
  onManageAccounts: () => void;
  onFlipTheme: () => void;
}

function Shell({
  model,
  screen,
  theme,
  leaving,
  navigated,
  dir,
  menuOpen,
  searchOpen,
  onToggleMenu,
  onOpenSearch,
  onCloseSearch,
  onNavigate,
  onAddAccount,
  onManageAccounts,
  onFlipTheme,
}: ShellProps) {
  const mainClass = `pad ${leaving ? 'out' : navigated ? dir : ''}`.trim();
  const rootClass = `tk${theme === 'light' ? ' light' : ''}${navigated ? ' nv' : ''}`;

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      const target = e.target as HTMLElement | null;
      if (target && (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA')) return;
      if (e.metaKey || e.ctrlKey || e.altKey) return;
      const num = Number(e.key);
      if (num >= 1 && num <= 6) {
        const tab = NAV_TABS[num - 1];
        if (tab) onNavigate(tab.id);
      } else if (e.key === '/') {
        e.preventDefault();
        onOpenSearch();
      } else if (e.key === 'Escape') {
        if (menuOpen) onToggleMenu();
      } else if (e.key.toLowerCase() === 't') {
        onFlipTheme();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [menuOpen, onNavigate, onOpenSearch, onToggleMenu, onFlipTheme]);

  return (
    <div class={rootClass}>
      <div class="tk-top-sticky">
        {model.isDemo ? (
          <div class="pad tk-banner" role="status">
            <span>Örnek veri</span>
          </div>
        ) : null}

        <Header
          screen={screen}
          menuOpen={menuOpen}
          onToggleMenu={onToggleMenu}
          onNavigate={(s) => onNavigate(s)}
          onOpenSearch={onOpenSearch}
          onAddAccount={onAddAccount}
          onManageAccounts={onManageAccounts}
          account={model.headerAccount}
          accounts={model.accounts}
          halt={model.halt}
        />
      </div>

      {model.alert ? (
        <div class="pad tk-alert" role="alert">
          <strong class="fw-600">{model.alert.title}</strong>
          <span>{model.alert.detail}</span>
        </div>
      ) : null}

      {model.headerAccount.real ? (
        <div class="pad tk-real-strip">
          <strong class="fw-600">Gerçek para.</strong> Bu hesap yalnızca izleniyor, buradan emir
          verilemez.
        </div>
      ) : null}

      {model.statusStrip ? (
        <div class="pad tk-status-strip" role="status">
          {model.statusStrip}
        </div>
      ) : null}

      <SearchModal
        open={searchOpen}
        coins={model.searchCoins}
        canWebSearch={model.canWebSearchFromModal}
        webSearchDisabledReason={model.webSearchModalReason}
        onClose={onCloseSearch}
        onWebSearch={model.onWebSearch}
      />

      {screen === 'bugun' ? <TodayScreen mainClass={mainClass} data={model.today} /> : null}
      {screen === 'radar' ? <RadarScreen mainClass={mainClass} data={model.radar} /> : null}
      {screen === 'coin' ? <CoinScreen mainClass={mainClass} data={model.coin} /> : null}
      {screen === 'kaynak' ? <SourcesScreen mainClass={mainClass} data={model.sources} /> : null}
      {screen === 'masa' ? <DeskScreen mainClass={mainClass} data={model.desk} /> : null}
      {screen === 'gecmis' ? <HistoryScreen mainClass={mainClass} data={model.history} /> : null}
      {screen === 'ayar' ? (
        <SettingsScreen
          mainClass={mainClass}
          data={model.settings}
          theme={theme}
          onFlipTheme={onFlipTheme}
        />
      ) : null}
    </div>
  );
}

function DemoApp() {
  const initialRoute = parseRoute(window.location.pathname, 'SOL');
  const [screen, setScreen] = useState<ScreenId>(initialRoute.screen);
  const [coinSym, setCoinSym] = useState<string>(initialRoute.coin);
  const [theme, setTheme] = useState<ThemeMode>(readInitialTheme);
  const [leaving, setLeaving] = useState(false);
  const [navigated, setNavigated] = useState(false);
  const [dir, setDir] = useState<'inr' | 'inl'>('inr');
  const [menuOpen, setMenuOpen] = useState(false);
  const [searchOpen, setSearchOpen] = useState(false);

  const leaveTimerRef = useRef<number | null>(null);
  const screenRef = useRef(screen);
  screenRef.current = screen;
  const coinRef = useRef(coinSym);
  coinRef.current = coinSym;

  const navigate = (nextScreen: ScreenId, extra?: { coin?: string }, push = true) => {
    const from = screenRef.current;
    const nextCoin = extra?.coin ?? coinRef.current;
    if (leaveTimerRef.current !== null) window.clearTimeout(leaveTimerRef.current);

    const land = () => {
      const nextDir: 'inr' | 'inl' =
        SCREEN_ORDER.indexOf(nextScreen) >= SCREEN_ORDER.indexOf(from) ? 'inr' : 'inl';
      setScreen(nextScreen);
      setCoinSym(nextCoin);
      setLeaving(false);
      setNavigated(true);
      setDir(nextDir);
      setMenuOpen(false);
      if (push) {
        const nextUrl = buildPath(nextScreen, nextCoin, window.location.search);
        if (window.location.pathname + window.location.search !== nextUrl) {
          window.history.pushState({ screen: nextScreen, coin: nextCoin }, '', nextUrl);
        }
      }
      if (nextScreen !== from) window.scrollTo(0, 0);
      if (nextScreen === 'masa') {
        demo.triggerDeskReplayIfFirst();
      }
    };

    if (nextScreen === from || isReducedMotion()) {
      land();
    } else {
      setLeaving(true);
      leaveTimerRef.current = window.setTimeout(land, 110);
    }
  };

  const demo = useDemoSource({
    initialState: readInitialDemoState(),
    screen,
    coinSym,
    onNavigate: (s, extra) => navigate(s, extra, true),
    onCloseMenu: () => setMenuOpen(false),
  });

  useEffect(() => {
    const onPopState = () => {
      const parsed = parseRoute(window.location.pathname, coinRef.current);
      navigate(parsed.screen, { coin: parsed.coin }, false);
    };
    window.addEventListener('popstate', onPopState);
    return () => {
      window.removeEventListener('popstate', onPopState);
      if (leaveTimerRef.current !== null) window.clearTimeout(leaveTimerRef.current);
    };
  }, []);

  const flipTheme = () => {
    setTheme((prev) => {
      const next = prev === 'light' ? 'dark' : 'light';
      try {
        window.localStorage.setItem('tetik_theme', next);
      } catch {
        // ignore
      }
      return next;
    });
  };

  return (
    <Shell
      model={demo.model}
      screen={screen}
      theme={theme}
      leaving={leaving}
      navigated={navigated}
      dir={dir}
      menuOpen={menuOpen}
      searchOpen={searchOpen}
      onToggleMenu={() => setMenuOpen((m) => !m)}
      onOpenSearch={() => {
        setMenuOpen(false);
        setSearchOpen(true);
      }}
      onCloseSearch={() => setSearchOpen(false)}
      onNavigate={(s, extra) => navigate(s, extra, true)}
      onAddAccount={demo.openAddAccount}
      onManageAccounts={demo.openManageAccounts}
      onFlipTheme={flipTheme}
    />
  );
}

export function App() {
  const demoMode = isDemoSearch(window.location.search);
  const [theme] = useState<ThemeMode>(readInitialTheme);
  if (demoMode) {
    return <DemoApp />;
  }
  return (
    <div class={`tk${theme === 'light' ? ' light' : ''}`}>
      <TokenGate onSubmit={() => {}} />
    </div>
  );
}
