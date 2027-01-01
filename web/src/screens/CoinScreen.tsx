// Coin detail screen: price/candles, agent analysis, posts, order ticket (demo-only; never posts orders to network), watch conditions.

import { CoinIcon } from '../components/CoinIcon';
import { HoldButton } from '../components/HoldButton';
import { MarkdownView } from '../components/MarkdownView';
import type { CoinScreenData } from '../data/types';
import { toneClass } from '../lib/format';
import { Globe, MessagesSquare, Sparkles, Star, X } from 'lucide-preact';
import { Icon } from '../components/Icon';

interface CoinScreenProps {
  mainClass: string;
  data: CoinScreenData;
}

function SourceBadge({ icon }: { icon: 'x' | 'tg' | 'web' }) {
  if (icon === 'x') return <img src="/logos/x.svg" alt="" width={18} height={18} />;
  if (icon === 'tg') return <img src="/logos/telegram.svg" alt="" width={18} height={18} />;
  return <Icon as={Globe} />;
}

export function CoinScreen({ mainClass, data }: CoinScreenProps) {
  const { ticket } = data;

  return (
    <main class={`${mainClass} two tk-two-coin`}>
      <section class="tk-col">
        <div class="tk-coin-head">
          <CoinIcon sym={data.sym} size={52} />
          <div>
            <h1 class="tk-h1 tk-h1-tight">{data.name}</h1>
            <div class="c-mut">{data.sym}USDT, vadeli</div>
          </div>
          <div>
            <div class="tk-coin-px">{data.priceText}</div>
            <div class={toneClass(data.change24hTone)}>
              {data.change24hText} <span class="c-mut">24 saat</span>
            </div>
          </div>
          <button
            type="button"
            class="tk-btn tk-coin-watch-btn"
            aria-pressed={data.watched}
            disabled={!data.canWatch}
            title={data.canWatch ? undefined : data.watchDisabledReason}
            onClick={data.onToggleWatch}
          >
            <Icon as={Star} />
            {data.watched ? 'İzleniyor' : 'İzle'}
          </button>
        </div>

        <div>
          {data.chartAvailable ? (
            <>
              <div
                class="wipe tk-coin-chart"
                role="img"
                aria-label="Son 4 saatin mum grafiği"
              >
                <svg
                  aria-hidden="true"
                  viewBox="0 0 1000 100"
                  preserveAspectRatio="none"
                  class="tk-svg-fill"
                >
                  <path
                    d={data.wickPath}
                    fill="none"
                    class="tk-svg-mut"
                    vector-effect="non-scaling-stroke"
                  />
                  <path
                    d={data.bodyUpPath}
                    class="tk-candle-up"
                    vector-effect="non-scaling-stroke"
                  />
                  <path
                    d={data.bodyDnPath}
                    class="tk-candle-dn"
                    vector-effect="non-scaling-stroke"
                  />
                </svg>
              </div>
              <div class="tk-coin-stats">
                <span>Son 4 saat, 5 dk mum</span>
                <span>
                  1 saat <span class="c-ink">{data.r1Text}</span>
                </span>
                <span>
                  4 saat <span class="c-ink">{data.r4Text}</span>
                </span>
                <span>
                  Hacim <span class="c-ink">{data.volText}</span>
                </span>
                <span>
                  Funding <span class="c-ink">{data.fundText}</span>
                </span>
              </div>
            </>
          ) : (
            <p class="c-mut" style={{ margin: 0 }}>
              {data.chartUnavailableReason ?? 'Coin mum grafiği henüz bağlı değil.'}
            </p>
          )}
        </div>

        <section class="tk-sec-top">
          <div class="tk-sec-head">
            <div>
              <h2 class="tk-h2">Ajanların analizi</h2>
              <div class="c-mut">{data.analysisNote}</div>
            </div>
            <button
              type="button"
              class="tk-btn"
              disabled={!data.analysisAvailable}
              onClick={data.onAnalyse}
            >
              <Icon as={Sparkles} />
              {data.analysisButtonLabel}
            </button>
          </div>
          {data.analysisUnavailableReason ? (
            <p class="c-mut" style={{ margin: 0 }}>
              {data.analysisUnavailableReason}
            </p>
          ) : null}
          {data.analysisMessages.length > 0 ? (
            <div class="tk-auto-grid">
              {data.analysisMessages.map((m) => (
                <article key={m.who} class="pop tk-msg-card">
                  <div class="tk-msg-meta">
                    <span class="fw-600 c-hi">{m.who}</span>
                    <span class="c-mut">{m.kind}</span>
                  </div>
                  <MarkdownView text={m.md} live={m.live} onDone={m.onDone} />
                </article>
              ))}
            </div>
          ) : null}
        </section>

        {data.posts.length > 0 ? (
          <section class="tk-sec-top">
            <h2 class="tk-h2-mb">Bu coin hakkında gönderiler</h2>
            <div>
              {data.posts.map((p) => (
                <button
                  key={p.id}
                  type="button"
                  class="row tk-coin-post"
                  onClick={p.onOpenInSources}
                >
                  <span class="tk-post-icon">
                    <SourceBadge icon={p.sourceIcon} />
                  </span>
                  <span>
                    <span class="c-mut">
                      {p.who}, {p.at}
                    </span>
                    <span style={{ display: 'block' }}>{p.text}</span>
                  </span>
                </button>
              ))}
            </div>
          </section>
        ) : null}
      </section>

      <aside class="tk-col">
        <section>
          <h2 class="tk-h2-mb">İşlem aç</h2>
          <p class="c-mut" style={{ margin: '0 0 14px' }}>
            {ticket.where}
          </p>
          <div class="tk-ticket-form">
            <div>
              <div class="tk-lbl-pb">Yön</div>
              <div class="tk-opt-row">
                {ticket.sides.map((z) => (
                  <button
                    key={z.label}
                    type="button"
                    class="tk-opt-btn"
                    disabled={ticket.disabled}
                    aria-pressed={z.active}
                    onClick={z.onPick}
                  >
                    {z.label}
                  </button>
                ))}
              </div>
            </div>

            <div>
              <div class="tk-lbl-pb">Kaybedersem</div>
              <div class="tk-opt-row">
                {ticket.risks.map((z) => (
                  <button
                    key={z.label}
                    type="button"
                    class="tk-opt-btn"
                    disabled={ticket.disabled}
                    aria-pressed={z.active}
                    onClick={z.onPick}
                  >
                    {z.label}
                  </button>
                ))}
              </div>
            </div>

            <div>
              <div class="tk-lbl-pb">Stop uzaklığı</div>
              <div class="tk-opt-row">
                {ticket.stops.map((z) => (
                  <button
                    key={z.label}
                    type="button"
                    class="tk-opt-btn"
                    disabled={ticket.disabled}
                    aria-pressed={z.active}
                    onClick={z.onPick}
                  >
                    {z.label}
                  </button>
                ))}
              </div>
            </div>

            <div>
              <div class="tk-lbl-pb">Hedef, riskin katı</div>
              <div class="tk-opt-row">
                {ticket.targets.map((z) => (
                  <button
                    key={z.label}
                    type="button"
                    class="tk-opt-btn"
                    disabled={ticket.disabled}
                    aria-pressed={z.active}
                    onClick={z.onPick}
                  >
                    {z.label}
                  </button>
                ))}
              </div>
            </div>

            {ticket.rows.length > 0 ? (
              <dl class="tk-dl">
                {ticket.rows.map((k) => (
                  <div key={k.label} class="tk-dl-row">
                    <dt>{k.label}</dt>
                    <dd class={k.tone ? toneClass(k.tone) : undefined}>{k.value}</dd>
                  </div>
                ))}
              </dl>
            ) : null}

            {ticket.disabled && ticket.disabledReason ? (
              <p role="status" class="c-mut" style={{ margin: 0 }}>
                {ticket.disabledReason}
              </p>
            ) : ticket.guardError ? (
              <p role="status" class="c-dn" style={{ margin: 0 }}>
                {ticket.guardError}
              </p>
            ) : null}

            <HoldButton
              className={`tk-order-hold ${ticket.canHold && !ticket.disabled ? 'c-hi' : 'c-mut'}`}
              fillVariant="sel"
              disabled={ticket.disabled || !ticket.canHold}
              ariaLabel="Emri ver, basılı tut"
              label={ticket.holdLabel}
              onComplete={ticket.onHoldComplete}
            />

            <button
              type="button"
              class="tk-center-link"
              disabled={!ticket.canAskDesk}
              title={ticket.canAskDesk ? undefined : ticket.askDeskDisabledReason}
              onClick={ticket.onAskDesk}
            >
              <Icon as={MessagesSquare} size={16} />
              Önce masaya sor
            </button>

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
          </div>
        </section>

        {data.watched && data.canWatch ? (
          <section class="pop">
            <h2 class="tk-h2-mb">Ne olunca haber vereyim</h2>
            {data.conditions.map((k) => (
              <label key={k.text} class="tk-check-row">
                <input type="checkbox" checked={k.checked} onChange={k.onToggle} />
                {k.text}
              </label>
            ))}
          </section>
        ) : null}
      </aside>
    </main>
  );
}
