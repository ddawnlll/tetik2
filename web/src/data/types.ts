// Unified read-only UI data contract implemented by demoSource and liveSource.
// All money values are carried in integer API units (micro-USDT, ticks, lots)
// and formatted only at render time.

import type { AccountsPanel } from './accounts';
import type { Tone } from '../lib/format';
import type { LevelLookup } from '../lib/markdown';
import type { ScreenId } from '../lib/router';

import type { MarketSummary } from './market';

export type AccountType = 'paper' | 'demo' | 'real';
export type ThemeMode = 'dark' | 'light';

export interface AlertInfo {
  title: string;
  detail: string;
}

/** What the Trader is doing now and when it decides next. */
export interface PulseInfo {
  live: boolean;
  text: string;
  next: string;
}

export interface ActivityRow {
  id: string;
  who: string;
  when: string;
  title: string;
  why: string;
  md: string;
  actions: readonly string[];
  problem: boolean;
}

export interface HaltControl {
  available: boolean;
  disabledReason?: string;
  halted: boolean;
  pendingMessage?: string;
  onTrigger: () => void;
}

export interface HeaderAccount {
  id: string;
  name: string;
  kindLabel: string;
  type: AccountType;
  real: boolean;
  equityMicroUsdt: number | null;
  dayMicroUsdt: number | null;
  dimmed: boolean;
}

export interface AccountMenuItem {
  id: string;
  name: string;
  kindLabel: string;
  type: AccountType;
  active: boolean;
  selectedForView: boolean;
  waitingKey: boolean;
  permissionLabel: string;
  equityMicroUsdt: number | null;
  dayMicroUsdt: number | null;
  onSelect: () => void;
  onInspect: () => void;
}

export interface SearchCoinItem {
  sym: string;
  name: string;
  priceText: string;
  change24hText: string;
  change24hTone: Tone;
  watched: boolean;
  onOpen: () => void;
}

export interface PendingOrderItem {
  id: string;
  sym: string;
  title: string;
  detail: string;
  canCancel: boolean;
  cancelDisabledReason?: string;
  onCancel: () => void;
}

export interface EquityLevelLabel {
  id: string;
  yPct: number;
  xPct: number;
  label: string;
  color: 'up' | 'dn' | 'ctl';
  dashed: boolean;
  mid: boolean;
}

export interface TradeSpanItem {
  id: string;
  leftPct: number;
  widthPct: number;
  name: string;
  pnlMicroUsdt: number;
  dimmed: boolean;
  selected: boolean;
  ariaLabel: string;
  onSelect: () => void;
}

export interface WakeTickItem {
  index: number;
  left: string;
  label: string;
  ariaLabel: string;
  acted: boolean;
  selected: boolean;
  onSelect: () => void;
}

export interface TodayChartData {
  available: boolean;
  unavailableReason?: string;
  nowPct: number;
  eqTopPct: number;
  eqPath: string;
  eqDimmed: boolean;
  baseMicroUsdt: number;
  hasPosition: boolean;
  fanUpPath: string;
  fanDownPath: string;
  tgtTopPct: number;
  stpTopPct: number;
  tgtEqMicroUsdt: number;
  stpEqMicroUsdt: number;
  stpDayMicroUsdt: number;
  limYPct: number;
  limMicroUsdt: number;
  leftMicroUsdt: number;
  timeframes: ReadonlyArray<{ label: string; active: boolean; onSelect: () => void }>;
  levels: readonly EquityLevelLabel[];
  wickPath: string;
  bodyUpPath: string;
  bodyDnPath: string;
  tradeLinesPath: string;
  pxTopPct: number;
  priceTicks: number;
  trades: readonly TradeSpanItem[];
  wakes: readonly WakeTickItem[];
  selectedWakeIndex: number;
  onSelectWake: (index: number) => void;
  nextWakeText: string;
}

export interface TodayLiveLevelSummary {
  entryTicks: number | null;
  markTicks: number | null;
  stopTicks: number | null;
  targetTicks: number | null;
}

export interface TodayScreenData {
  balanceLabel: string;
  equityMicroUsdt: number | null;
  equityUnavailableText?: string;
  dayLabel: string;
  dayMicroUsdt: number | null;
  dayUnavailableText?: string;
  hasPosition: boolean;
  openMicroUsdt: number | null;
  riskLine1: string;
  riskLine2: string;
  dimmed: boolean;
  orders: readonly PendingOrderItem[];
  chart: TodayChartData;
  liveLevels?: TodayLiveLevelSummary;
  pulse?: PulseInfo;
  /** Both paper accounts; absent when the rule book is not running on this server. */
  accounts?: AccountsPanel | null;
  /** Public BTCUSDT candles, shown while no intraday equity curve exists. */
  market?: MarketSummary | null;
  reasoning: {
    when: string;
    action: string;
    why: string;
    whyIsMarkdown?: boolean;
    flip: string;
    canOpenDesk: boolean;
    onOpenDesk: () => void;
  };
}

export interface RadarCandidateItem {
  sym: string;
  side: string;
  kind: string;
  phase: string;
  r1Text: string;
  r4Text: string;
  total: number;
  stateLabel: string;
  ready: boolean;
  selected: boolean;
  watched: boolean;
  onSelect: () => void;
  onOpen: () => void;
  onToggleWatch: () => void;
}

export interface RadarWatchItem {
  sym: string;
  priceText: string;
  r1Text: string;
  r24Text: string;
  conditionText: string;
  onOpen: () => void;
  onRemove: () => void;
}

export interface RadarDetailData {
  sym: string;
  side: string;
  kind: string;
  wickPath: string;
  bodyUpPath: string;
  bodyDnPath: string;
  why: string;
  axes: ReadonlyArray<{ name: string; value: number; danger: boolean }>;
  flip: string;
  watched: boolean;
  canWatch?: boolean;
  onOpen: () => void;
  onToggleWatch: () => void;
}

export interface RadarScreenData {
  tab: 'candidates' | 'watchlist';
  onTabChange: (tab: 'candidates' | 'watchlist') => void;
  title: string;
  subtitle: string;
  candidates: readonly RadarCandidateItem[];
  watchlist: readonly RadarWatchItem[];
  selected: RadarDetailData | null;
  unavailableReason?: string;
  watchlistUnavailableReason?: string;
}

export interface CoinAnalysisMsg {
  who: string;
  kind: string;
  md: string;
  live: boolean;
  onDone: () => void;
}

export interface CoinTicketData {
  where: string;
  disabled: boolean;
  disabledReason?: string;
  sides: ReadonlyArray<{ label: string; active: boolean; onPick: () => void }>;
  risks: ReadonlyArray<{ label: string; active: boolean; onPick: () => void }>;
  stops: ReadonlyArray<{ label: string; active: boolean; onPick: () => void }>;
  targets: ReadonlyArray<{ label: string; active: boolean; onPick: () => void }>;
  rows: ReadonlyArray<{ label: string; value: string; tone?: Tone }>;
  guardError: string;
  holdLabel: string;
  canHold: boolean;
  onHoldComplete: () => void;
  canAskDesk: boolean;
  askDeskDisabledReason?: string;
  onAskDesk: () => void;
}

export interface SourcePostItem {
  id: number;
  who: string;
  at: string;
  text: string;
  sourceIcon: 'x' | 'tg' | 'web';
  sym: string;
  summary: string;
  tag: string;
  selected: boolean;
  onPick: () => void;
  onOpenInSources: () => void;
}

export interface CoinScreenData {
  sym: string;
  name: string;
  priceText: string;
  change24hText: string;
  change24hTone: Tone;
  canWatch: boolean;
  watched: boolean;
  watchDisabledReason?: string;
  onToggleWatch: () => void;
  chartAvailable: boolean;
  chartUnavailableReason?: string;
  wickPath: string;
  bodyUpPath: string;
  bodyDnPath: string;
  r1Text: string;
  r4Text: string;
  volText: string;
  fundText: string;
  analysisAvailable: boolean;
  analysisUnavailableReason?: string;
  analysisNote: string;
  analysisButtonLabel: string;
  analysisMessages: readonly CoinAnalysisMsg[];
  onAnalyse: () => void;
  posts: readonly SourcePostItem[];
  ticket: CoinTicketData;
  orders: readonly PendingOrderItem[];
  conditions: ReadonlyArray<{ text: string; checked: boolean; onToggle: () => void }>;
}

export interface SourceCardItem {
  name: string;
  icon: 'x' | 'tg' | 'none';
  mode: string;
  detail: string;
}

export interface SourcesScreenData {
  webSearchAvailable: boolean;
  webSearchDisabledReason?: string;
  webQuery: string;
  onWebQueryChange: (q: string) => void;
  onWebSearchSubmit: () => void;
  webResult: {
    log: readonly string[];
    md: string;
    live: boolean;
    ended: boolean;
    followed: boolean;
    onDone: () => void;
    onToggleFollow: () => void;
  } | null;
  postsAvailable: boolean;
  postsUnavailableReason?: string;
  postTab: 0 | 1 | 2;
  onPostTabChange: (tab: 0 | 1 | 2) => void;
  posts: readonly SourcePostItem[];
  selectedPost: {
    read: string;
    rows: ReadonlyArray<{ label: string; value: string }>;
    followed: boolean;
    canFollow: boolean;
    sym: string;
    note: string;
    onToggleFollow: () => void;
    onOpenCoin: () => void;
  } | null;
  topics: ReadonlyArray<{ text: string; onRemove: () => void }>;
  topicsUnavailableReason?: string;
  sources: readonly SourceCardItem[];
  sourcesUnavailableReason?: string;
}

export interface DeskAgentOpinion {
  name: string;
  selected: boolean;
  ariaLabel: string;
  stemHeight: '22px' | '10px' | '6px';
  highlighted: boolean;
  idle: boolean;
  prob: number | null;
  prevProb: number | null;
  sayText: string;
  onPick: () => void;
}

export interface DeskSessionItem {
  id: string;
  at: string;
  act: string;
  selected: boolean;
  onPick: () => void;
}

export interface DeskMessageItem {
  id: string;
  who: string;
  kind: string;
  view: string;
  md: string;
  live: boolean;
  onDone: () => void;
  tool?: {
    name: string;
    status: string;
    args: string;
    result: string;
    running: boolean;
  };
  evidence?: ReadonlyArray<{ field: string; claim: string }>;
}

export interface DeskRoundItem {
  id: string;
  title: string;
  desc: string;
  multiCol: boolean;
  messages: readonly DeskMessageItem[];
}

export interface DeskScreenData {
  pulse?: PulseInfo;
  activity?: readonly ActivityRow[];
  agents: readonly DeskAgentOpinion[];
  scaleNote: string;
  showBreakeven: boolean;
  sessions: readonly DeskSessionItem[];
  when: string;
  title: string;
  canReplay: boolean;
  replayLabel: string;
  onReplay: () => void;
  rounds: readonly DeskRoundItem[];
  emptyReason?: string;
  checks: ReadonlyArray<{ name: string; value: string; limit: string }> | null;
  checksUnavailableReason?: string;
  meter: ReadonlyArray<{ name: string; value: string }>;
  askAvailable: boolean;
  askDisabledReason?: string;
  askLabel: string;
  draft: string;
  onDraftChange: (v: string) => void;
  onAskSubmit: () => void;
  levels?: LevelLookup;
}

export interface HistoryDayBar {
  label: string;
  netMicroUsdt: number;
  upPx: number;
  dnPx: number;
}

export interface HistoryEpisodeRow {
  id: string;
  at: string;
  side: string;
  setup: string;
  entryText: string;
  exitText: string;
  netMicroUsdt: number | null;
  rText: string;
  why: string;
  review: string;
  selected: boolean;
  onSelect: () => void;
}

export interface LessonRow {
  id: string;
  text: string;
  meta: string;
}

export interface HistoryScreenData {
  heading: string;
  tableTitle: string;
  days: readonly HistoryDayBar[];
  episodes: readonly HistoryEpisodeRow[];
  selectedEpisode: HistoryEpisodeRow | null;
  episodesUnavailableReason?: string;
  lessonsIntro: string;
  lessons: readonly LessonRow[];
  lessonsUnavailableReason?: string;
}

export interface SettingsAccountDetail {
  name: string;
  canUse: boolean;
  onUse: () => void;
  canEdit: boolean;
  editDisabledReason?: string;
  modes: ReadonlyArray<{ label: string; active: boolean; onPick: () => void }>;
  modeNote: string;
  dailyLimits: ReadonlyArray<{ label: string; active: boolean; onPick: () => void }>;
  riskLimits: ReadonlyArray<{ label: string; active: boolean; onPick: () => void }>;
  leverageLimits: ReadonlyArray<{ label: string; active: boolean; onPick: () => void }>;
  rows: ReadonlyArray<{ label: string; value: string; tone?: Tone }>;
  note: string;
  canDelete: boolean;
  onDeleteComplete: () => void;
}

export interface NewAccountFormData {
  available: boolean;
  disabledReason?: string;
  type: AccountType;
  types: ReadonlyArray<{ id: AccountType; label: string; active: boolean; onPick: () => void }>;
  about: string;
  name: string;
  onNameChange: (v: string) => void;
  isPaper: boolean;
  starts: ReadonlyArray<{ label: string; active: boolean; onPick: () => void }>;
  envSnippet: string;
  onSubmit: () => void;
  onCancel: () => void;
}

export interface SystemGroup {
  title: string;
  note: string;
  rows: ReadonlyArray<{ key: string; value: string; tone?: Tone }>;
}

export interface SettingsScreenData {
  /** Model and level that the Trader process reports. */
  runningModel?: string;
  canAddAccount: boolean;
  adding: boolean;
  onStartAdd: () => void;
  accounts: readonly AccountMenuItem[];
  newAccount: NewAccountFormData;
  selectedAccount: SettingsAccountDetail;
  systemTitle: string;
  systemGroups: readonly SystemGroup[];
  maxSize: {
    available: boolean;
    disabledReason?: string;
    options: ReadonlyArray<{ label: string; active: boolean; onPick: () => void }>;
    note: string;
  };
  canLogout: boolean;
  onLogout?: () => void;
}

export interface AppDataModel {
  isDemo: boolean;
  alert: AlertInfo | null;
  statusStrip?: string;
  headerAccount: HeaderAccount;
  accounts: readonly AccountMenuItem[];
  halt: HaltControl;
  searchCoins: readonly SearchCoinItem[];
  canWebSearchFromModal: boolean;
  webSearchModalReason?: string;
  onWebSearch: (query: string) => void;
  today: TodayScreenData;
  radar: RadarScreenData;
  coin: CoinScreenData;
  sources: SourcesScreenData;
  desk: DeskScreenData;
  history: HistoryScreenData;
  settings: SettingsScreenData;
  onNavigate?: (screen: ScreenId, extra?: { coin?: string; deskWake?: number; adding?: boolean }) => void;
}
