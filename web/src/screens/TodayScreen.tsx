// Bugün (Today) screen: balance hero, pending orders, synchronized equity & BTCUSDT charts, wakes, and reasoning.

import { useEffect, useRef } from 'preact/hooks';
import type { JSX } from 'preact';
import { CoinIcon } from '../components/CoinIcon';
import { MarkdownView } from '../components/MarkdownView';
import type { TodayScreenData } from '../data/types';
import {
  formatMicroUsdt,
  formatTickLevel,
  formatTicks,
  microPnlTone,
  toneClass,
  formatPercent,
} from '../lib/format';
import { ArrowRight, X } from 'lucide-preact';
import { Icon } from '../components/Icon';

interface TodayScreenProps {
  mainClass: string;
  data: TodayScreenData;
}

export function TodayScreen({ mainClass, data }: TodayScreenProps) {
  const scrollerRef = useRef<HTMLDivElement | null>(null);
  const placedRef = useRef(false);

  useEffect(() => {
    const el = scrollerRef.current;
    if (!el) {
      placedRef.current = false;
      return;
    }
    if (!placedRef.current) {
      placedRef.current = true;
      el.scrollLeft = el.scrollWidth * 0.484 - el.clientWidth * 0.36;
    }
  }, [data.chart.available]);

  const numCls = data.dimmed ? 'c-mut' : 'c-hi';
  const dayCls =
    data.dayMicroUsdt === null
      ? 'c-mut'
      : toneClass(microPnlTone(data.dayMicroUsdt, data.dimmed));
  const openCls =
    data.openMicroUsdt === null
      ? 'c-mut'
      : toneClass(microPnlTone(data.openMicroUsdt, data.dimmed));

  const { chart, reasoning } = data;

  const handleWakeArrows = (e: JSX.TargetedKeyboardEvent<HTMLDivElement>) => {
    const delta = e.key === 'ArrowRight' ? 1 : e.key === 'ArrowLeft' ? -1 : 0;
    if (!delta || chart.wakes.length === 0) return;
    e.preventDefault();
    const nextIdx = Math.max(
      0,
      Math.min(chart.wakes.length - 1, chart.selectedWakeIndex + delta),
    );
    const btn = e.currentTarget.querySelector<HTMLButtonElement>(`#w${nextIdx}`);
    btn?.focus();
    chart.onSelectWake(nextIdx);
  };

  return (
    <main class={`${mainClass} tk-today`}>
      <section class="tk-hero">
        <div class="bal">
          <div class="c-mut">{data.balanceLabel}</div>
          <h1 class={`big tk-big ${numCls}`}>
            {data.equityMicroUsdt !== null
              ? formatMicroUsdt(data.equityMicroUsdt, 2, false)
              : (data.equityUnavailableText ?? 'Ölçülmedi')}
          </h1>
        </div>

        <div class="tk-metric">
          <div class="c-mut">{data.dayLabel}</div>
          <div class={`tk-metric-val ${dayCls}`}>
            {data.dayMicroUsdt !== null
              ? formatMicroUsdt(data.dayMicroUsdt, 2, true)
              : (data.dayUnavailableText ?? 'Ölçülmedi')}
          </div>
        </div>

        {data.hasPosition ? (
          <div class="tk-metric">
            <div class="c-mut">Açık işlem</div>
            <div class={`tk-metric-val ${openCls}`}>
              {data.openMicroUsdt !== null
                ? formatMicroUsdt(data.openMicroUsdt, 2, true)
                : 'Ölçülmedi'}
            </div>
          </div>
        ) : null}

        <div class="tk-risk-summary">
          <div>{data.riskLine1}</div>
          <div class="c-mut">{data.riskLine2}</div>
        </div>
      </section>

      {data.orders.length > 0 ? (
        <section>
          <div class="tk-lbl-pb">Bekleyen emirlerin</div>
          {data.orders.map((o) => (
            <div key={o.id} class="pop tk-order-row">
              <CoinIcon sym={o.sym} size={24} />
              <span class="c-hi fw-500">{o.title}</span>
              <span class="c-mut">{o.detail}</span>
              {o.canCancel ? (
                <button
                  type="button"
                  class="tk-link-btn tk-order-cancel"
                  onClick={o.onCancel}
                >
                  <Icon as={X} size={16} />
                  Vazgeç
                </button>
              ) : (
                <span class="c-mut fs-14 tk-order-cancel">
                  {o.cancelDisabledReason ?? 'İptal kapalı'}
                </span>
              )}
            </div>
          ))}
        </section>
      ) : null}

      {chart.available ? (
        <div class="sc tk-sc" ref={scrollerRef}>
          <div class="ch tk-ch">
            {chart.trades.map((t) => {
              const pnlCls = toneClass(microPnlTone(t.pnlMicroUsdt, t.dimmed));
              return (
                <button
                  key={t.id}
                  type="button"
                  class="span tk-span-btn"
                  aria-label={t.ariaLabel}
                  aria-pressed={t.selected}
                  onClick={t.onSelect}
                  style={{ left: `${t.leftPct.toFixed(2)}%`, width: `${t.widthPct.toFixed(2)}%` }}
                >
                  <span class="tk-span-label">
                    {t.name}
                    <span class={pnlCls}>{formatMicroUsdt(t.pnlMicroUsdt, 2, true)}</span>
                  </span>
                </button>
              );
            })}

            <section class="wipe tk-eq-box" aria-label="Hesap">
              <svg
                aria-hidden="true"
                viewBox="0 0 100 100"
                preserveAspectRatio="none"
                class="tk-svg-fill tk-svg-visible"
              >
                <line
                  x1="0"
                  x2={chart.nowPct.toFixed(2)}
                  y1="25.44"
                  y2="25.44"
                  class="tk-svg-line"
                  vector-effect="non-scaling-stroke"
                />
                <path
                  d={chart.eqPath}
                  fill="none"
                  class={chart.eqDimmed ? 'tk-svg-mut' : 'tk-svg-hi'}
                  stroke-width="2"
                  stroke-linejoin="round"
                  vector-effect="non-scaling-stroke"
                />
                <path
                  d={chart.fanUpPath}
                  fill="none"
                  class="tk-svg-up"
                  stroke-dasharray="2 4"
                  vector-effect="non-scaling-stroke"
                />
                <path
                  d={chart.fanDownPath}
                  fill="none"
                  class="tk-svg-dn"
                  stroke-dasharray="2 4"
                  vector-effect="non-scaling-stroke"
                />
                <line
                  x1="0"
                  x2="100"
                  y1={chart.limYPct.toFixed(2)}
                  y2={chart.limYPct.toFixed(2)}
                  class="tk-svg-dn"
                  stroke-width="2"
                  vector-effect="non-scaling-stroke"
                />
              </svg>

              <span
                class="mv tk-eq-dot"
                aria-hidden="true"
                style={{ left: `${chart.nowPct.toFixed(2)}%`, top: `${chart.eqTopPct.toFixed(2)}%` }}
              />
              <span class="tk-eq-base">Gün başı {formatMicroUsdt(chart.baseMicroUsdt)}</span>

              {chart.hasPosition ? (
                <>
                  <span class="rl tk-eq-proj" style={{ top: `${chart.tgtTopPct.toFixed(2)}%` }}>
                    <span class="c-mut">Hedefe varırsa</span>{' '}
                    {formatMicroUsdt(chart.tgtEqMicroUsdt)}
                  </span>
                  <span class="rl tk-eq-proj" style={{ top: `${chart.stpTopPct.toFixed(2)}%` }}>
                    <span class="c-mut">Stop çalışırsa</span>{' '}
                    {formatMicroUsdt(chart.stpEqMicroUsdt)}
                    <span class="wide">
                      <span class="c-mut">, gün</span>{' '}
                      {formatMicroUsdt(chart.stpDayMicroUsdt, 2, true)}
                    </span>
                  </span>
                </>
              ) : null}

              <span class="rm tk-eq-lim" style={{ top: `${chart.limYPct.toFixed(2)}%` }}>
                <span class="c-mut">Günlük zarar limiti</span>{' '}
                {formatMicroUsdt(chart.limMicroUsdt)}
                <span class="c-mut">, kalan</span> {formatMicroUsdt(chart.leftMicroUsdt)}
              </span>
            </section>

            <div class="tfr tk-tfr">
              <span class="wide tk-tfr-sym">BTCUSDT</span>
              {chart.timeframes.map((tf) => (
                <button
                  key={tf.label}
                  type="button"
                  class="nav tk-tf-btn"
                  aria-pressed={tf.active}
                  aria-current={tf.active ? 'true' : undefined}
                  onClick={tf.onSelect}
                >
                  {tf.label}
                </button>
              ))}
            </div>

            <section class="wipe tk-candle-box" aria-label="BTCUSDT mum grafiği">
              <svg
                aria-hidden="true"
                viewBox="0 0 1000 100"
                preserveAspectRatio="none"
                class="tk-svg-fill"
              >
                {chart.levels.map((l) => (
                  <line
                    key={l.id}
                    x1={(l.xPct * 10).toFixed(1)}
                    x2="1000"
                    y1={l.yPct.toFixed(2)}
                    y2={l.yPct.toFixed(2)}
                    class={`tk-svg-${l.color}`}
                    stroke-dasharray={l.dashed ? '2 4' : undefined}
                    vector-effect="non-scaling-stroke"
                  />
                ))}
                <path
                  d={chart.wickPath}
                  fill="none"
                  class="tk-svg-mut"
                  vector-effect="non-scaling-stroke"
                />
                <path
                  d={chart.bodyUpPath}
                  class="tk-candle-up"
                  vector-effect="non-scaling-stroke"
                />
                <path
                  d={chart.bodyDnPath}
                  class="tk-candle-dn"
                  vector-effect="non-scaling-stroke"
                />
                <path
                  d={chart.tradeLinesPath}
                  fill="none"
                  class="tk-svg-hi"
                  stroke-width="1.5"
                  stroke-dasharray="4 3"
                  vector-effect="non-scaling-stroke"
                />
              </svg>

              {chart.levels.map((l) => (
                <span
                  key={l.id}
                  class={`${l.mid ? 'wide' : 'rl tk-level-r'} tk-level-lbl ${l.mid ? 'c-mut' : 'c-ink'}`}
                  style={
                    l.mid
                      ? { left: `${l.xPct}%`, top: `${l.yPct.toFixed(2)}%` }
                      : { top: `${l.yPct.toFixed(2)}%` }
                  }
                >
                  {l.label}
                </span>
              ))}

              <span
                class={`mv tk-px-lbl ${numCls}`}
                style={{ left: `${chart.nowPct.toFixed(2)}%`, top: `${chart.pxTopPct.toFixed(2)}%` }}
              >
                {formatTicks(chart.priceTicks, 1)}
              </span>
            </section>

            <div
              role="group"
              aria-label="Ajanın baktığı saatler, sağ ve sol okla gez"
              class="tk-wakes"
              onKeyDown={handleWakeArrows}
            >
              {chart.wakes.map((w) => (
                <button
                  key={w.index}
                  type="button"
                  id={`w${w.index}`}
                  class="wake tk-wake-btn"
                  aria-pressed={w.selected}
                  aria-label={w.ariaLabel}
                  onClick={w.onSelect}
                  style={{ left: w.left }}
                >
                  <i
                    class="grow tk-wake-bar"
                    style={{
                      height: w.acted ? '22px' : '8px',
                      background: w.selected || w.acted ? 'var(--hi)' : 'var(--ctl)',
                    }}
                  />
                  <span
                    class={`tk-wake-lbl ${w.selected ? 'c-hi fw-600' : 'c-mut'}`}
                  >
                    {w.label}
                  </span>
                </button>
              ))}
              <span class="tk-next-wake">{chart.nextWakeText}</span>
              <span class="tk-new-day">03 yeni gün</span>
            </div>
          </div>
        </div>
      ) : (
        <section class="tk-live-chart-empty" aria-label="Grafik durumu">
          <div class="tfr tk-tfr">
            <span class="wide tk-tfr-sym">BTCUSDT</span>
            {['5 dk', '15 dk', '1 sa'].map((label) => (
              <button key={label} type="button" class="nav tk-tf-btn" disabled>
                {label}
              </button>
            ))}
          </div>
          {data.liveLevels &&
          (data.liveLevels.markTicks !== null ||
            data.liveLevels.entryTicks !== null ||
            data.liveLevels.stopTicks !== null ||
            data.liveLevels.targetTicks !== null) ? (
            <div class="tk-live-levels">
              {data.liveLevels.markTicks !== null ? (
                <div>
                  <span class="c-mut">İşaret </span>
                  <span class={`fw-500 ${numCls}`}>{formatTicks(data.liveLevels.markTicks, 1)}</span>
                </div>
              ) : null}
              {data.liveLevels.entryTicks !== null ? (
                <div>
                  <span class="c-mut">Giriş </span>
                  <span>{formatTickLevel(data.liveLevels.entryTicks)}</span>
                </div>
              ) : null}
              {data.liveLevels.stopTicks !== null ? (
                <div>
                  <span class="c-mut">Stop </span>
                  <span class={data.dimmed ? 'c-mut' : 'c-dn'}>
                    {formatTickLevel(data.liveLevels.stopTicks)}
                  </span>
                </div>
              ) : null}
              {data.liveLevels.targetTicks !== null ? (
                <div>
                  <span class="c-mut">Hedef </span>
                  <span class={data.dimmed ? 'c-mut' : 'c-up'}>
                    {formatTickLevel(data.liveLevels.targetTicks)}
                  </span>
                </div>
              ) : null}
            </div>
          ) : null}
          {data.market ? (
            <div>
              <div class="tk-coin-stats">
                <span class="c-hi fw-500">BTCUSDT {data.market.priceText}</span>
                <span>Son 4 saat, 5 dk mum</span>
                <span>
                  24 saat <span class="c-ink">{formatPercent(data.market.r24)}</span>
                </span>
              </div>
              <div class="wipe tk-coin-chart" role="img" aria-label="BTCUSDT son 4 saat mum grafiği">
                <svg
                  aria-hidden="true"
                  viewBox="0 0 1000 100"
                  preserveAspectRatio="none"
                  class="tk-svg-fill"
                >
                  <path
                    d={data.market.paths.wick}
                    fill="none"
                    class="tk-svg-mut"
                    vector-effect="non-scaling-stroke"
                  />
                  <path d={data.market.paths.up} class="tk-candle-up" vector-effect="non-scaling-stroke" />
                  <path d={data.market.paths.dn} class="tk-candle-dn" vector-effect="non-scaling-stroke" />
                </svg>
              </div>
            </div>
          ) : null}
          <p class="c-mut" style={{ margin: 0 }}>
            {chart.unavailableReason ??
              'Gün içi bakiye eğrisi ve mum grafiği için sunucu uç noktası henüz bağlı değil.'}
          </p>
        </section>
      )}

      <section aria-live="polite" class="tk-reason">
        <div class="tk-reason-act">
          <div class="c-mut">{reasoning.when}</div>
          <h2>{reasoning.action}</h2>
        </div>

        {reasoning.whyIsMarkdown ? (
          <div class="tk-reason-why">
            <MarkdownView text={reasoning.why} />
          </div>
        ) : (
          <p class="tk-reason-why">{reasoning.why}</p>
        )}

        <div class="tk-reason-flip">
          <div class="c-mut">Fikrimi ne değiştirir</div>
          <div>{reasoning.flip}</div>
          <button
            type="button"
            class="tk-link-btn"
            disabled={!reasoning.canOpenDesk}
            onClick={reasoning.onOpenDesk}
          >
            <Icon as={ArrowRight} size={16} />
            Masada aç
          </button>
        </div>
      </section>
    </main>
  );
}
