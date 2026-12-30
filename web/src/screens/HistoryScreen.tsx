// Geçmiş (History) screen: 14-day bidirectional bar strip, episodes table, episode review, and live lessons.

import type { HistoryScreenData } from '../data/types';
import { formatMicroUsdt, microPnlTone, toneClass } from '../lib/format';

interface HistoryScreenProps {
  mainClass: string;
  data: HistoryScreenData;
}

export function HistoryScreen({ mainClass, data }: HistoryScreenProps) {
  const ep = data.selectedEpisode;

  return (
    <main class={`${mainClass} tk-hist`}>
      <section>
        <h1 class="tk-h1 tk-hist-h1">{data.heading}</h1>
        <div class="tk-days-scroll">
          <div
            role="img"
            aria-label="Son 14 günün günlük sonucu"
            class="tk-days-grid"
          >
            {data.days.map((d) => {
              const isPos = d.netMicroUsdt > 4000;
              const isNeg = d.netMicroUsdt < -4000;
              return (
                <div key={d.label} class="tk-day-col">
                  <div class="tk-day-up">
                    <span class="fs-14">
                      {isPos ? formatMicroUsdt(d.netMicroUsdt, 2, true) : ''}
                    </span>
                    <span
                      class="up tk-day-bar-up"
                      style={{ height: d.upPx > 0 ? `${d.upPx.toFixed(1)}px` : '0' }}
                    />
                  </div>
                  <div class="tk-day-zero" />
                  <div class="tk-day-dn">
                    <span
                      class="dw tk-day-bar-dn"
                      style={{ height: d.dnPx > 0 ? `${d.dnPx.toFixed(1)}px` : '0' }}
                    />
                    <span class="fs-14">
                      {isNeg ? formatMicroUsdt(d.netMicroUsdt, 2, true) : ''}
                    </span>
                  </div>
                  <span class="fs-14 c-mut">{d.label}</span>
                </div>
              );
            })}
          </div>
        </div>
      </section>

      <div class="tk-hist-body">
        <section class="tk-hist-table">
          <h2 class="tk-h2-mb">{data.tableTitle}</h2>
          {data.episodesUnavailableReason ? (
            <p class="c-mut" style={{ margin: 0 }}>
              {data.episodesUnavailableReason}
            </p>
          ) : (
            <div style={{ overflowX: 'auto' }}>
              <table>
                <thead>
                  <tr>
                    <th scope="col" style={{ width: '20%' }}>Kapanış</th>
                    <th scope="col" style={{ width: '10%' }}>Yön</th>
                    <th scope="col" style={{ width: '24%' }}>Kurulum</th>
                    <th scope="col" class="n" style={{ width: '14%' }}>Giriş</th>
                    <th scope="col" class="n" style={{ width: '14%' }}>Çıkış</th>
                    <th scope="col" class="n" style={{ width: '10%' }}>Net</th>
                    <th scope="col" class="n" style={{ width: '8%' }}>R</th>
                  </tr>
                </thead>
                <tbody>
                  {data.episodes.map((h) => {
                    const netCls =
                      h.netMicroUsdt === null
                        ? 'c-mut'
                        : toneClass(microPnlTone(h.netMicroUsdt));
                    return (
                      <tr key={h.id} class={h.selected ? 'on' : undefined}>
                        <th scope="row">
                          <button
                            type="button"
                            aria-pressed={h.selected}
                            onClick={h.onSelect}
                            class="c-hi"
                            style={{ minHeight: '24px' }}
                          >
                            {h.at}
                          </button>
                        </th>
                        <td>{h.side}</td>
                        <td>{h.setup}</td>
                        <td class="n">{h.entryText}</td>
                        <td class="n">{h.exitText}</td>
                        <td class={`n ${netCls}`}>
                          {h.netMicroUsdt === null
                            ? 'Açık'
                            : formatMicroUsdt(h.netMicroUsdt, 2, true)}
                        </td>
                        <td class="n">{h.rText}</td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}
        </section>

        <aside class="tk-hist-aside">
          {ep ? (
            <section aria-live="polite">
              <div class="c-mut">{ep.at}</div>
              <h2 class="tk-h2-mb" style={{ marginTop: '2px' }}>
                {ep.side}{' '}
                {ep.netMicroUsdt === null
                  ? 'Açık'
                  : formatMicroUsdt(ep.netMicroUsdt, 2, true)}
              </h2>
              <p class="fs-17" style={{ margin: '0 0 8px' }}>
                {ep.why}
              </p>
              <p class="c-mut" style={{ margin: 0 }}>
                {ep.review}
              </p>
            </section>
          ) : null}

          <section>
            <h2 class="tk-h2-mb">Ne öğrendi</h2>
            {data.lessonsUnavailableReason ? (
              <p class="c-mut" style={{ margin: 0 }}>
                {data.lessonsUnavailableReason}
              </p>
            ) : (
              <>
                <p style={{ margin: '0 0 12px' }}>{data.lessonsIntro}</p>
                {data.lessons.map((l) => (
                  <div key={l.id} class="tk-lesson-item">
                    {l.text}
                    <div class="c-mut">{l.meta}</div>
                  </div>
                ))}
              </>
            )}
          </section>
        </aside>
      </div>
    </main>
  );
}
