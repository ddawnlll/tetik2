// Top-level application shell: History API navigation, theme, keyboard shortcuts, overlays.
// Clean separation between demo mode (/?demo, zero network) and live mode (sessionStorage Bearer token).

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
import { apiFetchJson, apiLogin, apiLogout, type ApiShadowView } from './data/api';
import { useDemoSource } from './data/demoSource';
import { useLiveSource } from './data/liveSource';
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
import {
  clearAndroidSession,
  getAndroidState,
  isAndroidApp,
  saveAndroidSessionToken,
  syncNativeTheme,
} from './lib/platform';
import { CircleAlert, FlaskConical, TriangleAlert } from 'lucide-preact';
import { Icon } from './components/Icon';
import { SetupDialog } from './components/SetupDialog';
import { useDemoModels, useLiveModels, type ModelsController } from './data/models';
import { useDemoSetup, useLiveSetup, type SetupController } from './data/setup';

const TOKEN_STORAGE_KEY = 'tetik_kasa_token';
const SETUP_SEEN_KEY = 'tetik_setup_seen';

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

function readSessionToken(): string {
  if (isAndroidApp()) {
    return getAndroidState()?.hasSession ? '__native__' : '';
  }
  try {
    return window.sessionStorage.getItem(TOKEN_STORAGE_KEY) ?? '';
  } catch {
    return '';
  }
}

function writeSessionToken(token: string): void {
  if (isAndroidApp()) {
    saveAndroidSessionToken(token === '__native__' ? '' : token);
    return;
  }
  try {
    if (token) window.sessionStorage.setItem(TOKEN_STORAGE_KEY, token);
    else window.sessionStorage.removeItem(TOKEN_STORAGE_KEY);
  } catch {
    // ignore storage errors
  }
}

function isReducedMotion(): boolean {
  return (
    typeof window !== 'undefined' &&
    typeof window.matchMedia === 'function' &&
    window.matchMedia('(prefers-reduced-motion: reduce)').matches
  );
}

interface NavigationController {
  screen: ScreenId;
  coinSym: string;
  theme: ThemeMode;
  leaving: boolean;
  navigated: boolean;
  dir: 'inr' | 'inl';
  menuOpen: boolean;
  searchOpen: boolean;
  setMenuOpen: (v: boolean | ((p: boolean) => boolean)) => void;
  setSearchOpen: (v: boolean) => void;
  navigate: (nextScreen: ScreenId, extra?: { coin?: string }, push?: boolean) => void;
  flipTheme: () => void;
}

function useNavigation(fallbackCoin: string, onEnterMasa?: () => void): NavigationController {
  const initialRoute = parseRoute(window.location.pathname, fallbackCoin);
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
  const masaCbRef = useRef(onEnterMasa);
  masaCbRef.current = onEnterMasa;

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
        masaCbRef.current?.();
      }
    };

    if (nextScreen === from || isReducedMotion()) {
      land();
    } else {
      setLeaving(true);
      leaveTimerRef.current = window.setTimeout(land, 110);
    }
  };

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

  useEffect(() => {
    syncNativeTheme(theme);
  }, [theme]);

  useEffect(() => {
    const onNativeNav = (route: string) => {
      const parsed = parseRoute(route, coinRef.current);
      navigate(parsed.screen, { coin: parsed.coin }, true);
    };
    window.__tetikNativeNavigate = onNativeNav;
    return () => {
      if (window.__tetikNativeNavigate === onNativeNav) {
        delete window.__tetikNativeNavigate;
      }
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

  return {
    screen,
    coinSym,
    theme,
    leaving,
    navigated,
    dir,
    menuOpen,
    searchOpen,
    setMenuOpen,
    setSearchOpen,
    navigate,
    flipTheme,
  };
}

interface ShellProps {
  model: AppDataModel;
  nav: NavigationController;
  onAddAccount: () => void;
  onManageAccounts: () => void;
  setup: SetupController;
  models: ModelsController;
}

function Shell({ model, nav, onAddAccount, onManageAccounts, setup, models }: ShellProps) {
  const [setupOpen, setSetupOpen] = useState(false);

  // First run: open the setup window once per browser while no key is stored.
  useEffect(() => {
    if (model.isDemo || setup.phase !== 'ready' || setup.items.some((c) => c.configured)) return;
    try {
      if (window.localStorage.getItem(SETUP_SEEN_KEY)) return;
      window.localStorage.setItem(SETUP_SEEN_KEY, '1');
    } catch {
      return;
    }
    setSetupOpen(true);
  }, [setup.phase]);

  const mainClass = `pad ${nav.leaving ? 'out' : nav.navigated ? nav.dir : ''}`.trim();
  const rootClass = `tk${nav.theme === 'light' ? ' light' : ''}${nav.navigated ? ' nv' : ''}`;

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      const target = e.target as HTMLElement | null;
      if (target && (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA')) return;
      if (e.metaKey || e.ctrlKey || e.altKey) return;
      const num = Number(e.key);
      if (num >= 1 && num <= 6) {
        const tab = NAV_TABS[num - 1];
        if (tab) nav.navigate(tab.id);
      } else if (e.key === '/') {
        e.preventDefault();
        nav.setMenuOpen(false);
        nav.setSearchOpen(true);
      } else if (e.key === 'Escape') {
        if (nav.menuOpen) nav.setMenuOpen(false);
      } else if (e.key.toLowerCase() === 't') {
        nav.flipTheme();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [nav.menuOpen]);

  return (
    <div class={rootClass}>
      <div class="tk-top-sticky">
        {model.isDemo ? (
          <div class="pad tk-banner" role="status">
            <span class="tk-setup-state">
              <Icon as={FlaskConical} size={16} />
              Örnek veri
            </span>
          </div>
        ) : null}

        <Header
          screen={nav.screen}
          menuOpen={nav.menuOpen}
          onToggleMenu={() => nav.setMenuOpen((m) => !m)}
          onNavigate={(s) => nav.navigate(s)}
          onOpenSearch={() => {
            nav.setMenuOpen(false);
            nav.setSearchOpen(true);
          }}
          onAddAccount={onAddAccount}
          onManageAccounts={onManageAccounts}
          account={model.headerAccount}
          accounts={model.accounts}
          halt={model.halt}
        />
      </div>

      {model.alert ? (
        <div class="pad tk-alert" role="alert">
          <Icon as={TriangleAlert} size={20} />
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
          <Icon as={CircleAlert} size={16} />
          {model.statusStrip}
        </div>
      ) : null}

      <SearchModal
        open={nav.searchOpen}
        coins={model.searchCoins}
        canWebSearch={model.canWebSearchFromModal}
        webSearchDisabledReason={model.webSearchModalReason}
        onClose={() => nav.setSearchOpen(false)}
        onWebSearch={model.onWebSearch}
      />

      <SetupDialog open={setupOpen} setup={setup} onClose={() => setSetupOpen(false)} />

      {nav.screen === 'bugun' ? <TodayScreen mainClass={mainClass} data={model.today} /> : null}
      {nav.screen === 'radar' ? <RadarScreen mainClass={mainClass} data={model.radar} /> : null}
      {nav.screen === 'coin' ? <CoinScreen mainClass={mainClass} data={model.coin} /> : null}
      {nav.screen === 'kaynak' ? <SourcesScreen mainClass={mainClass} data={model.sources} /> : null}
      {nav.screen === 'masa' ? <DeskScreen mainClass={mainClass} data={model.desk} /> : null}
      {nav.screen === 'gecmis' ? <HistoryScreen mainClass={mainClass} data={model.history} /> : null}
      {nav.screen === 'ayar' ? (
        <SettingsScreen
          mainClass={mainClass}
          data={model.settings}
          theme={nav.theme}
          onFlipTheme={nav.flipTheme}
          setup={setup}
          models={models}
          onOpenSetup={() => setSetupOpen(true)}
        />
      ) : null}
    </div>
  );
}

function DemoApp() {
  const triggerRef = useRef<() => void>(() => {});
  const nav = useNavigation('SOL', () => triggerRef.current());
  const demo = useDemoSource({
    initialState: readInitialDemoState(),
    screen: nav.screen,
    coinSym: nav.coinSym,
    onNavigate: (s, extra) => nav.navigate(s, extra, true),
    onCloseMenu: () => nav.setMenuOpen(false),
  });
  const setup = useDemoSetup();
  const models = useDemoModels();
  triggerRef.current = demo.triggerDeskReplayIfFirst;

  return (
    <Shell
      model={demo.model}
      nav={nav}
      onAddAccount={demo.openAddAccount}
      onManageAccounts={demo.openManageAccounts}
      setup={setup}
      models={models}
    />
  );
}

function LiveSession({
  token,
  onUnauthorized,
  onLogout,
}: {
  token: string;
  onUnauthorized: () => void;
  onLogout: () => void;
}) {
  const nav = useNavigation('BTC');
  const setup = useLiveSetup(token, onUnauthorized);
  const models = useLiveModels(
    token,
    setup.items.map((i) => (i.configured ? i.id : '')).join(),
    onUnauthorized,
  );
  const model = useLiveSource({
    token,
    coinSym: nav.coinSym,
    onNavigate: (s, extra) => nav.navigate(s, extra, true),
    onUnauthorized,
    onLogout,
  });

  return (
    <Shell
      model={model}
      nav={nav}
      setup={setup}
      models={models}
      onAddAccount={() => {
        nav.setMenuOpen(false);
        model.settings.onStartAdd();
        nav.navigate('ayar');
      }}
      onManageAccounts={() => {
        nav.setMenuOpen(false);
        model.settings.newAccount.onCancel();
        nav.navigate('ayar');
      }}
    />
  );
}

function LiveApp({ onOpenDemo }: { onOpenDemo: () => void }) {
  const [token, setToken] = useState<string>(readSessionToken);
  const [authError, setAuthError] = useState<string | undefined>(undefined);
  const [checking, setChecking] = useState(false);
  const [theme] = useState<ThemeMode>(readInitialTheme);

  useEffect(() => {
    syncNativeTheme(theme);
  }, [theme]);

  const handleLogin = async (username: string, password: string) => {
    setChecking(true);
    setAuthError(undefined);
    const res = await apiLogin(username, password);
    setChecking(false);
    if (res.kind === 'ok') {
      if (isAndroidApp()) {
        saveAndroidSessionToken(res.token);
        setToken('__native__');
      } else {
        writeSessionToken(res.token);
        setToken(res.token);
      }
      return;
    }
    if (res.kind === 'invalid') {
      setAuthError(res.message ?? 'Kullanıcı adı veya şifre hatalı.');
      return;
    }
    if (res.kind === 'rate_limited') {
      setAuthError(res.message ?? 'Çok fazla hatalı giriş denemesi. Biraz bekleyip tekrar dene.');
      return;
    }
    if (res.kind === 'not_configured') {
      setAuthError(
        'Sunucuda kullanıcı adı/şifre tanımlı değil (KASA_USER ve KASA_PASSWORD). Token ile bağlanabilirsin.',
      );
      return;
    }
    setAuthError(`Sunucuya ulaşılamadı: ${res.error}`);
  };

  const handleSubmitToken = async (candidate: string) => {
    setChecking(true);
    setAuthError(undefined);
    if (isAndroidApp()) {
      saveAndroidSessionToken(candidate);
    }
    const res = await apiFetchJson<ApiShadowView>('/api/shadow', candidate);
    setChecking(false);
    if (res.kind === 'unauthorized') {
      if (isAndroidApp()) clearAndroidSession();
      setAuthError('Token geçersiz.');
      return;
    }
    if (res.kind === 'network_error') {
      if (isAndroidApp()) clearAndroidSession();
      setAuthError(`Sunucuya ulaşılamadı: ${res.error}`);
      return;
    }
    // 200, 404 (missing shadow file), or 503 (unreadable shadow file) all prove the Bearer token passed auth.
    if (isAndroidApp()) {
      setToken('__native__');
    } else {
      writeSessionToken(candidate);
      setToken(candidate);
    }
  };

  const handleUnauthorized = () => {
    if (isAndroidApp()) clearAndroidSession();
    else writeSessionToken('');
    setToken('');
    setAuthError('Oturum süresi doldu veya geçersiz.');
  };

  const handleLogout = () => {
    const active = token;
    setToken('');
    setAuthError(undefined);
    if (isAndroidApp()) {
      void apiLogout('').finally(() => clearAndroidSession());
    } else {
      writeSessionToken('');
      void apiLogout(active);
    }
  };

  if (!token) {
    return (
      <div class={`tk${theme === 'light' ? ' light' : ''}`}>
        <TokenGate
          error={authError}
          checking={checking}
          onLogin={handleLogin}
          onSubmitToken={handleSubmitToken}
          onOpenDemo={onOpenDemo}
        />
      </div>
    );
  }

  return (
    <LiveSession
      token={token}
      onUnauthorized={handleUnauthorized}
      onLogout={handleLogout}
    />
  );
}

export function App() {
  const [demoOverride, setDemoOverride] = useState(() => isDemoSearch(window.location.search));
  if (demoOverride) {
    return <DemoApp />;
  }
  return <LiveApp onOpenDemo={() => setDemoOverride(true)} />;
}
