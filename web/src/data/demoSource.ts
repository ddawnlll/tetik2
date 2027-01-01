// Interactive demo data source (zero network requests).
// Faithful behavioral port of Main.dc.html.

import { buildAccounts } from './accounts';
import { useEffect, useRef, useState } from 'preact/hooks';
import {
  ACCOUNT_TYPE_INFO,
  DEMO_BASE_USDT,
  DEMO_CANDIDATES,
  DEMO_COINS,
  DEMO_DAYS,
  DEMO_DESKS,
  DEMO_HISTORY,
  DEMO_KIND_LABELS,
  DEMO_LESSONS,
  DEMO_NOW,
  DEMO_PATH,
  DEMO_PHASE_LABELS,
  DEMO_POSTS,
  DEMO_REPLIES,
  DEMO_ROLES,
  DEMO_ROUND_TITLES,
  DEMO_SOURCE_CARDS,
  DEMO_TRADES,
  DEMO_WAKES,
  DEMO_WATCH_CONDITIONS,
  INITIAL_DEMO_ACCOUNTS,
  type DemoAccount,
  type DemoCoin,
  type DemoDeskData,
  type DemoStateKey,
  type DemoTrade,
} from './demoData';
import type {
  AccountType,
  AppDataModel,
  DeskMessageItem,
  DeskRoundItem,
  EquityLevelLabel,
  HistoryDayBar,
  HistoryEpisodeRow,
  SourcePostItem,
} from './types';
import {
  decimalPnlTone,
  formatAltPrice,
  formatDecimal,
  formatLots,
  formatMicroUsdt,
  formatPercent,
  formatSignedDecimal,
  MINUS,
} from '../lib/format';
import { buildCandlePaths, sampleCandles } from '../lib/svg';
import type { ScreenId } from '../lib/router';

interface DemoOrder {
  id: number;
  acc: string;
  sym: string;
  title: string;
  detail: string;
}

interface DemoTalkMsg {
  id: number;
  wake: number;
  who: string;
  kind: string;
  md: string;
  live?: boolean;
}

interface DemoWebSearch {
  q: string;
  step: number;
  live: boolean;
}

function toMicro(usdt: number): number {
  return Math.round(usdt * 1_000_000);
}

function toTicks(price: number): number {
  return Math.round(price * 10);
}

function hourToX(h: number): number {
  return (h / 24) * 100;
}

function eqToY(e: number): number {
  return ((108 - e) / 18) * 100;
}

function priceAtPath(path: ReadonlyArray<readonly [number, number]>, h: number): number {
  let i = 1;
  while (i < path.length - 1 && (path[i]?.[0] ?? 0) < h) i++;
  const prev = path[i - 1] ?? [0, 68200];
  const next = path[i] ?? prev;
  const [a, p] = prev;
  const [b, q] = next;
  const span = b - a || 1;
  const u = Math.max(0, Math.min(1, (h - a) / span));
  return (
    p +
    (q - p) * u +
    26 * (Math.sin(h * 37.7) + Math.sin(h * 91.3)) * 4 * u * (1 - u) * Math.min(1, span * 2)
  );
}

function tradeFee(px: number, lots: number, bps: number): number {
  return (px * lots * 0.001 * bps) / 10000;
}

function tradePnl(t: DemoTrade, px: number, closeBps = 0): number {
  return (
    t.dir * (px - t.en) * t.lots * 0.001 -
    tradeFee(t.en, t.lots, 2) -
    (closeBps ? tradeFee(px, t.lots, closeBps) : 0)
  );
}

function closedTradePnl(t: DemoTrade): number {
  return tradePnl(t, t.ex ?? t.en, t.mk ? 2 : 5);
}

function clockFromHour(h: number): string {
  const m = Math.round((h + 3) * 60);
  return `${String(Math.floor(m / 60)).padStart(2, '0')}:${String(m % 60).padStart(2, '0')}`;
}

function studyCoin(c: DemoCoin): ReadonlyArray<readonly [string, string, string]> {
  const cand = DEMO_CANDIDATES.find((x) => x.symbol === `${c.sym}USDT`);
  let tot = 0;
  if (cand) {
    const [a, b, e, x, t] = cand.scores;
    tot = Math.floor((a * 30 + b * 30 + e * 20 + x * 20) / 100) - Math.floor((t * 35) / 100);
  }
  const verdict = cand
    ? tot >= 68
      ? 'Simülasyonda denenebilir'
      : tot >= 45
        ? 'İzle, henüz girme'
        : 'Uzak dur'
    : Math.abs(c.r4) >= 1.5
      ? 'İzle, henüz girme'
      : 'Şimdilik bir şey yok';

  return [
    [
      'Radar',
      'ölçtü',
      `| Ölçü | Değer |\n| 1 saat | ${formatPercent(c.r1)} |\n| 4 saat | ${formatPercent(c.r4)} |\n| 24 saat | ${formatPercent(c.r24)} |\n| Funding | ${formatPercent(c.funding, 3)} |` +
        (cand ? `\nPuan **${tot}**. Hazır eşiği 68.` : '\nRadarın aday listesinde değil.'),
    ],
    [
      'Yapı',
      'piyasa yapısı',
      cand
        ? cand.why
        : c.r4 > 1
          ? '**Hafif yukarı.** Dipler yükseliyor ama kırılım yok.'
          : c.r4 < -1
            ? '**Aşağı.** Son tepeler düşüyor, alıcı görünmüyor.'
            : '**Yatay.** Bandın ortasında, kenara gelmesi gerek.',
    ],
    [
      'Şüpheci',
      'itiraz',
      c.r4 > 8
        ? '> Hareketin çoğu geride kaldı.\nGeç giren, erken girenin çıkış likiditesi olur.'
        : c.funding > 0.015
          ? '> Long tarafı kalabalık.\nFunding yüksekken küçük bir düşüş zincirleme stop çalıştırır.'
          : '> Hacim gelmeden bu yalnızca bir beklenti.\nBeklemek burada bir şey kaybettirmez.',
    ],
    [
      'Trader',
      'sonuç',
      `## ${verdict}\n**Fikrimi ne değiştirir:** ${
        cand ? cand.flip : `${formatAltPrice(c.price * (c.r4 < -1 ? 1.02 : 1.015))} üstünde 1 saatlik kapanış.`
      }`,
    ],
  ];
}

function isReducedMotion(): boolean {
  return (
    typeof window !== 'undefined' &&
    typeof window.matchMedia === 'function' &&
    window.matchMedia('(prefers-reduced-motion: reduce)').matches
  );
}

export interface UseDemoOptions {
  initialState?: DemoStateKey;
  screen: ScreenId;
  coinSym: string;
  onNavigate: (screen: ScreenId, extra?: { coin?: string }) => void;
  onCloseMenu: () => void;
}

const DEMO_ACCOUNTS = buildAccounts(
  {
    available: true,
    age_ms: 20_000,
    config: { start_micro_usdt: 100_000_000 },
    wallet_micro_usdt: 101_840_000,
    max_drawdown_micro_usdt: 2_110_000,
    unrealized_micro_usdt: 370_000,
    signals: 6,
    stats: { trades: 4, wins: 2 },
    positions: [
      { symbol: 'SOLUSDT', side: 'short', entry_ms: 1, entry_e8: 14_210_000_000, stop_e8: 14_530_000_000, target_e8: 13_250_000_000 },
    ],
    trades: [],
  },
  [],
  null,
  true,
  'gemini-neon',
);

export function useDemoSource(opts: UseDemoOptions): {
  model: AppDataModel;
  triggerDeskReplayIfFirst: () => void;
  openAddAccount: () => void;
  openManageAccounts: () => void;
} {
  const overrideDurum = opts.initialState;
  const [tick, setTick] = useState(0);
  const [selWake, setSelWake] = useState(11);
  const [tf, setTf] = useState(2);
  const [candIdx, setCandIdx] = useState(0);
  const [radarTab, setRadarTab] = useState<'candidates' | 'watchlist'>('candidates');
  const [epIdx, setEpIdx] = useState(0);
  const [draft, setDraft] = useState('');
  const [sizeLots, setSizeLots] = useState(3);
  const [sizeSaved, setSizeSaved] = useState(false);
  const [deskWake, setDeskWake] = useState(8);
  const [deskStep, setDeskStep] = useState(99);
  const [deskWho, setDeskWho] = useState('');
  const [talk, setTalk] = useState<DemoTalkMsg[]>([]);
  const [accounts, setAccounts] = useState<DemoAccount[]>(() => [...INITIAL_DEMO_ACCOUNTS]);
  const [activeAccId, setActiveAccId] = useState('a1');
  const [lookAccId, setLookAccId] = useState('a1');
  const [adding, setAdding] = useState(false);
  const [newAcc, setNewAcc] = useState<{ type: AccountType; name: string; start: number }>({
    type: 'paper',
    name: '',
    start: 100,
  });
  const [halted, setHalted] = useState(false);
  const [watch, setWatch] = useState<Record<string, number[]>>({
    SOL: [0, 1],
    HYPE: [0],
    ZEC: [1, 2],
  });
  const [analysisStep, setAnalysisStep] = useState<Record<string, number>>({ SOL: 99, BTC: 99 });
  const [ticket, setTicket] = useState<{ side: 'Long' | 'Short'; risk: number; stop: number; tgt: number }>({
    side: 'Long',
    risk: 1,
    stop: 2,
    tgt: 2,
  });
  const [orders, setOrders] = useState<DemoOrder[]>([]);
  const [followedPosts, setFollowedPosts] = useState<number[]>([1, 5]);
  const [selectedPostId, setSelectedPostId] = useState(1);
  const [postTab, setPostTab] = useState<0 | 1 | 2>(0);
  const [topics, setTopics] = useState<string[]>(['Solana ağ güncellemesi', 'ABD faiz kararı']);
  const [webQuery, setWebQuery] = useState('');
  const [webSearch, setWebSearch] = useState<DemoWebSearch | null>(null);

  const seenDeskRef = useRef(false);
  const deskTimerRef = useRef<number | null>(null);
  const webTimerRef = useRef<number | null>(null);
  const stepFinRef = useRef(0);
  const stepNeedRef = useRef(0);
  const deskStepRef = useRef(deskStep);
  deskStepRef.current = deskStep;

  const activeAccount = accounts.find((a) => a.id === activeAccId) ?? accounts[0]!;
  const durum: DemoStateKey =
    activeAccount.id === 'a1' && overrideDurum && DEMO_PATH[overrideDurum]
      ? overrideDurum
      : activeAccount.d;

  // Wobble ticker (every 2.4s when motion enabled and not koptu)
  useEffect(() => {
    if (isReducedMotion() || durum === 'koptu') return;
    const id = window.setInterval(() => setTick((t) => t + 1), 2400);
    return () => window.clearInterval(id);
  }, [durum]);

  useEffect(() => {
    return () => {
      if (deskTimerRef.current !== null) window.clearTimeout(deskTimerRef.current);
      if (webTimerRef.current !== null) window.clearTimeout(webTimerRef.current);
    };
  }, []);

  const getDeskData = (wakeIndex: number): DemoDeskData => {
    const wk = DEMO_WAKES[durum];
    const entry = wk[wakeIndex] ?? wk[11]!;
    const preset =
      durum !== 'limit' && durum !== 'bos' && (durum !== 'yok' || wakeIndex === 2)
        ? DEMO_DESKS[wakeIndex]
        : undefined;
    if (preset) return preset;
    return {
      title: entry[0],
      solo: true,
      calls: ['1 çağrı', '6,1 bin', '0,002 USD', '4 sn'],
      steps: [
        [
          {
            r: 'k',
            who: 'Trader',
            kind: 'masayı toplamadı',
            md: `${entry[1]}\n**Fikrimi ne değiştirir:** ${entry[2]}`,
          },
        ],
      ],
    };
  };

  const beginDeskStep = (k: number, wakeIndex = deskWake) => {
    if (deskTimerRef.current !== null) window.clearTimeout(deskTimerRef.current);
    const steps = getDeskData(wakeIndex).steps;
    if (k >= steps.length) {
      setDeskStep(99);
      return;
    }
    stepFinRef.current = 0;
    const curStep = steps[k] ?? [];
    stepNeedRef.current = curStep.filter((m) => !!m.md).length;
    setDeskStep(k);
    if (stepNeedRef.current === 0) {
      deskTimerRef.current = window.setTimeout(() => beginDeskStep(k + 1, wakeIndex), 1100);
    }
  };

  const markDeskDone = (k: number, wakeIndex: number) => {
    if (deskStepRef.current !== k) return;
    stepFinRef.current += 1;
    if (stepFinRef.current >= stepNeedRef.current) {
      deskTimerRef.current = window.setTimeout(() => beginDeskStep(k + 1, wakeIndex), 480);
    }
  };

  const triggerDeskReplayIfFirst = () => {
    if (!seenDeskRef.current && !isReducedMotion()) {
      seenDeskRef.current = true;
      setDeskStep(-1);
      deskTimerRef.current = window.setTimeout(() => beginDeskStep(0, deskWake), 380);
    }
  };

  const runWebSearch = (rawQuery: string) => {
    const q = rawQuery.trim();
    if (!q) return;
    if (webTimerRef.current !== null) window.clearTimeout(webTimerRef.current);
    setWebQuery('');
    const calm = isReducedMotion();
    setWebSearch({ q, step: calm ? 3 : 0, live: !calm });
    if (!calm) {
      const advance = (n: number) => {
        webTimerRef.current = window.setTimeout(() => {
          setWebSearch((prev) => (prev ? { ...prev, step: n } : null));
          if (n < 3) advance(n + 1);
        }, 650);
      };
      advance(1);
    }
  };

  const switchAccount = (id: string) => {
    if (deskTimerRef.current !== null) window.clearTimeout(deskTimerRef.current);
    setActiveAccId(id);
    setLookAccId(id);
    setSelWake(11);
    setDeskWake(8);
    setDeskStep(99);
    setDeskWho('');
    setHalted(false);
    opts.onCloseMenu();
  };

  const toggleWatch = (sym: string) => {
    setWatch((prev) => {
      const next = { ...prev };
      if (next[sym]) delete next[sym];
      else next[sym] = [0, 1];
      return next;
    });
  };

  // --- Computations (matching Main.dc.html) ---
  const lost = durum === 'koptu';
  const end = lost ? 11.35 : DEMO_NOW;
  const path = DEMO_PATH[durum];
  const trs = DEMO_TRADES[durum];
  const wk = DEMO_WAKES[durum];
  const wob = lost
    ? 0
    : Math.round((70 * Math.sin(tick / 3) + 45 * Math.sin(tick / 1.3)) * (durum === 'karda' ? 10 : 4)) / 10;
  const fPrice = (h: number) => priceAtPath(path, h) + (h >= end - 1e-6 ? wob : 0);
  const px = Math.round(fPrice(end) * 10) / 10;

  const eqAt = (h: number) =>
    trs.reduce(
      (e, t) => (h < t.a ? e : e + (t.b && h >= t.b ? closedTradePnl(t) : tradePnl(t, fPrice(h)))),
      DEMO_BASE_USDT,
    );

  const openPos = trs.find((t) => !t.b);
  const eq = eqAt(end);
  const day = eq - DEMO_BASE_USDT;
  const openPnl = openPos ? openPos.dir * (px - openPos.en) * openPos.lots * 0.001 : 0;
  const realized = trs.reduce(
    (e, t) => e + (t.b ? closedTradePnl(t) : -tradeFee(t.en, t.lots, 2)),
    0,
  );
  const scaleK = (activeAccount.start ?? DEMO_BASE_USDT) / DEMO_BASE_USDT;
  const lim = (DEMO_BASE_USDT * activeAccount.dl) / 100;
  const left = Math.max(0, lim + realized);
  const wallet = DEMO_BASE_USDT + (openPos ? realized + tradeFee(openPos.en, openPos.lots, 2) : realized);
  const stpEq = openPos && openPos.stop ? wallet + tradePnl(openPos, openPos.stop, 5) : 0;
  const tgtEq = openPos && openPos.tgt ? wallet + tradePnl(openPos, openPos.tgt, 2) : 0;

  let eqPath = '';
  for (let h = 0; h < end; h += 1 / 12) {
    eqPath += `${h ? 'L' : 'M'}${hourToX(h).toFixed(2)} ${eqToY(eqAt(h)).toFixed(2)}`;
  }
  eqPath += `L${hourToX(end).toFixed(2)} ${eqToY(eq).toFixed(2)}`;

  const tfStep = [1 / 12, 0.25, 0.25, 1][tf] ?? 0.25;
  const btcCandles = sampleCandles(fPrice, 0, end, tfStep);
  const minLo = Math.min(...btcCandles.map((c) => c.l), openPos?.stop ?? 1e9) - 130;
  const maxHi = Math.max(...btcCandles.map((c) => c.h), openPos?.tgt ?? 0) + 60;
  const py = (p: number) => ((maxHi - p) / (maxHi - minLo)) * 100;
  const btcShapes = buildCandlePaths(
    btcCandles,
    (i) => hourToX((i + 0.5) * tfStep) * 10,
    py,
    hourToX(tfStep) * 10 * 0.62,
  );

  const levels: EquityLevelLabel[] = [];
  const addLevel = (
    id: string,
    p: number,
    label: string,
    color: 'up' | 'dn' | 'ctl',
    dashed: boolean,
    xPct: number,
    mid: boolean,
  ) => {
    levels.push({ id, yPct: py(p), xPct, label, color, dashed, mid });
  };
  if (openPos && openPos.tgt && openPos.stop) {
    addLevel('tgt', openPos.tgt, 'Hedef 69.980', 'up', false, hourToX(openPos.a), false);
    addLevel('en', openPos.en, 'Giriş 68.412', 'ctl', false, hourToX(openPos.a), false);
    addLevel('stp', openPos.stop, 'Stop 67.810', 'dn', false, hourToX(openPos.a), false);
    if (durum !== 'zararda') {
      addLevel('p1', 69120, 'Üstünde kapanırsa stopu taşır 69.120', 'ctl', true, 62, true);
    }
  } else if (durum === 'yok') {
    addLevel('hi', 68300, 'Üstünde kapanırsa bakar 68.300', 'ctl', true, 62, true);
    addLevel('lo', 67700, 'Altında kapanırsa bakar 67.700', 'ctl', true, 62, true);
  }

  const hh = (i: number) => `${String(i + 3).padStart(2, '0')}:00`;
  const selWakeEntry = wk[selWake] ?? wk[11]!;

  const accountBalance = (a: DemoAccount): [number, number] => {
    const d: DemoStateKey =
      a.id === 'a1' && overrideDurum && DEMO_PATH[overrideDurum] ? overrideDurum : a.d;
    const f = (a.start ?? DEMO_BASE_USDT) / DEMO_BASE_USDT;
    const eEnd = d === 'koptu' ? 11.35 : DEMO_NOW;
    const z =
      a.id === activeAccount.id
        ? eq
        : DEMO_TRADES[d].reduce(
            (acc, q) => acc + (q.b ? closedTradePnl(q) : tradePnl(q, priceAtPath(DEMO_PATH[d], eEnd))),
            DEMO_BASE_USDT,
          );
    return [toMicro(z * f), toMicro((z - DEMO_BASE_USDT) * f)];
  };

  // --- Radar ---
  const radarCandidates = DEMO_CANDIDATES.map((c, i) => {
    const [p, d, e, x, tr] = c.scores;
    const total = Math.floor((p * 30 + d * 30 + e * 20 + x * 20) / 100) - Math.floor((tr * 35) / 100);
    const stateLabel = total >= 68 && x >= 55 ? 'Hazır' : total >= 45 ? 'İzleniyor' : 'Elendi';
    const sym = c.symbol.replace('USDT', '');
    return {
      sym,
      side: c.side,
      kind: DEMO_KIND_LABELS[c.kindKey],
      phase: DEMO_PHASE_LABELS[c.phaseKey],
      r1Text: formatPercent(c.r1, 1),
      r4Text: formatPercent(c.r4, 1),
      total,
      stateLabel,
      ready: stateLabel === 'Hazır',
      selected: i === candIdx,
      watched: !!watch[sym],
      onSelect: () => setCandIdx(i),
      onOpen: () => opts.onNavigate('coin', { coin: sym }),
      onToggleWatch: () => toggleWatch(sym),
    };
  });

  const activeCand = DEMO_CANDIDATES[candIdx] ?? DEMO_CANDIDATES[0]!;
  const candPriceAt = (h: number) =>
    100 +
    (h < 9
      ? (activeCand.r4 - activeCand.r1) * Math.pow(h / 9, 2)
      : activeCand.r4 - activeCand.r1 + (activeCand.r1 * (h - 9)) / 3) +
    Math.max(0.5, Math.abs(activeCand.r4) / 9) *
      (Math.sin(h * 5.1 + candIdx) + 0.6 * Math.sin(h * 13.7)) *
      0.5;
  const candCs = sampleCandles(candPriceAt, 0, 12, 0.25);
  const candHi = Math.max(...candCs.map((k) => k.h));
  const candLo = Math.min(...candCs.map((k) => k.l));
  const candSh = buildCandlePaths(
    candCs,
    (i) => ((i + 0.5) * 1000) / 48,
    (v) => 4 + ((candHi - v) / (candHi - candLo || 1)) * 92,
    12,
  );
  const activeCandRow = radarCandidates[candIdx] ?? radarCandidates[0]!;

  const watchlistItems = DEMO_COINS.filter((c) => !!watch[c.sym]).map((c) => {
    const condIdx = watch[c.sym] ?? [];
    return {
      sym: c.sym,
      priceText: formatAltPrice(c.sym === 'BTC' ? px : c.price),
      r1Text: formatPercent(c.r1, 1),
      r24Text: formatPercent(c.r24, 1),
      conditionText: condIdx.length
        ? condIdx.map((i) => DEMO_WATCH_CONDITIONS[i] ?? '').filter(Boolean).join(', ')
        : 'Haber verme',
      onOpen: () => opts.onNavigate('coin', { coin: c.sym }),
      onRemove: () => toggleWatch(c.sym),
    };
  });

  // --- Coin screen ---
  const curCoin = DEMO_COINS.find((c) => c.sym === opts.coinSym) ?? DEMO_COINS[0]!;
  const coinIdx = DEMO_COINS.indexOf(curCoin);
  const coinAmp = Math.max(0.35, Math.abs(curCoin.r4) / 9);
  const coinPriceAt = (h: number) =>
    100 +
    (h < 9
      ? (curCoin.r4 - curCoin.r1) * Math.pow(h / 9, 2)
      : curCoin.r4 - curCoin.r1 + (curCoin.r1 * (h - 9)) / 3) +
    coinAmp * (Math.sin(h * 5.1 + coinIdx) + 0.6 * Math.sin(h * 13.7)) * 0.5 * Math.min(1, 12 - h);
  const coinCs = sampleCandles(coinPriceAt, 0, 12, 0.25);
  const coinHi = Math.max(...coinCs.map((x) => x.h));
  const coinLo = Math.min(...coinCs.map((x) => x.l));
  const coinSh = buildCandlePaths(
    coinCs,
    (i) => ((i + 0.5) * 1000) / 48,
    (v) => 4 + ((coinHi - v) / (coinHi - coinLo || 1)) * 92,
    12,
  );
  const coinAnStep = analysisStep[curCoin.sym];
  const coinStudyNotes = studyCoin(curCoin);
  const setCoinAnStep = (n: number) =>
    setAnalysisStep((prev) => ({ ...prev, [curCoin.sym]: n }));

  const E = eq * scaleK;
  const isUp = ticket.side === 'Long';
  const tkRisk = (E * ticket.risk) / 100;
  const tkNotional = tkRisk / (ticket.stop / 100 + 0.0007);
  const tkFeeRatio = 0.0007 / (ticket.stop / 100 + 0.0007);
  const tkLev = Math.max(1, Math.ceil((tkNotional / E) * 1.02));
  const p0 = curCoin.sym === 'BTC' ? px : curCoin.price;
  const minNotional =
    curCoin.sym === 'BTC' ? 50 : ['ETH', 'SOL', 'LINK'].includes(curCoin.sym) ? 20 : 5;
  const tkStop = p0 * (1 - (isUp ? 1 : -1) * (ticket.stop / 100));
  const tkTgt = p0 * (1 + (isUp ? 1 : -1) * ((ticket.stop * ticket.tgt) / 100));
  const tkWin = tkNotional * ((ticket.stop * ticket.tgt) / 100 - 0.0004);
  const isReal = activeAccount.type === 'real';
  const tkErr = isReal
    ? 'Gerçek hesapta emir kapalı.'
    : lost
      ? 'Veri gelmiyor. Eski fiyatla emir verilmez.'
      : durum === 'limit'
        ? 'Günlük zarar limiti dolu. 03:00’te açılır.'
        : halted
          ? 'Yeni girişler durduruldu.'
          : ticket.risk > activeAccount.rk
            ? `Bu hesabın işlem riski sınırı %${activeAccount.rk}.`
            : tkLev > activeAccount.lv
              ? `Bu hesabın kaldıraç sınırı ${activeAccount.lv}×.`
              : tkFeeRatio > 0.2
                ? 'Komisyon riskin %20’sini aşıyor. Stopu genişlet.'
                : tkNotional < minNotional
                  ? `Binance’in en küçük emri ${minNotional} USDT.`
                  : '';

  const accountOrders = orders
    .filter((o) => o.acc === activeAccount.id)
    .map((o) => ({
      id: String(o.id),
      sym: o.sym,
      title: o.title,
      detail: o.detail,
      canCancel: true,
      onCancel: () => setOrders((prev) => prev.filter((x) => x.id !== o.id)),
    }));

  // --- Sources ---
  const mapPost = (p: (typeof DEMO_POSTS)[number]): SourcePostItem => ({
    id: p.id,
    who: p.who,
    at: p.at,
    text: p.text,
    sourceIcon: p.sourceIcon,
    sym: p.sym,
    summary: (p.side ? p.side.toLowerCase() : 'haber') + (p.bad ? ', bota talimat içeriyor' : ''),
    tag: followedPosts.includes(p.id) ? 'Takipte' : '',
    selected: p.id === selectedPostId,
    onPick: () => setSelectedPostId(p.id),
    onOpenInSources: () => {
      setSelectedPostId(p.id);
      setPostTab(0);
      opts.onNavigate('kaynak');
    },
  });
  const activePost = DEMO_POSTS.find((p) => p.id === selectedPostId) ?? DEMO_POSTS[0]!;
  const activePostFollowed = followedPosts.includes(activePost.id);
  const filteredPosts = DEMO_POSTS.filter(
    (p) => postTab === 0 || (postTab === 1 ? followedPosts.includes(p.id) : !!watch[p.sym]),
  ).map(mapPost);

  // --- Desk (Masa) ---
  const curDesk = getDeskData(deskWake);
  const deskEnded = deskStep >= 99;
  const wakeTalk = talk.filter((t) => t.wake === deskWake);
  const deskHh = hh(deskWake);
  const roleNames = Object.keys(DEMO_ROLES);
  const lastProb: Record<string, number> = {};
  const prevProb: Record<string, number> = {};
  const sayMap: Record<string, string> = {};
  const busyMap: Record<string, string> = {};
  const rounds: DeskRoundItem[] = [];

  curDesk.steps.forEach((stepMsgs, k) => {
    if (k > deskStep) return;
    const live = k === deskStep;
    stepMsgs.forEach((m, mi) => {
      if (live) {
        busyMap[m.who] = m.tool ? 'araç kullanıyor' : 'yazıyor';
      } else {
        if (m.p !== undefined) {
          if (lastProb[m.who] !== undefined) prevProb[m.who] = lastProb[m.who]!;
          lastProb[m.who] = m.p;
        }
        if (m.dir) sayMap[m.who] = m.dir;
      }
      if (deskWho && deskWho !== m.who) return;
      let group = rounds.find((g) => g.id === m.r);
      if (!group) {
        const [rt, rd] = DEMO_ROUND_TITLES[m.r] ?? ['', ''];
        group = {
          id: m.r,
          title: rt,
          desc: curDesk.solo ? '' : rd,
          multiCol: m.r === '1',
          messages: [],
        };
        rounds.push(group);
      }
      const msgItem: DeskMessageItem = {
        id: `${k}-${mi}`,
        who: m.who,
        kind: m.kind,
        view: live || !m.dir ? '' : m.dir + (m.p ? ` %${m.p}` : ''),
        md: m.md ?? '',
        live,
        onDone: () => markDeskDone(k, deskWake),
        tool: m.tool
          ? {
              name: m.tool.n,
              status: live ? 'çalışıyor' : m.tool.t,
              args: m.tool.a,
              result: live ? '…' : m.tool.r,
              running: live,
            }
          : undefined,
        evidence: !live && m.ev ? m.ev.map(([field, claim]) => ({ field, claim })) : undefined,
      };
      (group.messages as DeskMessageItem[]).push(msgItem);
    });
  });

  if (wakeTalk.length > 0) {
    rounds.push({
      id: 's',
      title: DEMO_ROUND_TITLES.s?.[0] ?? 'Soruların',
      desc: lost ? 'Bağlantı gelince okunacak' : '',
      multiCol: false,
      messages: wakeTalk.map((t) => ({
        id: `t-${t.id}`,
        who: t.who,
        kind: t.kind,
        view: '',
        md: t.md,
        live: !!t.live,
        onDone: () =>
          setTalk((prev) => prev.map((x) => (x.id === t.id ? { ...x, live: false } : x))),
      })),
    });
    wakeTalk.forEach((t) => {
      if (t.live) busyMap[t.who] = 'yazıyor';
    });
  }

  const guardStepIdx = curDesk.checks
    ? curDesk.steps.findIndex((st) => st.some((m) => m.tool?.n === 'preflight'))
    : -1;
  const showChecks = !!curDesk.checks && (deskEnded || deskStep > (guardStepIdx >= 0 ? guardStepIdx : 2));

  const sessionIndices = [11, 8, 5, 2];
  const sessionList = sessionIndices.includes(deskWake)
    ? sessionIndices
    : [...sessionIndices, deskWake];

  // --- History ---
  const daySeries = durum === 'bos' ? DEMO_DAYS.map(() => 0) : DEMO_DAYS;
  const maxDayAbs = Math.max(2.1, Math.abs(day));
  const mkDayBar = (valUsdt: number, label: string): HistoryDayBar => ({
    label,
    netMicroUsdt: toMicro(valUsdt),
    upPx: valUsdt > 0 ? (valUsdt / maxDayAbs) * 36 : 0,
    dnPx: valUsdt < 0 ? (-valUsdt / maxDayAbs) * 36 : 0,
  });
  const histDays: HistoryDayBar[] = [
    ...daySeries.map((v, i) => mkDayBar(v, String(17 + i))),
    mkDayBar(day, 'Bugün'),
  ];
  const histSumUsdt = daySeries.reduce((a, b) => a + b, 0) + day;

  const rawHist =
    durum === 'limit'
      ? [
          ...trs
            .map((t) => ({
              at: `30 Aralık ${clockFromHour(t.b ?? end)}`,
              side: t.dir > 0 ? 'Long' : 'Short',
              setup: 'Boşluk devamı',
              entry: t.en,
              exit: t.ex ?? px,
              netUsdt: closedTradePnl(t),
              r: closedTradePnl(t) / 3,
              why: wk[t.w]?.[1] ?? '',
              rev: 'İnceleme bekliyor.',
            }))
            .reverse(),
          ...DEMO_HISTORY.slice(1),
        ]
      : durum === 'bos'
        ? []
        : DEMO_HISTORY;

  const histRows: HistoryEpisodeRow[] = rawHist.map((h, i) => ({
    id: String(i),
    at: h.at,
    side: h.side,
    setup: h.setup,
    entryText: formatDecimal(h.entry, 0),
    exitText: formatDecimal(h.exit, 0),
    netMicroUsdt: toMicro(h.netUsdt),
    rText: formatSignedDecimal(h.r, 1),
    why: h.why,
    review: h.rev,
    selected: i === epIdx,
    onSelect: () => setEpIdx(i),
  }));

  // --- Settings accounts ---
  const lookedAcc = accounts.find((a) => a.id === lookAccId) ?? activeAccount;
  const updateLookedAcc = (patch: Partial<DemoAccount>) =>
    setAccounts((prev) => prev.map((a) => (a.id === lookedAcc.id ? { ...a, ...patch } : a)));
  const envSnippetFor = (t: AccountType) =>
    t === 'demo'
      ? 'TETIK_DEMO_API_KEY=…\nTETIK_DEMO_API_SECRET=…'
      : 'TETIK_LIVE_API_KEY=…\nTETIK_LIVE_API_SECRET=…';

  const accountItems = accounts.map((a) => {
    const [bMicro, dMicro] = accountBalance(a);
    return {
      id: a.id,
      name: a.name,
      kindLabel: ACCOUNT_TYPE_INFO[a.type][0],
      type: a.type,
      active: a.id === activeAccount.id,
      selectedForView: a.id === lookedAcc.id && !adding,
      waitingKey: !!a.wait,
      permissionLabel: a.wait
        ? 'anahtar bekliyor'
        : (['yalnızca izleniyor', 'ajan önerir', 'ajan işlem açar'][a.mode] ?? ''),
      equityMicroUsdt: a.wait ? null : bMicro,
      dayMicroUsdt: a.wait ? null : dMicro,
      onSelect: () => switchAccount(a.id),
      onInspect: () => {
        setLookAccId(a.id);
        setAdding(false);
      },
    };
  });

  const activeBalMicro = toMicro(eq * scaleK);
  const activeDayMicro = toMicro(day * scaleK);
  const activeOpenMicro = toMicro(openPnl * scaleK);

  const model: AppDataModel = {
    isDemo: true,
    alert: lost
      ? {
          title: 'Bağlantı koptu, 14:21',
          detail:
            'Ekrandaki sayılar eski. Bağlantı gelince kaçan mumlar sırayla işlenir, stop ve hedef o zaman denetlenir.',
        }
      : durum === 'limit'
        ? {
            title: 'Günlük zarar limiti doldu, 12:54',
            detail: 'Ajan 03:00’e kadar yeni işlem açamaz. Açık pozisyon yok.',
          }
        : null,
    headerAccount: {
      id: activeAccount.id,
      name: activeAccount.name,
      kindLabel: ACCOUNT_TYPE_INFO[activeAccount.type][0],
      type: activeAccount.type,
      real: isReal,
      equityMicroUsdt: activeBalMicro,
      dayMicroUsdt: activeDayMicro,
      dimmed: lost,
    },
    accounts: accountItems,
    halt: {
      available: true,
      halted,
      onTrigger: () => setHalted((h) => !h),
    },
    searchCoins: DEMO_COINS.map((c) => ({
      sym: c.sym,
      name: c.name,
      priceText: formatAltPrice(c.sym === 'BTC' ? px : c.price),
      change24hText: formatPercent(c.r24, 1),
      change24hTone: decimalPnlTone(c.r24),
      watched: !!watch[c.sym],
      onOpen: () => opts.onNavigate('coin', { coin: c.sym }),
    })),
    canWebSearchFromModal: true,
    onWebSearch: (q) => {
      runWebSearch(q);
      opts.onNavigate('kaynak');
    },
    today: {
      accounts: DEMO_ACCOUNTS,
      balanceLabel: lost ? 'Bakiye, USDT, 14:21 itibarıyla' : 'Bakiye, USDT',
      equityMicroUsdt: activeBalMicro,
      dayLabel: 'Bugün',
      dayMicroUsdt: activeDayMicro,
      hasPosition: !!openPos,
      openMicroUsdt: openPos ? activeOpenMicro : null,
      riskLine1: openPos ? `Long ${formatLots(openPos.lots)} BTC, 5×` : 'Pozisyon yok',
      riskLine2: openPos
        ? `Stopa ${formatMicroUsdt(toMicro((eq - stpEq) * scaleK))}, hedefe ${formatMicroUsdt(toMicro((tgtEq - eq) * scaleK))} USDT`
        : durum === 'limit'
          ? '5 işlem, 4 kayıp'
          : 'Risk altında para yok',
      dimmed: lost,
      orders: accountOrders,
      chart: {
        available: true,
        nowPct: hourToX(end),
        eqTopPct: eqToY(eq),
        eqPath,
        eqDimmed: lost,
        baseMicroUsdt: toMicro(DEMO_BASE_USDT * scaleK),
        hasPosition: !!openPos,
        fanUpPath: openPos
          ? `M${hourToX(end).toFixed(2)} ${eqToY(eq).toFixed(2)}L60 ${eqToY(tgtEq).toFixed(2)}H100`
          : 'M0 0',
        fanDownPath: openPos
          ? `M${hourToX(end).toFixed(2)} ${eqToY(eq).toFixed(2)}L60 ${eqToY(stpEq).toFixed(2)}H100`
          : 'M0 0',
        tgtTopPct: eqToY(tgtEq),
        stpTopPct: eqToY(stpEq),
        tgtEqMicroUsdt: toMicro(tgtEq * scaleK),
        stpEqMicroUsdt: toMicro(stpEq * scaleK),
        stpDayMicroUsdt: toMicro((stpEq - DEMO_BASE_USDT) * scaleK),
        limYPct: eqToY(DEMO_BASE_USDT - lim),
        limMicroUsdt: toMicro((DEMO_BASE_USDT - lim) * scaleK),
        leftMicroUsdt: toMicro(left * scaleK),
        timeframes: [
          { label: '5 dk', active: tf === 0, onSelect: () => setTf(0) },
          { label: '15 dk', active: tf === 2, onSelect: () => setTf(2) },
          { label: '1 sa', active: tf === 3, onSelect: () => setTf(3) },
        ],
        levels,
        wickPath: btcShapes.wick,
        bodyUpPath: btcShapes.up,
        bodyDnPath: btcShapes.dn,
        tradeLinesPath:
          trs
            .map(
              (t) =>
                `M${(hourToX(t.a) * 10).toFixed(1)} ${py(t.en).toFixed(2)}L${(
                  hourToX(t.b ?? end) * 10
                ).toFixed(1)} ${py(t.b ? (t.ex ?? px) : px).toFixed(2)}`,
            )
            .join('') || 'M0 0',
        pxTopPct: py(px),
        priceTicks: toTicks(px),
        trades: trs.map((t, idx) => {
          const valUsdt = t.b ? closedTradePnl(t) : openPnl;
          const valMicro = toMicro(valUsdt);
          const spanHours = (t.b ?? end) - t.a;
          return {
            id: `tr-${idx}`,
            leftPct: hourToX(t.a),
            widthPct: hourToX(spanHours),
            name: spanHours < 1 ? '' : t.dir > 0 ? 'Long ' : 'Short ',
            pnlMicroUsdt: valMicro,
            dimmed: lost && !t.b,
            selected: selWake === t.w,
            ariaLabel: `${t.dir > 0 ? 'Long ' : 'Short '}${formatMicroUsdt(valMicro, 2, true)}, gerekçeyi göster`,
            onSelect: () => setSelWake(t.w),
          };
        }),
        wakes: wk.map((k, i) => ({
          index: i,
          left: i ? `${hourToX(i).toFixed(2)}%` : '8px',
          label: String(i + 3).padStart(2, '0'),
          ariaLabel: `${hh(i)}, ${k[0]}`,
          acted: k[0].includes('emri'),
          selected: i === selWake,
          onSelect: () => setSelWake(i),
        })),
        selectedWakeIndex: selWake,
        onSelectWake: setSelWake,
        nextWakeText: lost
          ? '15 bağlantı gelirse bakar'
          : '15 sıradaki bakış, 4 saatlik kapanış',
      },
      reasoning: {
        when:
          selWake === 11
            ? lost
              ? 'Son bilinen, 14:00'
              : 'Şimdi, son bakış 14:00'
            : hh(selWake),
        action: selWakeEntry[0],
        why: selWakeEntry[1],
        flip: selWakeEntry[2],
        canOpenDesk: true,
        onOpenDesk: () => {
          setDeskWake(selWake);
          setDeskWho('');
          setDeskStep(99);
          opts.onNavigate('masa');
        },
      },
    },
    radar: {
      tab: radarTab,
      onTabChange: setRadarTab,
      title:
        radarTab === 'watchlist'
          ? watchlistItems.length
            ? `${watchlistItems.length} coin izliyorsun`
            : 'Henüz coin izlemiyorsun'
          : '1 aday hazır, 3 aday izleniyor',
      subtitle:
        radarTab === 'watchlist'
          ? 'Yukarıdaki aramadan coin bulup İzle’ye bas. Koşulu oluşunca haber veririm.'
          : '100 sözleşme tarandı, son tarama 14:30. Radar yalnızca simülasyonda çalışır, borsaya emir göndermez.',
      candidates: radarCandidates,
      watchlist: watchlistItems,
      selected: {
        sym: activeCandRow.sym,
        side: activeCandRow.side,
        kind: activeCandRow.kind,
        wickPath: candSh.wick,
        bodyUpPath: candSh.up,
        bodyDnPath: candSh.dn,
        why: activeCand.why,
        axes: ['Olasılık', 'Yön', 'Giriş', 'Yapılabilirlik', 'Tuzak riski'].map((name, idx) => ({
          name,
          value: activeCand.scores[idx] ?? 0,
          danger: idx === 4,
        })),
        flip: activeCand.flip,
        watched: activeCandRow.watched,
        onOpen: activeCandRow.onOpen,
        onToggleWatch: activeCandRow.onToggleWatch,
      },
    },
    coin: {
      sym: curCoin.sym,
      name: curCoin.name,
      priceText: formatAltPrice(p0),
      change24hText: formatPercent(curCoin.r24, 1),
      change24hTone: decimalPnlTone(curCoin.r24),
      canWatch: true,
      watched: !!watch[curCoin.sym],
      onToggleWatch: () => toggleWatch(curCoin.sym),
      chartAvailable: true,
      wickPath: coinSh.wick,
      bodyUpPath: coinSh.up,
      bodyDnPath: coinSh.dn,
      r1Text: formatPercent(curCoin.r1, 1),
      r4Text: formatPercent(curCoin.r4, 1),
      volText: `${formatDecimal(curCoin.volMn, 0)} mn`,
      fundText: formatPercent(curCoin.funding, 3),
      analysisAvailable: true,
      analysisNote:
        coinAnStep === undefined
          ? 'Bu coine henüz bakılmadı.'
          : coinAnStep >= 99
            ? 'Son bakış 14:30'
            : 'Bakıyorlar',
      analysisButtonLabel:
        coinAnStep === undefined
          ? 'Analiz et'
          : coinAnStep >= 99
            ? 'Yeniden analiz et'
            : 'Sona atla',
      analysisMessages:
        coinAnStep === undefined
          ? []
          : coinStudyNotes.slice(0, coinAnStep + 1).map(([who, kind, md], i) => ({
              who,
              kind,
              md,
              live: i === coinAnStep,
              onDone: () => window.setTimeout(() => setCoinAnStep(i >= 3 ? 99 : i + 1), 350),
            })),
      onAnalyse: () =>
        setCoinAnStep((coinAnStep !== undefined && coinAnStep < 99) || isReducedMotion() ? 99 : 0),
      posts: DEMO_POSTS.filter((p) => p.sym === curCoin.sym).map(mapPost),
      ticket: {
        where: `${activeAccount.name}, ${ACCOUNT_TYPE_INFO[activeAccount.type][0].toLowerCase()}`,
        disabled: false,
        sides: (['Long', 'Short'] as const).map((v) => ({
          label: v,
          active: ticket.side === v,
          onPick: () => setTicket((prev) => ({ ...prev, side: v })),
        })),
        risks: [1, 2, 3].map((v) => ({
          label: formatDecimal((E * v) / 100, 2),
          active: ticket.risk === v,
          onPick: () => setTicket((prev) => ({ ...prev, risk: v })),
        })),
        stops: [1, 2, 3, 5].map((v) => ({
          label: `%${v}`,
          active: ticket.stop === v,
          onPick: () => setTicket((prev) => ({ ...prev, stop: v })),
        })),
        targets: [1.5, 2, 3].map((v) => ({
          label: `${String(v).replace('.', ',')}×`,
          active: ticket.tgt === v,
          onPick: () => setTicket((prev) => ({ ...prev, tgt: v })),
        })),
        rows: [
          { label: 'Giriş', value: formatAltPrice(p0) },
          { label: 'Stop', value: formatAltPrice(tkStop) },
          { label: 'Hedef', value: formatAltPrice(tkTgt) },
          { label: 'Büyüklük', value: `${formatDecimal(tkNotional, 2)} USDT, ${tkLev}×` },
          { label: 'Kazanırsam', value: `+${formatDecimal(tkWin, 2)}`, tone: 'up' },
          { label: 'Kaybedersem', value: `${MINUS}${formatDecimal(tkRisk, 2)}`, tone: 'dn' },
        ],
        guardError: tkErr,
        holdLabel: tkErr ? 'Emir verilemez' : `${ticket.side} aç, basılı tut`,
        canHold: !tkErr,
        onHoldComplete: () => {
          if (tkErr) return;
          setOrders((prev) => [
            {
              id: Date.now(),
              acc: activeAccount.id,
              sym: curCoin.sym,
              title: `${curCoin.sym} ${ticket.side.toLowerCase()}, ${formatDecimal(tkNotional, 2)} USDT`,
              detail: `${formatAltPrice(p0)}, stop ${formatAltPrice(tkStop)}, hedef ${formatAltPrice(tkTgt)}`,
            },
            ...prev,
          ]);
        },
        canAskDesk: true,
        onAskDesk: () => {
          const id = Date.now();
          const live = !isReducedMotion();
          setTalk((prev) => [
            ...prev,
            {
              id,
              wake: 11,
              who: 'Sen',
              kind: 'masaya sordun',
              md: `**${curCoin.sym} ${ticket.side.toLowerCase()}** açmayı düşünüyorum. Stop ${formatAltPrice(tkStop)}, hedef ${formatAltPrice(tkTgt)}.`,
            },
            { id: id + 1, wake: 11, who: 'Şüpheci', kind: 'cevapladı', live, md: coinStudyNotes[2]![2] },
            { id: id + 2, wake: 11, who: 'Trader', kind: 'cevapladı', live, md: coinStudyNotes[3]![2] },
          ]);
          setDeskWake(11);
          setDeskWho('');
          setDeskStep(99);
          opts.onNavigate('masa');
        },
      },
      orders: accountOrders,
      conditions: DEMO_WATCH_CONDITIONS.map((text, idx) => {
        const current = watch[curCoin.sym] ?? [];
        return {
          text,
          checked: current.includes(idx),
          onToggle: () =>
            setWatch((prev) => {
              const cur = prev[curCoin.sym] ?? [];
              const next = cur.includes(idx)
                ? cur.filter((x) => x !== idx)
                : [...cur, idx].sort((a, b) => a - b);
              return { ...prev, [curCoin.sym]: next };
            }),
        };
      }),
    },
    sources: {
      webSearchAvailable: true,
      webQuery,
      onWebQueryChange: setWebQuery,
      onWebSearchSubmit: () => runWebSearch(webQuery),
      webResult: webSearch
        ? {
            log: [
              `ara     ${webSearch.q}`,
              'aç      3 sayfa',
              'ele     1 tekrar, 1 reklam',
            ].slice(0, Math.min(3, webSearch.step + 1)),
            md:
              webSearch.step >= 3
                ? `## ${webSearch.q}\n**Kısa cevap:** Karar değiştirecek yeni bir şey bulamadım.\n| Kaynak | Ne diyor | Güven |\n| ornekhaber.example | Konunun özeti, yeni veri yok | orta |\n| resmi duyuru sayfası | Son güncelleme 3 gün önce | yüksek |\nTakibe alırsan 15 dakikada bir bakar, yeni bir şey çıkınca haber veririm.`
                : '',
            live: webSearch.live,
            ended: webSearch.step >= 3 && !webSearch.live,
            followed: topics.includes(webSearch.q),
            onDone: () => setWebSearch((prev) => (prev ? { ...prev, live: false } : null)),
            onToggleFollow: () =>
              setTopics((prev) =>
                prev.includes(webSearch.q)
                  ? prev.filter((x) => x !== webSearch.q)
                  : [webSearch.q, ...prev],
              ),
          }
        : null,
      postsAvailable: true,
      postTab,
      onPostTabChange: setPostTab,
      posts: filteredPosts,
      selectedPost: {
        read: activePost.read,
        rows: activePost.rows.map(([label, value]) => ({ label, value })),
        followed: activePostFollowed,
        canFollow: !activePost.bad,
        sym: activePost.sym,
        note: activePost.bad
          ? 'Bu gönderi takip edilemez.'
          : activePostFollowed
            ? activePost.tr
            : 'Takibe alırsan çağrının sonucunu ölçerim.',
        onToggleFollow: () => {
          if (activePost.bad) return;
          setFollowedPosts((prev) =>
            prev.includes(activePost.id)
              ? prev.filter((x) => x !== activePost.id)
              : [...prev, activePost.id],
          );
        },
        onOpenCoin: () => opts.onNavigate('coin', { coin: activePost.sym }),
      },
      topics: topics.map((t) => ({
        text: t,
        onRemove: () => setTopics((prev) => prev.filter((x) => x !== t)),
      })),
      sources: DEMO_SOURCE_CARDS.map(([name, icon, mode, detail]) => ({
        name,
        icon,
        mode,
        detail,
      })),
    },
    desk: {
      agents: roleNames.map((name) => {
        const p = lastProb[name] ?? null;
        const q = prevProb[name] ?? null;
        const busy = busyMap[name];
        const idle = p === null && !sayMap[name] && !busy;
        const on = deskWho === name;
        return {
          name,
          selected: on,
          ariaLabel: `${name}${p !== null ? `, yüzde ${p}` : ''}, yalnızca bunu göster`,
          stemHeight: busy ? '22px' : idle ? '6px' : '10px',
          highlighted: on || !!busy,
          idle,
          prob: busy ? null : p,
          prevProb: busy ? null : q,
          sayText:
            busy ||
            (p !== null
              ? ''
              : sayMap[name]
                ? sayMap[name]!.toLowerCase()
                : curDesk.solo
                  ? 'çağrılmadı'
                  : 'sırada'),
          onPick: () => setDeskWho((prev) => (prev === name ? '' : name)),
        };
      }),
      scaleNote: curDesk.solo
        ? 'Trader bu saatte masayı toplamadı.'
        : `İşlemin kazanma olasılığı. Dikey çizgi başabaş, ${
            deskWake === 8 ? '%30.' : '%30 civarı.'
          } Ölçek %20 ile %70 arası. Tahmindir, garanti değil.`,
      showBreakeven: !curDesk.solo,
      sessions: sessionList.map((i) => ({
        id: String(i),
        at: hh(i),
        act: wk[i]?.[0] ?? '',
        selected: i === deskWake,
        onPick: () => {
          if (deskTimerRef.current !== null) window.clearTimeout(deskTimerRef.current);
          setDeskWake(i);
          setDeskStep(99);
          setDeskWho('');
        },
      })),
      when: `${deskHh}, ${deskWake % 4 === 0 ? '4 saatlik kapanış' : '1 saatlik kapanış'}`,
      title: curDesk.title,
      canReplay: !curDesk.solo && !isReducedMotion(),
      replayLabel: deskEnded ? 'Baştan izle' : 'Sona atla',
      onReplay: () => {
        if (deskEnded) {
          setDeskWho('');
          beginDeskStep(0, deskWake);
        } else {
          if (deskTimerRef.current !== null) window.clearTimeout(deskTimerRef.current);
          setDeskStep(99);
        }
      },
      rounds,
      checks: showChecks && curDesk.checks
        ? curDesk.checks.map(([name, value, limit]) => ({ name, value, limit }))
        : null,
      meter: [
        { name: 'Model', value: 'DeepSeek V4.1 Flash' },
        { name: 'Model çağrısı', value: deskEnded ? curDesk.calls[0].replace(' çağrı', '') : 'sürüyor' },
        { name: 'Token', value: deskEnded ? curDesk.calls[1] : 'sürüyor' },
        { name: 'Maliyet', value: deskEnded ? curDesk.calls[2] : 'sürüyor' },
        { name: 'Süre', value: deskEnded ? curDesk.calls[3] : 'sürüyor' },
      ],
      askAvailable: true,
      askLabel: `${deskWho ? DEMO_ROLES[deskWho] : 'Masaya'} sor`,
      draft,
      onDraftChange: setDraft,
      onAskSubmit: () => {
        const x = draft.trim();
        if (!x) return;
        const targets = deskWho ? [deskWho] : ['Trader', 'Şüpheci'];
        const live = !isReducedMotion();
        const id = Date.now();
        const held = durum === 'karda' || durum === 'zararda';
        const added: DemoTalkMsg[] = [
          {
            id,
            wake: deskWake,
            who: 'Sen',
            kind: `${deskWho ? DEMO_ROLES[deskWho] : 'masaya'} sordun`,
            md: x,
          },
        ];
        if (!lost) {
          targets.forEach((n, i) => {
            added.push({
              id: id + 1 + i,
              wake: deskWake,
              who: n,
              kind: 'cevapladı',
              live,
              md: held
                ? (DEMO_REPLIES[n] ?? '')
                : n === 'Trader'
                  ? (wk[11]?.[1] ?? '')
                  : n === 'Şüpheci'
                    ? '> İşlem yokken en iyi itiraz beklemektir.'
                    : 'Açık pozisyon yok. Yeni bir kurulum gelince görüşümü yazarım.',
            });
          });
        }
        setTalk((prev) => [...prev, ...added]);
        setDraft('');
        setDeskStep(99);
      },
    },
    history: {
      heading: histRows.length
        ? `14 günde ${formatMicroUsdt(toMicro(histSumUsdt * scaleK), 2, true)} USDT`
        : 'Bu hesapta henüz işlem yok',
      tableTitle: histRows.length ? 'İşlemler' : 'İlk işlem burada görünecek',
      days: histDays,
      episodes: histRows,
      selectedEpisode: histRows[Math.min(epIdx, Math.max(0, histRows.length - 1))] ?? null,
      lessonsIntro:
        'Onaylı ders yok. Bir hipotez, yeni veride kanıtlanmadan kararları etkilemez.',
      lessons: DEMO_LESSONS,
    },
    settings: {
      canAddAccount: true,
      adding,
      onStartAdd: () => setAdding(true),
      accounts: accountItems,
      newAccount: {
        available: true,
        type: newAcc.type,
        types: (['paper', 'demo', 'real'] as const).map((id) => ({
          id,
          label: ACCOUNT_TYPE_INFO[id][0],
          active: newAcc.type === id,
          onPick: () => setNewAcc((prev) => ({ ...prev, type: id })),
        })),
        about: ACCOUNT_TYPE_INFO[newAcc.type][1],
        name: newAcc.name,
        onNameChange: (v) => setNewAcc((prev) => ({ ...prev, name: v })),
        isPaper: newAcc.type === 'paper',
        starts: [100, 500, 1000].map((v) => ({
          label: formatDecimal(v, 0),
          active: newAcc.start === v,
          onPick: () => setNewAcc((prev) => ({ ...prev, start: v })),
        })),
        envSnippet: newAcc.type === 'paper' ? '' : envSnippetFor(newAcc.type),
        onSubmit: () => {
          const id = `n${Date.now()}`;
          const created: DemoAccount = {
            id,
            name:
              newAcc.name.trim() ||
              `${ACCOUNT_TYPE_INFO[newAcc.type][0]} ${accounts.length + 1}`,
            type: newAcc.type,
            d: 'bos',
            start: newAcc.type === 'paper' ? newAcc.start : DEMO_BASE_USDT,
            mode: newAcc.type === 'real' ? 0 : 1,
            dl: 12,
            rk: 1,
            lv: 5,
            wait: newAcc.type !== 'paper',
          };
          setAccounts((prev) => [...prev, created]);
          setLookAccId(id);
          setAdding(false);
          setNewAcc({ type: 'paper', name: '', start: 100 });
        },
        onCancel: () => setAdding(false),
      },
      selectedAccount: {
        name: lookedAcc.name,
        canUse: lookedAcc.id !== activeAccount.id && !lookedAcc.wait,
        onUse: () => switchAccount(lookedAcc.id),
        canEdit: true,
        modes: ([0, 1, 2] as const)
          .filter((v) => lookedAcc.type !== 'real' || v === 0)
          .map((v) => ({
            label: ['Yalnızca izler', 'Önerir, ben onaylarım', 'Kendi işlem açar'][v] ?? '',
            active: lookedAcc.mode === v,
            onPick: () => {
              if (lookedAcc.type !== 'real') updateLookedAcc({ mode: v });
            },
          })),
        modeNote:
          lookedAcc.type === 'real'
            ? 'Gerçek hesapta diğer seçenekler kapalı. Açmak kod incelemesi ve sunucuda iki ayrı anahtar ister, buradan yapılamaz.'
            : 'İstediğin an değiştirebilirsin, açık pozisyonun stopu yerinde kalır.',
        dailyLimits: [5, 8, 12].map((v) => ({
          label: `%${v}`,
          active: lookedAcc.dl === v,
          onPick: () => updateLookedAcc({ dl: v }),
        })),
        riskLimits: [1, 2, 3].map((v) => ({
          label: `%${v}`,
          active: lookedAcc.rk === v,
          onPick: () => updateLookedAcc({ rk: v }),
        })),
        leverageLimits: [5, 10, 20].map((v) => ({
          label: `${v}×`,
          active: lookedAcc.lv === v,
          onPick: () => updateLookedAcc({ lv: v }),
        })),
        rows:
          lookedAcc.type === 'paper'
            ? [
                { label: 'Başlangıç', value: `${formatDecimal(lookedAcc.start ?? 100, 2)} USDT` },
                { label: 'Fiyatlar', value: 'Canlı Binance verisi' },
                { label: 'Komisyon', value: '%0,02 ve %0,05' },
                { label: 'Borsaya yazma', value: 'Yok' },
              ]
            : lookedAcc.wait
              ? [
                  { label: 'Anahtar', value: 'Sunucuda bulunamadı', tone: 'dn' },
                  {
                    label: 'Aranan değişken',
                    value: envSnippetFor(lookedAcc.type).split('=')[0] ?? '',
                  },
                ]
              : [
                  {
                    label: 'Anahtar',
                    value: `Sunucuda, ${envSnippetFor(lookedAcc.type).split('=')[0] ?? ''}`,
                  },
                  { label: 'Çekim yetkisi', value: 'Kapalı' },
                  { label: 'IP sınırı', value: 'Var' },
                  {
                    label: 'Vadeli işlem yetkisi',
                    value: lookedAcc.type === 'real' ? 'Yalnızca okuma' : 'Açık',
                  },
                  { label: 'Saat farkı', value: 'Sınır içinde' },
                ],
        note:
          lookedAcc.type === 'paper'
            ? ''
            : lookedAcc.wait
              ? 'Değişkenleri sunucuda tanımlayıp Tetik’i yeniden başlat, hesap kendiliğinden bağlanır.'
              : 'Bu denetimler her başlangıçta yeniden yapılır. Çekim yetkisi açılırsa hesap bağlanmaz.',
        canDelete: lookedAcc.id !== activeAccount.id && accounts.length > 1,
        onDeleteComplete: () => {
          setAccounts((prev) => prev.filter((a) => a.id !== lookedAcc.id));
          setLookAccId(activeAccount.id);
        },
      },
      systemTitle: lost ? 'Piyasa verisi 14:21’den beri gelmiyor' : 'Her şey çalışıyor',
      systemGroups: [
        {
          title: 'Ajan',
          note: 'Olay olduğunda da bakar: emir dolunca, işlem kapanınca.',
          rows: [
            { key: 'Model', value: 'DeepSeek V4.1 Flash' },
            { key: 'Düşünme', value: 'Yüksek' },
            { key: 'Bakış ritmi', value: '1 ve 4 saatlik kapanış' },
            { key: 'Aylık bütçe', value: '23,40 / 100 USD' },
          ],
        },
        {
          title: 'Sınırlar',
          note: 'Kodda uygulanır, ajan değiştiremez.',
          rows: [
            { key: 'Günlük zarar limiti', value: `%${activeAccount.dl}` },
            { key: 'Acil kesici', value: '%25' },
            { key: 'İşlem başına risk', value: `%${activeAccount.rk}` },
            { key: 'En yüksek kaldıraç', value: `${activeAccount.lv}×` },
            { key: 'Komisyonun riske oranı', value: 'en çok %20' },
          ],
        },
        {
          title: 'Süreçler',
          note: '',
          rows: [
            { key: 'Piyasa verisi', value: lost ? '16 dk önce' : 'Canlı', tone: lost ? 'dn' : undefined },
            { key: 'Ajan', value: lost ? 'Veri bekliyor' : 'Çalışıyor', tone: lost ? 'dn' : undefined },
            { key: 'Gözcü', value: 'Çalışıyor' },
            { key: 'Son rapor', value: lost ? 'Geçersiz, eski' : 'Geçerli', tone: lost ? 'dn' : undefined },
            { key: 'Borsaya yazma', value: 'Kapalı' },
          ],
        },
        {
          title: 'Klavye',
          note: '',
          rows: [
            { key: 'Ekran değiştir', value: '1 ile 6 arası' },
            { key: 'Coin ara', value: '/' },
            { key: 'Karardan karara', value: '← →' },
            { key: 'Tema', value: 'T' },
            { key: 'Durdur', value: 'Tab ile gel, Enter’ı basılı tut' },
          ],
        },
      ],
      maxSize: {
        available: true,
        options: [1, 2, 3, 5].map((lots) => ({
          label: formatLots(lots),
          active: sizeLots === lots,
          onPick: () => {
            setSizeLots(lots);
            setSizeSaved(true);
          },
        })),
        note: sizeSaved
          ? `Talimat kaydedildi. Azami ${formatLots(sizeLots)} BTC.`
          : 'BTC cinsinden',
      },
      canLogout: false,
    },
  };

  return {
    model,
    triggerDeskReplayIfFirst,
    openAddAccount: () => {
      opts.onCloseMenu();
      setAdding(true);
      opts.onNavigate('ayar');
    },
    openManageAccounts: () => {
      opts.onCloseMenu();
      setAdding(false);
      opts.onNavigate('ayar');
    },
  };
}
