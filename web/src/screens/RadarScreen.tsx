// Radar screen: candidates table, watchlist tab, selected candidate mini candlestick chart & 5-axis scores.

import { CoinIcon } from '../components/CoinIcon';
import type { RadarScreenData } from '../data/types';
import { ArrowRight, Radar, Star, StarOff } from 'lucide-preact';
import { Icon } from '../components/Icon';

interface RadarScreenProps {
  mainClass: string;
  data: RadarScreenData;
}

export function RadarScreen({ mainClass, data }: RadarScreenProps) {
  const sel = data.selected;

  return (
    <main class={`${mainClass} tk-radar`}>
      <section class="tk-radar-main">
        <div class="tk-subtabs tk-subtabs-mb">
          <button
            type="button"
            class="nav tk-subtab-btn"
            aria-pressed={data.tab === 'candidates'}
            aria-current={data.tab === 'candidates' ? 'true' : undefined}
            onClick={() => data.onTabChange('candidates')}
          >
            <Icon as={Radar} size={16} />
            Adaylar
          </button>
          <button
            type="button"
            class="nav tk-subtab-btn"
            aria-pressed={data.tab === 'watchlist'}
            aria-current={data.tab === 'watchlist' ? 'true' : undefined}
            onClick={() => data.onTabChange('watchlist')}
          >
            <Icon as={Star} size={16} />
            İzlediklerin
          </button>
        </div>

        <h1 class="tk-h1">{data.title}</h1>
        <p class="tk-radar-sub">{data.subtitle}</p>

        {data.tab === 'candidates' ? (
          <>
            <div class="rt" style={{ overflowX: 'auto' }}>
              <table>
                <thead>
                  <tr>
                    <th scope="col" style={{ width: '20%' }}>Sembol</th>
                    <th scope="col" style={{ width: '12%' }}>Yön</th>
                    <th scope="col" style={{ width: '22%' }}>Evre</th>
                    <th scope="col" class="n" style={{ width: '13%' }}>1 saat</th>
                    <th scope="col" class="n" style={{ width: '13%' }}>4 saat</th>
                    <th scope="col" class="n" style={{ width: '9%' }}>Puan</th>
                    <th scope="col" style={{ width: '11%', paddingLeft: '16px' }}>Durum</th>
                  </tr>
                </thead>
                <tbody>
                  {data.candidates.map((c) => (
                    <tr key={c.sym} class={c.selected ? 'on' : undefined}>
                      <th scope="row">
                        <button
                          type="button"
                          class="tk-sym-btn"
                          aria-pressed={c.selected}
                          onClick={c.onSelect}
                        >
                          <CoinIcon sym={c.sym} size={24} />
                          {c.sym}
                        </button>
                      </th>
                      <td>{c.side}</td>
                      <td>{c.phase}</td>
                      <td class="n">{c.r1Text}</td>
                      <td class="n">{c.r4Text}</td>
                      <td class="n fw-600">{c.total}</td>
                      <td
                        class={c.ready ? 'c-hi' : 'c-mut'}
                        style={{ paddingLeft: '16px' }}
                      >
                        {c.stateLabel}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            {data.unavailableReason ? (
              <p class="tk-radar-note">{data.unavailableReason}</p>
            ) : (
              <p class="tk-radar-note">
                68 ve üstü hazır, 45 ve üstü izlenir. Puan kazanma olasılığı değildir.
              </p>
            )}
          </>
        ) : (
          <>
            <div class="wt" style={{ overflowX: 'auto' }}>
              <table>
                <thead>
                  <tr>
                    <th scope="col" style={{ width: '20%' }}>Sembol</th>
                    <th scope="col" class="n" style={{ width: '16%' }}>Fiyat</th>
                    <th scope="col" class="n" style={{ width: '12%' }}>1 saat</th>
                    <th scope="col" class="n" style={{ width: '12%' }}>24 saat</th>
                    <th scope="col" style={{ width: '28%', paddingLeft: '16px' }}>Haber ver</th>
                    <th scope="col" style={{ width: '12%' }}>
                      <br />
                    </th>
                  </tr>
                </thead>
                <tbody>
                  {data.watchlist.map((c) => (
                    <tr key={c.sym}>
                      <th scope="row">
                        <button type="button" class="tk-sym-btn" onClick={c.onOpen}>
                          <CoinIcon sym={c.sym} size={24} />
                          {c.sym}
                        </button>
                      </th>
                      <td class="n">{c.priceText}</td>
                      <td class="n">{c.r1Text}</td>
                      <td class="n">{c.r24Text}</td>
                      <td style={{ paddingLeft: '16px', whiteSpace: 'normal' }}>
                        {c.conditionText}
                      </td>
                      <td>
                        <button
                          type="button"
                          class="tk-link-btn-sm"
                          onClick={c.onRemove}
                        >
                          <Icon as={StarOff} size={16} />
                          Bırak
                        </button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            {data.watchlistUnavailableReason ? (
              <p class="tk-radar-note">{data.watchlistUnavailableReason}</p>
            ) : null}
          </>
        )}
      </section>

      <section aria-live="polite" class="tk-radar-aside">
        {sel ? (
          <>
            <div class="tk-radar-aside-head">
              <h2>
                <CoinIcon sym={sel.sym} size={32} />
                {sel.sym} {sel.side}
              </h2>
              <span class="c-mut">{sel.kind}</span>
            </div>

            <div class="wipe tk-mini-chart">
              <svg
                aria-hidden="true"
                viewBox="0 0 1000 100"
                preserveAspectRatio="none"
                class="tk-svg-fill"
              >
                <path
                  d={sel.wickPath}
                  fill="none"
                  class="tk-svg-mut"
                  vector-effect="non-scaling-stroke"
                />
                <path
                  d={sel.bodyUpPath}
                  class="tk-candle-up"
                  vector-effect="non-scaling-stroke"
                />
                <path
                  d={sel.bodyDnPath}
                  class="tk-candle-dn"
                  vector-effect="non-scaling-stroke"
                />
              </svg>
            </div>

            <p class="fs-17" style={{ margin: 0 }}>
              {sel.why}
            </p>

            <div class="tk-axes">
              {sel.axes.map((a) => (
                <div key={a.name} class="tk-axis-row">
                  <span class="c-mut">{a.name}</span>
                  <span aria-hidden="true" class="tk-axis-track">
                    <span
                      class="grow tk-axis-fill"
                      style={{
                        width: `${a.value}%`,
                        background: a.danger ? 'var(--dn)' : 'var(--ink)',
                      }}
                    />
                  </span>
                  <span class="n">{a.value}</span>
                </div>
              ))}
            </div>

            <div>
              <div class="c-mut">Fikrimi ne değiştirir</div>
              <div>{sel.flip}</div>
            </div>

            <div class="tk-btn-group">
              <button type="button" class="tk-btn" onClick={sel.onOpen}>
                <Icon as={ArrowRight} />
                Coini aç
              </button>
              <button
                type="button"
                class="tk-btn"
                aria-pressed={sel.watched}
                disabled={sel.canWatch === false}
                onClick={sel.onToggleWatch}
              >
                <Icon as={Star} />
                {sel.watched ? 'İzleniyor' : 'İzle'}
              </button>
            </div>
          </>
        ) : (
          <>
            <h2 class="tk-h2">Aday detayı</h2>
            <p class="c-mut" style={{ margin: 0 }}>
              {data.unavailableReason ?? 'Seçili radar adayı yok.'}
            </p>
            <div class="tk-btn-group">
              <button type="button" class="tk-btn" disabled>
                <Icon as={ArrowRight} />
                Coini aç
              </button>
              <button type="button" class="tk-btn" disabled>
                <Icon as={Star} />
                İzle
              </button>
            </div>
          </>
        )}
      </section>
    </main>
  );
}
