// Live data source wired exclusively to real `tetik console` API endpoints.
// Never imports demo fixtures, never fills missing data with zero or guesses,
// fails closed on stale (>90s) or disconnected data, and polls every 5s when visible.

import { useEffect, useRef, useState } from 'preact/hooks';
import {
  apiFetchJson,
  probePaperControls,
  type ApiActionResponse,
  type ApiBoardRow,
  type ApiDeskView,
  type ApiEpisodeRow,
  type ApiLearnView,
  type ApiShadowView,
  type ApiSourceCardRow,
  type ApiStateView,
  type ApiSystemView,
} from './api';
import type {
  AlertInfo,
  AppDataModel,
  DeskMessageItem,
  DeskRoundItem,
  HistoryDayBar,
  HistoryEpisodeRow,
  LessonRow,
  PendingOrderItem,
  SourceCardItem,
} from './types';
import {
  decimalPnlTone,
  formatAgeTR,
  formatAltPrice,
  formatBytesTR,
  formatDateTimeTR,
  formatDayNumberTR,
  formatDecimal,
  formatLots,
  formatLotsApi,
  formatMicroUsdt,
  formatPercent,
  formatSignedDecimal,
  formatTickLevel,
  formatTicks,
  formatTimeTR,
  utcDayIndex,
} from '../lib/format';
import {
  baseSymbol,
  headlineCoin,
  percentPpm,
  RADAR_STALE_MS,
  radarKind,
  radarPhase,
  radarState,
  sourceName,
  summarizeCandles,
  type ApiCandles,
  type ApiPostRow,
  type ApiRadarView,
} from './market';
import { buildAccounts, type ApiStrategyView } from './accounts';
import { buildActivity, buildPulse, outageAlert, outageText, type ApiActivityItem } from './activity';
import type { ScreenId } from '../lib/router';

export const STALE_THRESHOLD_MS = 90_000;
const POLL_INTERVAL_MS = 5_000;

export interface LiveSnapshot {
  shadow: ApiShadowView | null;
  shadowError: string | null;
  state: ApiStateView | null;
  system: ApiSystemView | null;
  episodes: ApiEpisodeRow[] | null;
  board: ApiBoardRow[] | null;
  desk: ApiDeskView | null;
  selectedDeskId: number | null;
  sources: ApiSourceCardRow[] | null;
  learn: ApiLearnView | null;
  /** null: the endpoint is off or failed. */
  radar?: ApiRadarView | null;
  posts?: ApiPostRow[] | null;
  activity?: ApiActivityItem[] | null;
  strategy?: ApiStrategyView | null;
  candles?: Record<string, ApiCandles | null>;
  ledgerAvailable: boolean;
  controlsAvailable: boolean;
  lastSuccessAtMs: number | null;
  disconnected: boolean;
  disconnectError: string | null;
}

export interface LiveUiState {
  coinSym: string;
  radarTab: 'candidates' | 'watchlist';
  selectedEpisodeId: number | null;
  selectedDeskRole: string;
  selectedRadarSym?: string;
  selectedPostKey?: string;
  addingAccount: boolean;
  haltMessage: string | null;
  maxSizeLots: number | null;
  maxSizeMessage: string | null;
}

export interface LiveActions {
  onNavigate: (screen: ScreenId, extra?: { coin?: string }) => void;
  onSelectRadarTab: (tab: 'candidates' | 'watchlist') => void;
  onSelectEpisode: (id: number) => void;
  onSelectDesk: (id: number) => void;
  onSelectDeskRole: (role: string) => void;
  onSelectRadar?: (sym: string) => void;
  onSelectPost?: (key: string) => void;
  onStartAddAccount: () => void;
  onCancelAddAccount: () => void;
  onTriggerHaltOrResume: () => void;
  onSetMaxSize: (lots: number) => void;
  onLogout: () => void;
}

function modeLabel(mode: string | undefined): string {
  if (!mode) return 'Ölçülmedi';
  if (mode === 'paper') return 'Simülasyon';
  if (mode === 'shadow') return 'Gölge';
  if (mode === 'demo') return 'Binance demo';
  if (mode === 'live') return 'Canlı';
  return mode;
}

function sideLabel(side: string | null | undefined): string {
  if (!side) return 'Ölçülmedi';
  const low = side.toLowerCase();
  if (low === 'long' || low === 'buy') return 'Long';
  if (low === 'short' || low === 'sell') return 'Short';
  return side;
}

function feedLabel(feed: string | undefined): { text: string; danger: boolean } {
  switch (feed) {
    case 'live':
      return { text: 'Canlı', danger: false };
    case 'stale':
      return { text: 'Eski', danger: true };
    case 'degraded':
      return { text: 'Boşluklu', danger: true };
    case 'missing':
      return { text: 'Ölçülmedi', danger: true };
    default:
      return { text: feed ?? 'Ölçülmedi', danger: true };
  }
}

function sourceIconFor(name: string): 'x' | 'tg' | 'none' {
  const low = name.toLowerCase();
  if (low.startsWith('x:') || low.startsWith('@') || low.includes('twitter')) return 'x';
  if (low.startsWith('tg:') || low.includes('telegram')) return 'tg';
  return 'none';
}

function sourceModeLabel(mode: string | null): string {
  if (!mode) return 'Ölçülmedi';
  if (mode === 'context') return 'Bağlam';
  if (mode === 'signal') return 'Sinyal';
  if (mode === 'muted' || mode === 'disabled') return 'Kapalı';
  return mode;
}

function lessonStatusLabel(status: string | null): string {
  switch (status) {
    case 'confirmed':
      return 'onaylı';
    case 'supported':
      return 'destekli';
    case 'core':
      return 'çekirdek';
    case 'hypothesis':
      return 'hipotez';
    case 'revoked':
      return 'geri alındı';
    case 'retired':
      return 'emekli';
    default:
      return status ?? 'belirsiz';
  }
}

function boardBodyToMarkdown(body: unknown): string {
  if (body === null || body === undefined) return 'İçerik yok.';
  if (typeof body === 'string') return body;
  if (typeof body === 'object') {
    const rec = body as Record<string, unknown>;
    const textKeys = ['summary', 'text', 'rationale', 'thesis', 'reason', 'message', 'note'];
    for (const key of textKeys) {
      if (typeof rec[key] === 'string' && rec[key]!.trim()) {
        return rec[key] as string;
      }
    }
    return '```\n' + JSON.stringify(body, null, 2) + '\n```';
  }
  return String(body);
}

const DESK_RISK: Record<string, string> = {
  normal: 'risk normal',
  elevated: 'risk yükselmiş',
  avoid: 'uzak dur',
};

/** The news analyst never gives a direction; its first evidence item is the risk state. */
function deskNewsRisk(board: readonly { author: string | null; body: unknown }[]): string | undefined {
  const body = board.find((b) => b.author === 'news')?.body as
    | { verdict?: { evidence?: Array<{ claim?: unknown }> } }
    | null
    | undefined;
  const claim = body?.verdict?.evidence?.[0]?.claim;
  return typeof claim === 'string' ? DESK_RISK[claim] : undefined;
}

function boardKindLabel(kind: string | null): string {
  switch (kind) {
    case 'Alert':
      return 'çağrı';
    case 'Verdict':
      return 'görüş';
    case 'Challenge':
      return 'itiraz';
    case 'Revision':
      return 'düzeltme';
    case 'Question':
      return 'soru';
    case 'Answer':
      return 'cevap';
    case 'Decision':
      return 'karar';
    default:
      return kind ?? 'not';
  }
}

function roleDisplayName(role: string | null): string {
  if (!role) return 'Ajan';
  const map: Record<string, string> = {
    trader: 'Trader',
    structure: 'Yapı',
    setup: 'Kurulum',
    flow: 'Akış',
    source: 'Kaynak',
    news: 'Haber',
    skeptic: 'Şüpheci',
    analyst: 'Analist',
    desk: 'Masa',
  };
  return map[role.toLowerCase()] ?? role;
}

/**
 * Pure transformation from real API snapshot -> unified AppDataModel.
 * Exported directly for deterministic unit testing of missing/stale/disconnected/halt rules.
 */
export function buildLiveModel(
  snap: LiveSnapshot,
  nowMs: number,
  ui: LiveUiState,
  actions: LiveActions,
): AppDataModel {
  const shadowState = snap.shadow?.available ? snap.shadow.state : null;
  const stateUnavail = new Set(snap.state?.unavailable ?? []);
  const sysUnavail = new Set(snap.system?.unavailable ?? []);

  // Freshness & Staleness computation (90s rule)
  let shadowAgeMs: number | null = null;
  if (snap.shadow?.available) {
    if (typeof snap.shadow.age_ms === 'number') {
      const sinceFetch = snap.lastSuccessAtMs !== null ? Math.max(0, nowMs - snap.lastSuccessAtMs) : 0;
      shadowAgeMs = snap.shadow.age_ms + sinceFetch;
    } else if (typeof shadowState?.updated_ms === 'number') {
      shadowAgeMs = Math.max(0, nowMs - shadowState.updated_ms);
    }
  }

  const shadowStale =
    (shadowAgeMs !== null && shadowAgeMs > STALE_THRESHOLD_MS) ||
    (snap.shadow?.available === true && snap.shadow.fresh === false) ||
    stateUnavail.has('shadow_state_stale') ||
    shadowState?.feed?.stale === true;

  const disconnectAgeMs =
    snap.disconnected && snap.lastSuccessAtMs !== null
      ? Math.max(0, nowMs - snap.lastSuccessAtMs)
      : null;

  const isStaleOrLost = snap.disconnected || shadowStale;

  // Alert banner (Decision 6: show age when disconnected or >90s stale)
  let alert: AlertInfo | null = null;
  if (snap.disconnected) {
    if (snap.lastSuccessAtMs !== null && disconnectAgeMs !== null) {
      alert = {
        title: `Bağlantı koptu, ${formatTimeTR(snap.lastSuccessAtMs)}`,
        detail: `Ekrandaki sayılar ${formatAgeTR(disconnectAgeMs)} eski. Bağlantı gelince yenilenir.`,
      };
    } else {
      alert = {
        title: 'Sunucuya ulaşılamıyor',
        detail: snap.disconnectError
          ? `Bağlantı kurulamadı (${snap.disconnectError}). Yeniden deneniyor.`
          : 'Bağlantı kurulamadı. Yeniden deneniyor.',
      };
    }
  } else if (shadowStale) {
    const updatedMs = shadowState?.updated_ms;
    const ageText = shadowAgeMs !== null ? formatAgeTR(shadowAgeMs) : '90 sn üstü';
    alert = {
      title:
        typeof updatedMs === 'number'
          ? `Veri eski, ${formatTimeTR(updatedMs)}`
          : 'Veri eski',
      detail: `Son güncelleme ${ageText} önce. Ekrandaki sayılar eski olabilir.`,
    };
  }

  const counters = shadowState?.counters;
  const modelFailures = counters?.model_failures ?? 0;
  // An older paper process does not name the cause; the activity list may.
  const modelError =
    counters?.model_error ?? snap.activity?.find((i) => i.kind === 'model_error' || i.kind === 'desk_failed') ?? null;
  const outage = outageAlert(modelError, modelFailures, counters?.model_retry_at_ms);
  alert = alert ?? outage;

  // Confirmed halt state (ONLY from server response — never guessed!)
  const confirmedHalted = Boolean(snap.state?.halted || shadowState?.guard?.halted);

  const pulse = buildPulse(
    nowMs,
    shadowState?.feed?.last_kline_ms ?? undefined,
    !shadowState
      ? 'Trader durumu okunamıyor'
      : isStaleOrLost
        ? 'Trader verisi eski'
        : counters?.model_disabled
          ? 'Model kapatıldı'
          : confirmedHalted
            ? 'Yeni girişler durduruldu'
            : outage
              ? outageText(modelError)
              : null,
    shadowState && !isStaleOrLost && outage ? counters?.model_retry_at_ms : null,
    shadowState?.scalp === true,
  );
  const activity = buildActivity(snap.activity ?? [], shadowState?.last_decision ?? null);

  // Balance & PnL (strict integer micro-USDT; NEVER fill missing with zero!)
  let equityMicroUsdt: number | null = null;
  let equityFromLedgerFallback = false;
  if (shadowState?.account) {
    if (typeof shadowState.account.equity_micro_usdt === 'number') {
      equityMicroUsdt = shadowState.account.equity_micro_usdt;
    } else if (typeof shadowState.account.wallet_micro_usdt === 'number') {
      equityMicroUsdt = shadowState.account.wallet_micro_usdt;
    }
  } else if (snap.state && snap.state.balance_micro_usdt > 0) {
    equityMicroUsdt = snap.state.balance_micro_usdt;
    equityFromLedgerFallback = true;
  }

  // Position (prefer richer shadow position, fallback to /api/state position)
  const shPos = shadowState?.position ?? null;
  const stPos = snap.state?.position ?? null;
  const hasPosition = Boolean(shPos || stPos);
  const posSide = shPos?.side ?? stPos?.side ?? null;
  const posLots = shPos?.qty_lots ?? stPos?.lots ?? null;
  const posLeverage = shPos?.leverage ?? null;
  const openMicroUsdt =
    typeof shPos?.unrealized_micro_usdt === 'number'
      ? shPos.unrealized_micro_usdt
      : typeof stPos?.unrealized_micro_usdt === 'number'
        ? stPos.unrealized_micro_usdt
        : null;

  const entryTicks =
    typeof shPos?.entry_ticks === 'number'
      ? shPos.entry_ticks
      : stPos?.entry
        ? Math.round(Number(stPos.entry) * 10)
        : null;
  const markTicks = typeof shPos?.mark_ticks === 'number' ? shPos.mark_ticks : null;
  const stopTicks = typeof shPos?.stop_ticks === 'number' && shPos.stop_ticks > 0 ? shPos.stop_ticks : null;
  const targetTicks =
    typeof shPos?.target_ticks === 'number' && shPos.target_ticks > 0 ? shPos.target_ticks : null;

  // Today / realized PnL (strict integer sum of today's closed UTC-day episodes + unrealized, or shadow realized)
  let dayLabel = 'Bugün';
  let dayMicroUsdt: number | null = null;
  let dayUnavailableText: string | undefined;
  const todayUtcDay = utcDayIndex(nowMs);

  if (snap.episodes !== null) {
    let closedTodayMicro = 0n;
    let countedClosed = 0;
    for (const ep of snap.episodes) {
      if (ep.closed_at !== null && ep.net_micro_usdt !== null && utcDayIndex(ep.closed_at) === todayUtcDay) {
        closedTodayMicro += BigInt(Math.trunc(ep.net_micro_usdt));
        countedClosed += 1;
      }
    }
    if (countedClosed > 0 || openMicroUsdt !== null) {
      const total = closedTodayMicro + BigInt(Math.trunc(openMicroUsdt ?? 0));
      dayMicroUsdt = Number(total);
    } else if (typeof shadowState?.account?.realized_pnl_micro_usdt === 'number') {
      dayLabel = 'Gerçekleşen';
      dayMicroUsdt = shadowState.account.realized_pnl_micro_usdt;
    } else {
      dayMicroUsdt = null;
      dayUnavailableText = 'Ölçülmedi';
    }
  } else if (typeof shadowState?.account?.realized_pnl_micro_usdt === 'number') {
    dayLabel = 'Gerçekleşen';
    dayMicroUsdt = shadowState.account.realized_pnl_micro_usdt;
  } else {
    dayUnavailableText = 'Ölçülmedi';
  }

  // Balance label with timestamp & age if stale/disconnected
  let balanceLabel = 'Bakiye, USDT';
  if (snap.disconnected && snap.lastSuccessAtMs !== null && disconnectAgeMs !== null) {
    balanceLabel = `Bakiye, USDT, ${formatTimeTR(snap.lastSuccessAtMs)} itibarıyla (${formatAgeTR(disconnectAgeMs)} eski)`;
  } else if (shadowStale && shadowAgeMs !== null) {
    const ts = shadowState?.updated_ms ? `${formatTimeTR(shadowState.updated_ms)} itibarıyla, ` : '';
    balanceLabel = `Bakiye, USDT (${ts}${formatAgeTR(shadowAgeMs)} eski)`;
  } else if (equityFromLedgerFallback) {
    balanceLabel = 'Bakiye, USDT (gölge yok, defter kaydı)';
  }

  // Pending order from shadow
  const liveOrders: PendingOrderItem[] = [];
  if (shadowState?.pending) {
    const p = shadowState.pending;
    const pSide = p.Direction > 0 ? 'long' : 'short';
    liveOrders.push({
      id: 'shadow-pending',
      sym: 'BTC',
      title: `BTC ${pSide}, ${formatLots(p.Lots)} BTC`,
      detail: `giriş ${formatTickLevel(p.Entry)}, stop ${formatTickLevel(p.Stop)}${
        p.Target > 0 ? `, hedef ${formatTickLevel(p.Target)}` : ''
      }`,
      canCancel: false,
      cancelDisabledReason: 'Emir iptali konsoldan bağlı değil.',
      onCancel: () => {},
    });
  }

  // Risk summary lines
  let riskLine1 = 'Pozisyon yok';
  let riskLine2 = 'Risk altında para yok';
  if (hasPosition) {
    const parts = [sideLabel(posSide)];
    if (posLots !== null) parts.push(`${formatLots(posLots)} BTC`);
    if (posLeverage !== null) parts.push(`${posLeverage}×`);
    riskLine1 = parts.join(' ');
    const levelNotes: string[] = [];
    if (entryTicks !== null) levelNotes.push(`Giriş ${formatTickLevel(entryTicks)}`);
    if (stopTicks !== null) levelNotes.push(`stop ${formatTickLevel(stopTicks)}`);
    else if (stateUnavail.has('position.stop')) levelNotes.push('stop ölçülmedi');
    if (targetTicks !== null) levelNotes.push(`hedef ${formatTickLevel(targetTicks)}`);
    riskLine2 = levelNotes.length > 0 ? levelNotes.join(', ') : 'Seviye bilgisi ölçülmedi';
  } else if (!snap.shadow?.available && !snap.state) {
    riskLine1 = 'Durum ölçülmedi';
    riskLine2 = snap.shadowError ?? 'Gölge dosyası okunamadı.';
  } else if (confirmedHalted) {
    riskLine1 = 'Yeni girişler durduruldu';
    riskLine2 =
      snap.state && snap.state.open_episodes > 0
        ? `${snap.state.open_episodes} açık kayıt var`
        : 'Risk altında para yok';
  }

  // Last decision / reasoning
  // A restarted Trader has no decision in its state yet; the ledger still has one.
  const noted = snap.activity?.find((i) => i.kind === 'decision');
  const lastDec =
    shadowState?.last_decision ??
    (noted ? { at_ms: noted.at, text: noted.text, model: noted.model, truncated: false } : null);
  const distinctDeskIds = Array.from(
    new Set(
      (snap.board ?? [])
        .map((r) => r.desk_id)
        .filter((id): id is number => typeof id === 'number' && id > 0),
    ),
  );
  const hasAnyDesk = distinctDeskIds.length > 0;

  const reasoning = lastDec
    ? {
        when:
          typeof lastDec.at_ms === 'number'
            ? `Son karar, ${formatTimeTR(lastDec.at_ms)}`
            : 'Son karar',
        action: confirmedHalted ? 'Durduruldu' : 'Trader notu',
        why:
          (lastDec.text ?? 'Karar metni boş.') +
          (lastDec.truncated ? '\n\n*Metin sunucuda kısaltıldı.*' : ''),
        whyIsMarkdown: true,
        flip: stateUnavail.has('agent.last_wake')
          ? 'Ayrıntılı iptal seviyesi bu uç noktada yok.'
          : 'Güncel durum izleniyor.',
        canOpenDesk: hasAnyDesk,
        onOpenDesk: () => actions.onNavigate('masa'),
      }
    : {
        when: snap.shadow?.available
          ? typeof shadowState?.updated_ms === 'number'
            ? `Güncelleme ${formatTimeTR(shadowState.updated_ms)}`
            : 'Gölge durumu'
          : 'Veri yok',
        action: confirmedHalted
          ? 'Durduruldu'
          : snap.shadow?.available
            ? 'Bekliyor'
            : 'Ölçülmedi',
        why: snap.shadow?.available
          ? 'Gölge durumunda henüz kaydedilmiş ajan kararı yok.'
          : (snap.shadowError ?? 'Gölge durumu dosyası bulunamadı veya okunamadı.'),
        whyIsMarkdown: false,
        flip: 'Yeni karar oluşunca burada görünür.',
        canOpenDesk: hasAnyDesk,
        onOpenDesk: () => actions.onNavigate('masa'),
      };

  // Account summary (single connected console instance)
  const rawMode = snap.state?.mode ?? shadowState?.mode ?? 'paper';
  const accKind = modeLabel(rawMode);
  const accType = rawMode === 'live' ? 'real' : rawMode === 'demo' ? 'demo' : 'paper';
  const accName =
    rawMode === 'shadow'
      ? 'Gölge hesap'
      : rawMode === 'paper'
        ? 'Simülasyon hesabı'
        : `Tetik (${accKind})`;

  const singleAccountItem = {
    id: 'live-main',
    name: accName,
    kindLabel: accKind,
    type: accType as 'paper' | 'demo' | 'real',
    active: true,
    selectedForView: !ui.addingAccount,
    waitingKey: false,
    permissionLabel: snap.controlsAvailable ? 'durdurma ve boyut açık' : 'salt okunur',
    equityMicroUsdt,
    dayMicroUsdt,
    onSelect: () => {},
    onInspect: () => actions.onCancelAddAccount(),
  };

  // Status strip (halt confirmation OR read-only controls reason)
  let statusStrip: string | undefined;
  if (ui.haltMessage) {
    statusStrip = ui.haltMessage;
  } else if (!snap.controlsAvailable && snap.lastSuccessAtMs !== null) {
    statusStrip =
      'Salt okunur mod. Durdurma ve boyut talimatı için console --paper-controls ile başlatılmalı.';
  }

  // --- Desk (Masa) from /api/board + /api/desk/{id} ---
  const deskView = snap.desk;
  // Only roles that `tetik desk` calls; any other recorded role is added below.
  const roleOrder = ['Yapı', 'Kurulum', 'Akış', 'Haber', 'Şüpheci'];
  const verdictsByRole = new Map<string, { prob: number | null; prev: number | null; dir: string | null }>();

  if (deskView) {
    const sortedVerdicts = [...deskView.verdicts].sort((a, b) => (a.round ?? 0) - (b.round ?? 0));
    for (const v of sortedVerdicts) {
      const name = roleDisplayName(v.role);
      const pPct = typeof v.p_win === 'number' ? Math.round(v.p_win * 100) : null;
      const existing = verdictsByRole.get(name);
      if (existing) {
        verdictsByRole.set(name, {
          prob: pPct ?? existing.prob,
          prev: existing.prob !== null && pPct !== null && pPct !== existing.prob ? existing.prob : existing.prev,
          dir: v.direction ?? existing.dir,
        });
      } else {
        verdictsByRole.set(name, { prob: pPct, prev: null, dir: v.direction });
      }
    }
  }

  const allRoles = Array.from(new Set([...roleOrder, ...verdictsByRole.keys()]));
  const deskSides = (deskView?.verdicts ?? [])
    .filter((v) => v.role !== 'skeptic' && v.direction)
    .map((v) => v.direction);
  const deskHasThesis = ['long', 'short'].some((d) => deskSides.filter((s) => s === d).length >= 2);
  const newsRisk = deskNewsRisk(deskView?.board ?? []);
  const deskSay = (name: string): string => {
    const info = verdictsByRole.get(name);
    if (!info) {
      if (!deskView) return 'bekliyor';
      return name === 'Şüpheci' && !deskHasThesis ? 'ortak tez çıkmadı' : 'yanıt vermedi';
    }
    if (info.prob !== null) return '';
    if (name === 'Haber') return newsRisk ?? 'risk okunamadı';
    return info.dir ? sideLabel(info.dir) : 'yön yok';
  };
  const deskAgents = allRoles.map((name) => {
    const info = verdictsByRole.get(name);
    const on = ui.selectedDeskRole === name;
    const idle = !info;
    return {
      name,
      selected: on,
      ariaLabel: `${name}${info?.dir ? `, ${sideLabel(info.dir)}` : ''}${info?.prob !== null && info?.prob !== undefined ? `, yüzde ${info.prob}` : `, ${deskSay(name)}`}, yalnızca bunu göster`,
      stemHeight: (idle ? '6px' : '10px') as '22px' | '10px' | '6px',
      highlighted: on,
      idle,
      prob: info?.prob ?? null,
      prevProb: info?.prev ?? null,
      sayText: deskSay(name),
      onPick: () => actions.onSelectDeskRole(on ? '' : name),
    };
  });

  const deskRounds: DeskRoundItem[] = [];
  if (deskView) {
    const byRound = new Map<string, DeskMessageItem[]>();
    for (const row of deskView.board) {
      const authorName = roleDisplayName(row.author);
      if (ui.selectedDeskRole && ui.selectedDeskRole !== authorName) continue;
      const rKey = row.round !== null ? String(row.round) : 'genel';
      const list = byRound.get(rKey) ?? [];
      list.push({
        id: String(row.id),
        who: authorName,
        kind: boardKindLabel(row.kind),
        view: row.at !== null ? formatTimeTR(row.at) : '',
        md: boardBodyToMarkdown(row.body),
        live: false,
        onDone: () => {},
      });
      byRound.set(rKey, list);
    }
    for (const [rKey, msgs] of byRound.entries()) {
      deskRounds.push({
        id: rKey,
        title: rKey === 'genel' ? 'Kayıtlar' : `${rKey}. tur`,
        desc: '',
        multiCol: rKey === '1' && msgs.length > 1,
        messages: msgs,
      });
    }
  }

  const deskSessions = distinctDeskIds.map((id) => {
    const rows = (snap.board ?? []).filter((b) => b.desk_id === id);
    const decision = rows.find((b) => b.kind === 'Decision');
    const sample = decision ?? rows[0];
    const title = decision
      ? boardBodyToMarkdown(decision.body).split('\n')[0]!.replace(/\*/g, '').trim().slice(0, 60)
      : '';
    return {
      id: String(id),
      at: sample?.at ? formatTimeTR(sample.at) : `#${id}`,
      act: title || (sample?.kind ? `${boardKindLabel(sample.kind)} (#${id})` : `Masa #${id}`),
      selected: snap.selectedDeskId === id,
      onPick: () => actions.onSelectDesk(id),
    };
  });

  const distinctModels = deskView
    ? Array.from(new Set(deskView.verdicts.map((v) => v.model).filter((m): m is string => Boolean(m))))
    : [];
  const deskDurationText =
    deskView?.desk.started_at && deskView.desk.ended_at && deskView.desk.ended_at >= deskView.desk.started_at
      ? formatAgeTR(deskView.desk.ended_at - deskView.desk.started_at)
      : 'Ölçülmedi';

  // --- History (Geçmiş) from /api/episodes + /api/learn ---
  const dayBuckets = new Map<number, bigint>();
  for (const ep of snap.episodes ?? []) {
    if (ep.closed_at !== null && ep.net_micro_usdt !== null) {
      const d = utcDayIndex(ep.closed_at);
      dayBuckets.set(d, (dayBuckets.get(d) ?? 0n) + BigInt(Math.trunc(ep.net_micro_usdt)));
    }
  }

  const last14Keys: number[] = [];
  for (let offset = 13; offset >= 0; offset -= 1) {
    last14Keys.push(todayUtcDay - offset);
  }
  const dayTotalsMicro = last14Keys.map((k) => Number(dayBuckets.get(k) ?? 0n));
  const maxDayMicro = Math.max(1_000_000, ...dayTotalsMicro.map((v) => Math.abs(v)));
  const sum14Micro = dayTotalsMicro.reduce((a, b) => a + b, 0);
  const closedCount = (snap.episodes ?? []).filter((e) => e.closed_at !== null).length;

  const histDays: HistoryDayBar[] = last14Keys.map((dayKey, i) => {
    const val = dayTotalsMicro[i] ?? 0;
    const isToday = i === last14Keys.length - 1;
    return {
      label: isToday ? 'Bugün' : formatDayNumberTR(dayKey * 86_400_000 + 43_200_000),
      netMicroUsdt: val,
      upPx: val > 0 ? (val / maxDayMicro) * 36 : 0,
      dnPx: val < 0 ? (-val / maxDayMicro) * 36 : 0,
    };
  });

  const histRows: HistoryEpisodeRow[] = (snap.episodes ?? []).map((ep) => ({
    id: String(ep.id),
    at: ep.closed_at !== null ? formatDateTimeTR(ep.closed_at) : ep.opened_at !== null ? `Açık (${formatDateTimeTR(ep.opened_at)})` : `#${ep.id}`,
    side: sideLabel(ep.side),
    setup: ep.setup || 'Belirtilmedi',
    entryText: 'Yok',
    exitText: 'Yok',
    netMicroUsdt: ep.net_micro_usdt,
    rText: ep.r_multiple !== null ? formatSignedDecimal(ep.r_multiple, 1) : 'Ölçülmedi',
    why: `Kayıt #${ep.id}${ep.setup ? `, kurulum: ${ep.setup}` : ''}. Giriş/çıkış fiyatı ve gerekçe metni /api/episodes yanıtında yer almıyor.`,
    review:
      ep.opened_at !== null
        ? `Açılış: ${formatDateTimeTR(ep.opened_at)}${ep.closed_at !== null ? `, kapanış: ${formatDateTimeTR(ep.closed_at)}` : ' (hâlâ açık)'}.`
        : 'Zaman damgası yok.',
    selected: ui.selectedEpisodeId === ep.id,
    onSelect: () => actions.onSelectEpisode(ep.id),
  }));

  const selectedEp =
    histRows.find((r) => r.selected) ?? histRows[0] ?? null;

  // Lessons from /api/learn
  const rawLessons = snap.learn?.lessons ?? [];
  const confirmedLessons = rawLessons.filter(
    (l) => l.status === 'confirmed' || l.status === 'supported' || l.status === 'core',
  );
  const lessonRows: LessonRow[] = rawLessons.map((l) => {
    const parts: string[] = [lessonStatusLabel(l.status)];
    if (l.scope) parts.push(l.scope);
    if (l.support !== null || l.contradict !== null) {
      parts.push(`${l.support ?? 0} destek, ${l.contradict ?? 0} karşı`);
    }
    return {
      id: String(l.id),
      text: l.text ?? `Ders #${l.id}`,
      meta: parts.join(' · '),
    };
  });

  // --- Sources from /api/sources ---
  const liveSourceCards: SourceCardItem[] = (snap.sources ?? []).map((s) => {
    const details: string[] = [];
    if (s.calls && s.calls > 0) {
      details.push(`${s.calls} çağrı`);
      if (s.followable_r_mean !== null) {
        details.push(`takip edilebilir ${formatSignedDecimal(s.followable_r_mean, 2)} R`);
      } else if (s.timely_r_mean !== null) {
        details.push(`ortalama ${formatSignedDecimal(s.timely_r_mean, 2)} R`);
      }
      if (s.deleted_or_edited && s.deleted_or_edited > 0) {
        details.push(`${s.deleted_or_edited} silinen/düzenlenen`);
      }
    } else {
      details.push('Henüz ölçülmedi');
    }
    return {
      name: sourceName(s.source),
      icon: sourceIconFor(s.source),
      mode: sourceModeLabel(s.mode),
      detail: details.join(', '),
    };
  });

  // --- Settings system groups from /api/system + /api/state + /api/shadow ---
  const feedInfo = feedLabel(
    snap.system?.feed ?? (shadowState ? (shadowState.feed?.stale ? 'stale' : 'live') : 'missing'),
  );
  const systemTitle = snap.disconnected
    ? 'Sunucuyla bağlantı koptu'
    : shadowStale
      ? 'Piyasa verisi eski'
      : confirmedHalted
        ? 'Yeni girişler durduruldu'
        : snap.system?.feed === 'missing' && !snap.shadow?.available
          ? 'Gölge verisi henüz yok'
          : 'Bağlantı açık';

  const llmText =
    shadowState?.counters?.model_disabled
      ? 'Devre dışı'
      : sysUnavail.has('llm')
        ? 'Ölçülmedi'
        : (snap.system?.llm ?? 'Ölçülmedi');

  const ledgerMissingReason =
    'Bu bölüm için console --db veya --paper-controls ile başlatılmalı.';

  // Coin screen: public candles for any coin, position data for BTCUSDT only
  const isBtc = ui.coinSym === 'BTC';
  const coinMarket = summarizeCandles(snap.candles?.[ui.coinSym]);
  const coinPriceText =
    isBtc && markTicks !== null ? formatTicks(markTicks, 1) : (coinMarket?.priceText ?? 'Ölçülmedi');
  const percentText = (v: number) => formatPercent(v);

  // --- Radar from /api/radar ---
  const radarView = snap.radar?.available ? snap.radar : null;
  const radarRows = radarView?.candidates ?? [];
  const radarAge =
    radarView?.at_ms !== undefined ? Math.max(0, nowMs - radarView.at_ms) : null;
  const radarStale = radarAge !== null && radarAge > RADAR_STALE_MS;
  const radarPick =
    radarRows.find((r) => baseSymbol(r.candidate.symbol) === ui.selectedRadarSym) ?? radarRows[0];
  const radarCoin = (sym: string) => radarRows.find((r) => baseSymbol(r.candidate.symbol) === sym);
  const radarReady = radarRows.filter((r) => r.candidate.state === 'ready').length;
  const radarUnavailable = radarView
    ? radarRows.length === 0
      ? 'Son taramada eşiği geçen aday çıkmadı.'
      : undefined
    : snap.radar
      ? 'İlk tarama henüz bitmedi.'
      : 'Radar bu sunucuda kapalı: console --radar-report ile başlatılmadı.';
  const radarFunding = radarCoin(ui.coinSym)?.candidate.snapshot.funding_ppb;
  const pickMarket = radarPick
    ? summarizeCandles(snap.candles?.[baseSymbol(radarPick.candidate.symbol)])
    : null;

  // --- News from /api/posts. Untrusted text: shown as plain text only. ---
  const newsPosts = (snap.posts ?? []).map((p, i) => {
    const [title = '', ...rest] = (p.text ?? '').split('\n');
    const key = `${p.source}/${p.id}`;
    const sym = headlineCoin(title);
    return {
      key,
      body: rest.join(' '),
      item: {
        id: i,
        who: sourceName(p.source),
        at: p.at !== null ? formatDateTimeTR(p.at) : '',
        text: title,
        sourceIcon: 'web' as const,
        sym,
        summary: '',
        tag: '',
        selected: false,
        onPick: () => actions.onSelectPost?.(key),
        onOpenInSources: () => {
          actions.onSelectPost?.(key);
          actions.onNavigate('kaynak');
        },
      },
    };
  });
  const pickedPost = newsPosts.find((p) => p.key === ui.selectedPostKey) ?? newsPosts[0];
  if (pickedPost) pickedPost.item.selected = true;

  return {
    isDemo: false,
    alert,
    statusStrip,
    headerAccount: {
      id: 'live-main',
      name: accName,
      kindLabel: accKind,
      type: accType,
      real: rawMode === 'live',
      equityMicroUsdt,
      dayMicroUsdt,
      dimmed: isStaleOrLost || equityFromLedgerFallback,
    },
    accounts: [singleAccountItem],
    halt: {
      available: snap.controlsAvailable,
      disabledReason: snap.controlsAvailable
        ? undefined
        : 'Durdurma kapalı: console --paper-controls ile başlatılmadı.',
      halted: confirmedHalted,
      pendingMessage: ui.haltMessage ?? undefined,
      onTrigger: actions.onTriggerHaltOrResume,
    },
    searchCoins: [
      {
        sym: 'BTC',
        name: 'Bitcoin',
        priceText: markTicks !== null ? formatTicks(markTicks, 1) : 'Ölçülmedi',
        change24hText: '',
        change24hTone: 'mut',
        watched: false,
        onOpen: () => actions.onNavigate('coin', { coin: 'BTC' }),
      },
      ...radarRows
        .filter((r) => baseSymbol(r.candidate.symbol) !== 'BTC')
        .map(({ candidate: c }) => ({
          sym: baseSymbol(c.symbol),
          name: 'Radar adayı',
          priceText: formatAltPrice(c.snapshot.close / 1e8),
          change24hText: percentPpm(c.snapshot.ret_24h_ppm),
          change24hTone: decimalPnlTone(c.snapshot.ret_24h_ppm),
          watched: false,
          onOpen: () => actions.onNavigate('coin', { coin: baseSymbol(c.symbol) }),
        })),
    ],
    canWebSearchFromModal: false,
    webSearchModalReason: 'İnternette arama henüz bağlı değil.',
    onWebSearch: () => {},
    today: {
      balanceLabel,
      equityMicroUsdt,
      equityUnavailableText: 'Ölçülmedi',
      dayLabel,
      dayMicroUsdt,
      dayUnavailableText,
      hasPosition,
      // Flat is a real zero only when the paper state itself says there is no position.
      openMicroUsdt: openMicroUsdt ?? (shadowState?.position === null && !stPos ? 0 : null),
      riskLine1,
      riskLine2,
      dimmed: isStaleOrLost || equityFromLedgerFallback,
      orders: liveOrders,
      chart: {
        available: false,
        unavailableReason: 'Gün içi bakiye eğrisi henüz kaydedilmiyor.',
        nowPct: 0,
        eqTopPct: 50,
        eqPath: 'M0 0',
        eqDimmed: true,
        baseMicroUsdt: 0,
        hasPosition: false,
        fanUpPath: 'M0 0',
        fanDownPath: 'M0 0',
        tgtTopPct: 50,
        stpTopPct: 50,
        tgtEqMicroUsdt: 0,
        stpEqMicroUsdt: 0,
        stpDayMicroUsdt: 0,
        limYPct: 90,
        limMicroUsdt: 0,
        leftMicroUsdt: 0,
        timeframes: [],
        levels: [],
        wickPath: 'M0 0',
        bodyUpPath: 'M0 0',
        bodyDnPath: 'M0 0',
        tradeLinesPath: 'M0 0',
        pxTopPct: 50,
        priceTicks: 0,
        trades: [],
        wakes: [],
        selectedWakeIndex: 0,
        onSelectWake: () => {},
        nextWakeText: '',
      },
      liveLevels: {
        entryTicks,
        markTicks,
        stopTicks,
        targetTicks,
      },
      market: summarizeCandles(snap.candles?.BTC),
      pulse,
      accounts: buildAccounts(
        snap.strategy,
        snap.episodes,
        shadowState?.position?.unrealized_micro_usdt ?? null,
        shadowState ? !!shadowState.position : null,
        shadowState?.model ?? '',
      ),
      reasoning,
    },
    radar: {
      tab: ui.radarTab,
      onTabChange: actions.onSelectRadarTab,
      title:
        ui.radarTab === 'watchlist'
          ? 'İzleme listesi kapalı'
          : radarView
            ? `${radarReady} aday hazır, ${radarRows.length - radarReady} aday izleniyor`
            : 'Radar sonucu yok',
      subtitle:
        ui.radarTab === 'watchlist'
          ? 'İzleme listesi henüz sunucuda bağlı değil.'
          : radarView && radarAge !== null
            ? `${radarView.scanned ?? 0} sözleşme tarandı, son tarama ${formatAgeTR(radarAge)} önce.${radarStale ? ' Sonuç eski, tarayıcı durmuş olabilir.' : ''} Radar emir göndermez.`
            : (radarUnavailable ?? ''),
      candidates: radarRows.map(({ candidate: c }) => {
        const sym = baseSymbol(c.symbol);
        const open = () => actions.onNavigate('coin', { coin: sym });
        return {
          sym,
          side: sideLabel(c.side),
          kind: radarKind(c.kind),
          phase: radarPhase(c.phase),
          r1Text: percentPpm(c.snapshot.ret_1h_ppm),
          r4Text: percentPpm(c.snapshot.ret_4h_ppm),
          total: c.total,
          stateLabel: radarState(c.state),
          ready: c.state === 'ready' && !radarStale,
          selected: c === radarPick?.candidate,
          watched: false,
          onSelect: () => actions.onSelectRadar?.(sym),
          onOpen: open,
          onToggleWatch: () => {},
        };
      }),
      watchlist: [],
      selected: radarPick
        ? {
            sym: baseSymbol(radarPick.candidate.symbol),
            side: sideLabel(radarPick.candidate.side),
            kind: radarKind(radarPick.candidate.kind),
            wickPath: pickMarket?.paths.wick ?? 'M0 0',
            bodyUpPath: pickMarket?.paths.up ?? 'M0 0',
            bodyDnPath: pickMarket?.paths.dn ?? 'M0 0',
            why: `${radarPhase(radarPick.candidate.phase)} evre. 24 saatte ${percentPpm(radarPick.candidate.snapshot.ret_24h_ppm)}, 1 saatte ${percentPpm(radarPick.candidate.snapshot.ret_1h_ppm)}.`,
            axes: [
              { name: 'Hareket', value: radarPick.candidate.axes.probability, danger: false },
              { name: 'Yön', value: radarPick.candidate.axes.direction, danger: false },
              { name: 'Giriş', value: radarPick.candidate.axes.entry, danger: false },
              { name: 'Yapılabilirlik', value: radarPick.candidate.axes.executability, danger: false },
              { name: 'Tuzak riski', value: radarPick.candidate.axes.trap, danger: true },
            ],
            flip: radarPick.plan
              ? `Stop ${formatAltPrice(radarPick.plan.stop_e8 / 1e8)} seviyesine dokunursa fikir geçersiz. Giriş ${formatAltPrice(radarPick.plan.entry_e8 / 1e8)}, hedef ${formatAltPrice(radarPick.plan.target_e8 / 1e8)}.`
              : 'Bu aday için plan çıkmadı.',
            watched: false,
            canWatch: false,
            onToggleWatch: () => {},
            onOpen: () => actions.onNavigate('coin', { coin: baseSymbol(radarPick.candidate.symbol) }),
          }
        : null,
      unavailableReason: radarUnavailable,
      watchlistUnavailableReason: 'İzleme listesi henüz sunucuda bağlı değil.',
    },
    coin: {
      sym: ui.coinSym,
      name: isBtc ? 'Bitcoin' : ui.coinSym,
      priceText: coinPriceText,
      change24hText: coinMarket ? percentText(coinMarket.r24) : 'Ölçülmedi',
      change24hTone: coinMarket ? decimalPnlTone(coinMarket.r24) : 'mut',
      canWatch: false,
      watched: false,
      watchDisabledReason: 'İzleme listesi henüz bağlı değil.',
      onToggleWatch: () => {},
      chartAvailable: coinMarket !== null,
      chartUnavailableReason: `${ui.coinSym}USDT için mum verisi alınamadı.`,
      wickPath: coinMarket?.paths.wick ?? 'M0 0',
      bodyUpPath: coinMarket?.paths.up ?? 'M0 0',
      bodyDnPath: coinMarket?.paths.dn ?? 'M0 0',
      r1Text: coinMarket ? percentText(coinMarket.r1) : 'Ölçülmedi',
      r4Text: coinMarket ? percentText(coinMarket.r4) : 'Ölçülmedi',
      volText: coinMarket?.volumeText ?? 'Ölçülmedi',
      fundText:
        radarFunding !== undefined ? formatPercent(radarFunding / 1e7, 3) : 'Ölçülmedi',
      analysisAvailable: false,
      analysisUnavailableReason: 'Coin başına ajan analizi henüz bağlı değil.',
      analysisNote: 'Bağlı değil',
      analysisButtonLabel: 'Analiz et',
      analysisMessages: [],
      onAnalyse: () => {},
      posts: newsPosts.filter((p) => p.item.sym === ui.coinSym).slice(0, 5).map((p) => p.item),
      ticket: {
        where: `${accName}, ${accKind.toLowerCase()}`,
        disabled: true,
        disabledReason: 'Elle işlem açma henüz bağlı değil.',
        sides: ['Long', 'Short'].map((label) => ({ label, active: false, onPick: () => {} })),
        risks: ['%1', '%2', '%3'].map((label) => ({ label, active: false, onPick: () => {} })),
        stops: ['%1', '%2', '%3', '%5'].map((label) => ({ label, active: false, onPick: () => {} })),
        targets: ['1,5×', '2×', '3×'].map((label) => ({ label, active: false, onPick: () => {} })),
        rows: [],
        guardError: '',
        holdLabel: 'Emir verilemez',
        canHold: false,
        onHoldComplete: () => {},
        canAskDesk: false,
        askDeskDisabledReason: 'Masaya soru gönderme henüz bağlı değil.',
        onAskDesk: () => {},
      },
      orders: isBtc ? liveOrders : [],
      conditions: [],
    },
    sources: {
      webSearchAvailable: false,
      webSearchDisabledReason: 'İnternette gezinme henüz bağlı değil.',
      webQuery: '',
      onWebQueryChange: () => {},
      onWebSearchSubmit: () => {},
      webResult: null,
      postsAvailable: newsPosts.length > 0,
      postsUnavailableReason: newsPosts.length > 0 ? undefined : 'Henüz arşivlenmiş gönderi yok.',
      postTab: 0,
      onPostTabChange: () => {},
      posts: newsPosts.map((p) => p.item),
      selectedPost: pickedPost
        ? {
            read: pickedPost.body || pickedPost.item.text,
            rows: [
              { label: 'Kaynak', value: pickedPost.item.who },
              { label: 'Yayın', value: pickedPost.item.at },
              { label: 'Kullanım', value: 'Yalnızca bağlam' },
            ],
            followed: false,
            canFollow: false,
            sym: pickedPost.item.sym,
            note: 'Haber metni tek başına işlem açtıramaz. Son 12 saatin başlıklarını masadaki haber analisti risk için okur.',
            onToggleFollow: () => {},
            onOpenCoin: () =>
              actions.onNavigate('coin', { coin: pickedPost.item.sym || 'BTC' }),
          }
        : null,
      topics: [],
      topicsUnavailableReason: 'Konu takibi henüz sunucuda bağlı değil.',
      sources: liveSourceCards,
      sourcesUnavailableReason: snap.ledgerAvailable ? undefined : ledgerMissingReason,
    },
    desk: {
      pulse,
      activity,
      agents: deskAgents,
      scaleNote: deskView
        ? 'İşlemin kazanma olasılığı. Ölçek %20 ile %70 arası.'
        : snap.ledgerAvailable
          ? 'Seçili masa kaydı yok.'
          : ledgerMissingReason,
      showBreakeven: Boolean(deskView && deskView.verdicts.length > 0),
      sessions: deskSessions,
      when: deskView?.desk.started_at
        ? formatDateTimeTR(deskView.desk.started_at)
        : 'Masa kaydı',
      title: deskView
        ? (deskView.desk.decision || `Masa #${deskView.desk.id}`)
        : snap.ledgerAvailable
          ? 'Henüz masa kaydı yok'
          : 'Masa kapalı',
      canReplay: false,
      replayLabel: 'Baştan izle',
      onReplay: () => {},
      rounds: deskRounds,
      emptyReason: deskView
        ? deskRounds.length === 0
          ? 'Bu masada kayıtlı mesaj yok.'
          : undefined
        : snap.ledgerAvailable
          ? 'Henüz masa oturumu yok. Masa her saatlik kapanıştan sonra toplanır.'
          : ledgerMissingReason,
      checks: null,
      checksUnavailableReason: 'Kod denetimi ayrıntısı mevcut /api/desk yanıtında yok.',
      meter: [
        { name: 'Model', value: distinctModels.length > 0 ? distinctModels.join(', ') : 'Ölçülmedi' },
        { name: 'Tetik', value: deskView?.desk.trigger_id ?? 'Ölçülmedi' },
        { name: 'Mesaj', value: deskView ? String(deskView.board.length) : 'Ölçülmedi' },
        { name: 'Süre', value: deskDurationText },
      ],
      askAvailable: false,
      askDisabledReason: 'Masaya soru gönderme henüz bağlı değil.',
      askLabel: 'Masaya sor',
      draft: '',
      onDraftChange: () => {},
      onAskSubmit: () => {},
    },
    history: {
      heading: !snap.ledgerAvailable
        ? 'Geçmiş kayıtları kapalı'
        : closedCount > 0
          ? `14 günde ${formatMicroUsdt(sum14Micro, 2, true)} USDT`
          : 'Henüz kapalı işlem yok',
      tableTitle: histRows.length > 0 ? 'İşlemler' : 'Henüz işlem kaydı yok',
      days: histDays,
      episodes: histRows,
      selectedEpisode: selectedEp,
      episodesUnavailableReason: snap.ledgerAvailable ? undefined : ledgerMissingReason,
      lessonsIntro:
        confirmedLessons.length > 0
          ? `${confirmedLessons.length} onaylı veya destekli ders kayıtlı.`
          : 'Onaylı ders yok. Bir hipotez, yeni veride kanıtlanmadan kararları etkilemez.',
      lessons: lessonRows,
      lessonsUnavailableReason: snap.ledgerAvailable ? undefined : ledgerMissingReason,
    },
    settings: {
      runningModel: shadowState?.model,
      canAddAccount: false,
      adding: ui.addingAccount,
      onStartAdd: actions.onStartAddAccount,
      accounts: [singleAccountItem],
      newAccount: {
        available: false,
        disabledReason: 'Çoklu hesap yönetimi henüz sunucuda bağlı değil.',
        type: 'paper',
        types: [],
        about: '',
        name: '',
        onNameChange: () => {},
        isPaper: false,
        starts: [],
        envSnippet: '',
        onSubmit: () => {},
        onCancel: actions.onCancelAddAccount,
      },
      selectedAccount: {
        name: accName,
        canUse: false,
        onUse: () => {},
        canEdit: false,
        editDisabledReason: 'Çoklu hesap ve sınır düzenleme henüz sunucuda bağlı değil.',
        modes: [
          { label: 'Yalnızca izler', active: !snap.controlsAvailable, onPick: () => {} },
          { label: 'Simülasyon denetimi', active: snap.controlsAvailable, onPick: () => {} },
        ],
        modeNote: '',
        dailyLimits: [],
        riskLimits: [],
        leverageLimits: [],
        rows: [
          { label: 'Mod', value: accKind },
          { label: 'Sembol', value: shadowState?.symbol ?? 'BTCUSDT' },
          {
            label: 'Durum',
            value: confirmedHalted
              ? 'Durduruldu'
              : shadowState && !isStaleOrLost
                ? 'Çalışıyor'
                : 'Güncel durum yok',
            tone: confirmedHalted ? 'dn' : undefined,
          },
          {
            label: 'Açık kayıt',
            value: snap.state ? String(snap.state.open_episodes) : 'Ölçülmedi',
          },
          { label: 'Borsaya yazma', value: rawMode === 'live' ? 'Kapalı (salt okunur)' : 'Yok' },
        ],
        note: 'Anahtarlar yalnızca sunucuda tutulur ve geri gösterilmez.',
        canDelete: false,
        onDeleteComplete: () => {},
      },
      systemTitle,
      systemGroups: [
        {
          title: 'Ajan',
          note: 'Ölçülemeyen alanlar sunucunun unavailable listesinden okunur.',
          rows: [
            {
              key: 'Model',
              value: shadowState?.last_decision?.model ?? llmText,
              tone: shadowState?.counters?.model_disabled ? 'dn' : undefined,
            },
            {
              key: 'Durum / koşul',
              value: stateUnavail.has('agent.condition')
                ? 'Ölçülmedi'
                : (snap.state?.agent.condition || 'Ölçülmedi'),
            },
            {
              key: 'Bütçe seviyesi',
              value: stateUnavail.has('agent.budget_level')
                ? 'Ölçülmedi'
                : (snap.state?.agent.budget_level || 'Ölçülmedi'),
            },
            {
              key: 'Uyanış sayısı',
              value:
                typeof shadowState?.counters?.wakes === 'number'
                  ? String(shadowState.counters.wakes)
                  : 'Ölçülmedi',
            },
          ],
        },
        {
          title: 'Sınırlar',
          note: 'Risk sınırları henüz konsol API’sinden okunmuyor.',
          rows: [
            {
              key: 'Giriş izni',
              value:
                shadowState?.guard?.entries_enabled === undefined
                  ? 'Ölçülmedi'
                  : shadowState.guard.entries_enabled
                    ? 'Açık (simülasyon)'
                    : 'Kapalı',
            },
            {
              key: 'LLM çağrı / hata',
              value:
                shadowState?.counters
                  ? `${shadowState.counters.llm_calls ?? 0} / ${shadowState.counters.llm_errors ?? 0}`
                  : 'Ölçülmedi',
            },
          ],
        },
        {
          title: 'Süreçler',
          note: '',
          rows: [
            {
              key: 'Piyasa verisi',
              value:
                shadowAgeMs !== null
                  ? `${feedInfo.text} (${formatAgeTR(shadowAgeMs)})`
                  : feedInfo.text,
              tone: feedInfo.danger || shadowStale ? 'dn' : undefined,
            },
            {
              key: 'Kayıt defteri',
              value: snap.system
                ? `${formatBytesTR(snap.system.ledger_bytes)}, ${formatDecimal(snap.system.event_count, 0)} olay`
                : 'Ölçülmedi',
            },
            {
              key: 'Son olay',
              value: snap.system?.last_event ?? 'Ölçülmedi',
            },
            {
              key: 'Saat farkı',
              value: sysUnavail.has('clock_skew_ms')
                ? 'Ölçülmedi'
                : snap.system
                  ? `${snap.system.clock_skew_ms} ms`
                  : 'Ölçülmedi',
            },
            {
              key: 'Borsaya yazma',
              value: 'Kapalı',
            },
          ],
        },
        {
          title: 'Klavye',
          note: '',
          rows: [
            { key: 'Ekran değiştir', value: '1 ile 6 arası' },
            { key: 'Coin ara', value: '/' },
            { key: 'Tema', value: 'T' },
            { key: 'Durdur', value: 'Tab ile gel, Enter’ı basılı tut' },
          ],
        },
      ],
      maxSize: {
        available: snap.controlsAvailable,
        disabledReason: snap.controlsAvailable
          ? undefined
          : 'Boyut talimatı kapalı: console --paper-controls ile başlatılmadı.',
        options: [1, 2, 3, 5].map((lots) => ({
          label: formatLots(lots),
          active: ui.maxSizeLots === lots,
          onPick: () => actions.onSetMaxSize(lots),
        })),
        note: ui.maxSizeMessage ?? 'BTC cinsinden (yalnızca --paper-controls ile kaydedilir)',
      },
      canLogout: true,
      onLogout: actions.onLogout,
    },
  };
}

export interface UseLiveSourceOptions {
  token: string;
  coinSym: string;
  onNavigate: (screen: ScreenId, extra?: { coin?: string }) => void;
  onUnauthorized: () => void;
  onLogout: () => void;
}

export function useLiveSource(opts: UseLiveSourceOptions): AppDataModel {
  const [nowMs, setNowMs] = useState(() => Date.now());
  const [snap, setSnap] = useState<LiveSnapshot>({
    shadow: null,
    shadowError: null,
    state: null,
    system: null,
    episodes: null,
    board: null,
    desk: null,
    selectedDeskId: null,
    sources: null,
    learn: null,
    ledgerAvailable: false,
    controlsAvailable: false,
    lastSuccessAtMs: null,
    disconnected: false,
    disconnectError: null,
  });

  const [radarTab, setRadarTab] = useState<'candidates' | 'watchlist'>('candidates');
  const [selectedEpisodeId, setSelectedEpisodeId] = useState<number | null>(null);
  const [selectedDeskRole, setSelectedDeskRole] = useState('');
  const [selectedRadarSym, setSelectedRadarSym] = useState('');
  const [selectedPostKey, setSelectedPostKey] = useState('');
  const [market, setMarket] = useState<Pick<LiveSnapshot, 'radar' | 'posts' | 'candles' | 'strategy'>>({});
  const [addingAccount, setAddingAccount] = useState(false);
  const [haltMessage, setHaltMessage] = useState<string | null>(null);
  const [maxSizeLots, setMaxSizeLots] = useState<number | null>(null);
  const [maxSizeMessage, setMaxSizeMessage] = useState<string | null>(null);

  const selectedDeskRef = useRef<number | null>(null);
  selectedDeskRef.current = snap.selectedDeskId;
  const unauthRef = useRef(opts.onUnauthorized);
  unauthRef.current = opts.onUnauthorized;

  // Probe --paper-controls once per token
  useEffect(() => {
    let active = true;
    probePaperControls(opts.token).then((res) => {
      if (!active) return;
      if (res === 'unauthorized') {
        unauthRef.current();
        return;
      }
      if (res === 'enabled' || res === 'disabled') {
        setSnap((prev) => ({ ...prev, controlsAvailable: res === 'enabled' }));
      }
    });
    return () => {
      active = false;
    };
  }, [opts.token]);

  // Radar, news and candles change slowly: poll them apart, every 20 seconds while visible.
  // A failure here never marks the paper state as disconnected.
  const radarFirst = market.radar?.candidates?.[0]?.candidate.symbol;
  const chartSyms = Array.from(
    new Set(['BTC', opts.coinSym, selectedRadarSym || (radarFirst ? baseSymbol(radarFirst) : 'BTC')]),
  ).join(',');
  useEffect(() => {
    let cancelled = false;
    const load = async () => {
      if (document.visibilityState !== 'visible') return;
      const syms = chartSyms.split(',');
      const [radar, posts, strategy, ...candles] = await Promise.all([
        apiFetchJson<ApiRadarView>('/api/radar', opts.token),
        apiFetchJson<ApiPostRow[]>('/api/posts?limit=60', opts.token),
        apiFetchJson<ApiStrategyView>('/api/strategy', opts.token),
        ...syms.map((s) =>
          apiFetchJson<ApiCandles>(`/api/candles?symbol=${encodeURIComponent(s)}`, opts.token, {
            timeoutMs: 8000,
          }),
        ),
      ]);
      if (cancelled) return;
      if (radar.kind === 'unauthorized') {
        unauthRef.current();
        return;
      }
      setMarket({
        radar: radar.kind === 'ok' ? radar.data : null,
        posts: posts.kind === 'ok' ? posts.data : null,
        strategy: strategy.kind === 'ok' ? strategy.data : null,
        candles: Object.fromEntries(
          candles.map((c, i) => [syms[i]!, c.kind === 'ok' ? c.data : null]),
        ),
      });
    };
    void load();
    const id = window.setInterval(() => void load(), 20_000);
    const onVisible = () => void load();
    document.addEventListener('visibilitychange', onVisible);
    return () => {
      cancelled = true;
      window.clearInterval(id);
      document.removeEventListener('visibilitychange', onVisible);
    };
  }, [opts.token, chartSyms]);

  // Visible 5-second polling
  useEffect(() => {
    let cancelled = false;
    let pollTimer: number | null = null;

    const pollOnce = async () => {
      if (cancelled) return;
      const [shRes, stRes, sysRes, epRes, bdRes, srcRes, lrnRes, actRes] = await Promise.all([
        apiFetchJson<ApiShadowView>('/api/shadow', opts.token),
        apiFetchJson<ApiStateView>('/api/state', opts.token),
        apiFetchJson<ApiSystemView>('/api/system', opts.token),
        apiFetchJson<ApiEpisodeRow[]>('/api/episodes?limit=500', opts.token),
        apiFetchJson<ApiBoardRow[]>('/api/board?limit=100', opts.token),
        apiFetchJson<ApiSourceCardRow[]>('/api/sources', opts.token),
        apiFetchJson<ApiLearnView>('/api/learn', opts.token),
        apiFetchJson<ApiActivityItem[]>('/api/activity', opts.token),
      ]);
      if (cancelled) return;

      const all = [shRes, stRes, sysRes, epRes, bdRes, srcRes, lrnRes];
      if (all.some((r) => r.kind === 'unauthorized')) {
        unauthRef.current();
        return;
      }

      const anyHttpReachable = all.some(
        (r) => r.kind === 'ok' || r.kind === 'not_found' || (r.kind === 'http_error' && r.data !== undefined),
      );
      const tickNow = Date.now();
      setNowMs(tickNow);

      if (!anyHttpReachable) {
        const netErr = all.find((r) => r.kind === 'network_error');
        setSnap((prev) => ({
          ...prev,
          disconnected: true,
          disconnectError: netErr?.kind === 'network_error' ? netErr.error : 'Sunucu yanıt vermiyor',
        }));
        return;
      }

      // Shadow view can legitimately come back with 200, 404, or 503 with JSON body
      const shadowData =
        shRes.kind === 'ok' || shRes.kind === 'not_found' || shRes.kind === 'http_error'
          ? (shRes.data ?? null)
          : null;

      const boardRows = bdRes.kind === 'ok' ? bdRes.data : null;
      const deskIds = Array.from(
        new Set(
          (boardRows ?? [])
            .map((b) => b.desk_id)
            .filter((id): id is number => typeof id === 'number' && id > 0),
        ),
      );
      const targetDeskId =
        selectedDeskRef.current && deskIds.includes(selectedDeskRef.current)
          ? selectedDeskRef.current
          : (deskIds[0] ?? null);

      let deskData: ApiDeskView | null = null;
      if (targetDeskId !== null) {
        const dRes = await apiFetchJson<ApiDeskView>(`/api/desk/${targetDeskId}`, opts.token);
        if (cancelled) return;
        if (dRes.kind === 'unauthorized') {
          unauthRef.current();
          return;
        }
        if (dRes.kind === 'ok') {
          deskData = dRes.data;
        }
      }

      setSnap((prev) => ({
        ...prev,
        shadow: shadowData,
        shadowError: shadowData?.error ?? null,
        state: stRes.kind === 'ok' ? stRes.data : null,
        system: sysRes.kind === 'ok' ? sysRes.data : null,
        episodes: epRes.kind === 'ok' ? epRes.data : null,
        board: boardRows,
        desk: deskData,
        selectedDeskId: targetDeskId,
        sources: srcRes.kind === 'ok' ? srcRes.data : null,
        learn: lrnRes.kind === 'ok' ? lrnRes.data : null,
        activity: actRes.kind === 'ok' ? actRes.data : null,
        ledgerAvailable: stRes.kind === 'ok' || sysRes.kind === 'ok',
        lastSuccessAtMs: tickNow,
        disconnected: false,
        disconnectError: null,
      }));
    };

    const schedule = () => {
      if (pollTimer !== null) window.clearTimeout(pollTimer);
      if (cancelled || document.visibilityState !== 'visible') return;
      pollTimer = window.setTimeout(async () => {
        await pollOnce();
        schedule();
      }, POLL_INTERVAL_MS);
    };

    const onVisibilityChange = () => {
      if (document.visibilityState === 'visible') {
        void pollOnce().then(schedule);
      } else if (pollTimer !== null) {
        window.clearTimeout(pollTimer);
        pollTimer = null;
      }
    };

    void pollOnce().then(schedule);
    document.addEventListener('visibilitychange', onVisibilityChange);

    // Keep displayed age ticking every 5s even while disconnected
    const clockId = window.setInterval(() => {
      if (document.visibilityState === 'visible') setNowMs(Date.now());
    }, POLL_INTERVAL_MS);

    return () => {
      cancelled = true;
      if (pollTimer !== null) window.clearTimeout(pollTimer);
      window.clearInterval(clockId);
      document.removeEventListener('visibilitychange', onVisibilityChange);
    };
  }, [opts.token]);

  const handleSelectDesk = async (id: number) => {
    setSelectedDeskRole('');
    setSnap((prev) => ({ ...prev, selectedDeskId: id }));
    const res = await apiFetchJson<ApiDeskView>(`/api/desk/${id}`, opts.token);
    if (res.kind === 'unauthorized') {
      unauthRef.current();
      return;
    }
    if (res.kind === 'ok') {
      setSnap((prev) => ({ ...prev, desk: res.data, selectedDeskId: id }));
    }
  };

  const handleTriggerHaltOrResume = async () => {
    if (!snap.controlsAvailable) return;
    const isHalted = Boolean(snap.state?.halted || snap.shadow?.state?.guard?.halted);
    const endpoint = isHalted ? '/api/resume' : '/api/halt';
    const res = await apiFetchJson<ApiActionResponse>(endpoint, opts.token, {
      method: 'POST',
    });
    if (res.kind === 'unauthorized') {
      unauthRef.current();
      return;
    }
    if (res.kind === 'ok' && res.status === 202) {
      // Decision 5: Only show confirmation on 202; never mark halted/resumed until server reports it.
      setHaltMessage(
        isHalted
          ? 'Devam isteği alındı; sistem yeniden başlatılınca etkili olur.'
          : 'Durdurma isteği alındı',
      );
    } else if (res.kind === 'not_found') {
      setSnap((prev) => ({ ...prev, controlsAvailable: false }));
      setHaltMessage('Durdurma kapalı: console --paper-controls ile başlatılmadı.');
    } else {
      setHaltMessage('İstek sunucu tarafından kabul edilmedi.');
    }
  };

  const handleSetMaxSize = async (lots: number) => {
    if (!snap.controlsAvailable) return;
    const res = await apiFetchJson<ApiActionResponse>('/api/directive', opts.token, {
      method: 'POST',
      body: JSON.stringify({ kind: 'max_size', value: formatLotsApi(lots) }),
    });
    if (res.kind === 'unauthorized') {
      unauthRef.current();
      return;
    }
    if (res.kind === 'ok' && res.status === 202) {
      setMaxSizeLots(lots);
      setMaxSizeMessage(`Talimat kaydedildi. Azami ${formatLots(lots)} BTC.`);
    } else if (res.kind === 'not_found') {
      setSnap((prev) => ({ ...prev, controlsAvailable: false }));
      setMaxSizeMessage('Boyut talimatı kapalı: console --paper-controls ile başlatılmadı.');
    } else {
      setMaxSizeMessage('Talimat kaydedilemedi.');
    }
  };

  return buildLiveModel(
    { ...snap, ...market },
    nowMs,
    {
      coinSym: opts.coinSym,
      radarTab,
      selectedEpisodeId,
      selectedDeskRole,
      selectedRadarSym,
      selectedPostKey,
      addingAccount,
      haltMessage,
      maxSizeLots,
      maxSizeMessage,
    },
    {
      onNavigate: opts.onNavigate,
      onSelectRadarTab: setRadarTab,
      onSelectEpisode: setSelectedEpisodeId,
      onSelectDesk: (id) => {
        void handleSelectDesk(id);
      },
      onSelectDeskRole: setSelectedDeskRole,
      onSelectRadar: setSelectedRadarSym,
      onSelectPost: setSelectedPostKey,
      onStartAddAccount: () => setAddingAccount(true),
      onCancelAddAccount: () => setAddingAccount(false),
      onTriggerHaltOrResume: () => {
        void handleTriggerHaltOrResume();
      },
      onSetMaxSize: (lots) => {
        void handleSetMaxSize(lots);
      },
      onLogout: opts.onLogout,
    },
  );
}
