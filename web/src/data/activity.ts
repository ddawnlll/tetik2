// What the agents did and what they wait for, from /api/activity and the paper state.

import { formatAgeTR, formatDateTimeTR, formatTimeTR } from '../lib/format';
import type { AlertInfo, PulseInfo, ActivityRow } from './types';

export interface ApiActivityItem {
  id: number;
  at: number;
  kind: string;
  text?: string;
  model?: string;
  wake_reason?: string;
  actions?: string[];
  reason?: string;
  limit?: string;
  resets_at_ms?: number;
  count?: number;
  since?: number;
}

export interface ApiModelError {
  reason?: string;
  limit?: string;
  resets_at_ms?: number;
}

const HOUR_MS = 3_600_000;

const LIMIT: Record<string, string> = { '5h': '5 saatlik', weekly: 'haftalık', monthly: 'aylık' };

const WAKE: Record<string, string> = {
  startup: 'başlangıç',
  close_1m: '1 dakikalık mum kapandı',
  close_1h: 'saatlik mum kapandı',
  close_4h: '4 saatlik mum kapandı',
  filled: 'giriş doldu',
  closed: 'pozisyon kapandı',
  order_cancelled: 'emir kaldırıldı',
};

export function outageText(e: ApiModelError | null | undefined): string {
  if (e?.reason === 'provider_quota') {
    return `Modelin ${LIMIT[e.limit ?? ''] ?? 'kullanım'} kotası doldu`;
  }
  if (e?.reason === 'unusable_reply') return 'Model kullanılamayan bir yanıt verdi';
  return 'Model sağlayıcı yanıt vermiyor';
}

/** The first sentence, without markdown, as a row title. */
export function noteTitle(text: string): string {
  const plain = text.replace(/[*_`#]/g, '').replace(/\s+/g, ' ').trim();
  const end = plain.search(/[.!?](\s|$)/);
  const first = end > 0 ? plain.slice(0, end) : plain;
  return first.length > 110 ? `${first.slice(0, 107)}…` : first;
}

export function outageAlert(
  e: ApiModelError | null | undefined,
  failures: number,
  retryAtMs: number | null | undefined,
): AlertInfo | null {
  // One or two failures are routine; a used-up plan is not.
  if (failures <= 0 || (e?.reason !== 'provider_quota' && failures < 3)) return null;
  const retry = typeof retryAtMs === 'number' ? ` Sonraki deneme ${formatTimeTR(retryAtMs)}.` : '';
  const reset = e?.resets_at_ms ? ` Kota ${formatDateTimeTR(e.resets_at_ms)} sıfırlanır.` : '';
  return {
    title: `Ajanlar durdu: ${outageText(e)}`,
    detail: `Bu sürede yeni karar ve yeni işlem yok.${reset}${retry}`,
  };
}

export function buildPulse(
  nowMs: number,
  lastKlineMs: number | undefined,
  blocked: string | null,
  retryAtMs: number | null | undefined,
  everyMinute = false,
): PulseInfo {
  if (blocked) {
    return {
      live: false,
      text: blocked,
      next: typeof retryAtMs === 'number' ? `Sonraki deneme ${formatTimeTR(retryAtMs)}` : '',
    };
  }
  if (everyMinute) {
    return {
      live: true,
      text: lastKlineMs ? `Trader her dakika karar veriyor, son mum ${formatTimeTR(lastKlineMs)}` : 'Trader her dakika karar veriyor',
      next: 'Sonraki karar bir sonraki dakika kapanışında',
    };
  }
  const next = (Math.floor(nowMs / HOUR_MS) + 1) * HOUR_MS;
  return {
    live: true,
    text: lastKlineMs ? `Trader piyasayı izliyor, son mum ${formatTimeTR(lastKlineMs)}` : 'Trader piyasayı izliyor',
    next: `Sonraki karar ${formatTimeTR(next)}, ${formatAgeTR(next - nowMs)} sonra`,
  };
}

export function buildActivity(
  items: readonly ApiActivityItem[],
  latest: { at_ms?: number; text?: string; model?: string; wake_reason?: string; actions?: string[] | null } | null,
): ActivityRow[] {
  const all = [...items];
  // The newest decision reaches the ledger only with the next observation.
  if (latest?.text && latest.at_ms && !all.some((i) => i.kind === 'decision' && i.at >= latest.at_ms!)) {
    all.push({
      id: 0,
      at: latest.at_ms,
      kind: 'decision',
      text: latest.text,
      model: latest.model,
      wake_reason: latest.wake_reason,
      actions: latest.actions ?? [],
    });
  }
  return all
    .sort((a, b) => b.at - a.at)
    .map((i) => {
      if (i.kind === 'decision') {
        return {
          id: `d${i.at}`,
          who: 'Trader',
          when: formatDateTimeTR(i.at),
          title: noteTitle(i.text ?? '') || 'Not boş',
          why: i.wake_reason ? (WAKE[i.wake_reason] ?? i.wake_reason) : '',
          md: i.text ?? '',
          actions: i.actions ?? [],
          problem: false,
        };
      }
      const tries = (i.count ?? 1) > 1 && i.since ? `${i.count} başarısız deneme, ilki ${formatDateTimeTR(i.since)}` : '';
      return {
        id: `${i.kind}${i.id}`,
        who: i.kind === 'desk_failed' ? 'Masa' : 'Trader',
        when: formatDateTimeTR(i.at),
        title:
          i.kind === 'model_disabled'
            ? 'Model kapatıldı, yeniden başlatmak gerekiyor'
            : i.reason === 'desk_failure'
              ? 'Masa toplanamadı'
              : outageText(i),
        why: tries,
        md: '',
        actions: [],
        problem: true,
      };
    });
}
