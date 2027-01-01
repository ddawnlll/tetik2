// Masa (Desk) screen: 3-column sticky layout with 7-agent opinions track, decision sessions, streaming rounds/tools/evidence, guard checks, and telemetry.

import { useEffect, useRef } from 'preact/hooks';
import type { JSX } from 'preact';
import { MarkdownView } from '../components/MarkdownView';
import { ActivityList, Pulse } from '../components/Activity';
import type { DeskScreenData } from '../data/types';
import { RotateCcw, Send } from 'lucide-preact';
import { Icon } from '../components/Icon';

interface DeskScreenProps {
  mainClass: string;
  data: DeskScreenData;
}

function probToPct(p: number): number {
  return Math.max(0, Math.min(100, (p - 20) * 2));
}

export function DeskScreen({ mainClass, data }: DeskScreenProps) {
  const threadRef = useRef<HTMLElement | null>(null);
  const isStreaming = data.rounds.some((r) => r.messages.some((m) => m.live || m.tool?.running));

  useEffect(() => {
    if (!isStreaming) return;
    const reduced =
      typeof window !== 'undefined' &&
      typeof window.matchMedia === 'function' &&
      window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    const id = window.setInterval(() => {
      const doc = document.scrollingElement;
      const el = threadRef.current;
      if (!doc || !el) return;
      const gap = el.getBoundingClientRect().bottom - doc.clientHeight;
      if (gap < 4 || gap > 900) return;
      window.scrollTo({ top: doc.scrollTop + gap, behavior: reduced ? 'auto' : 'smooth' });
    }, 450);
    return () => window.clearInterval(id);
  }, [isStreaming]);

  const handleAskSubmit = (e: JSX.TargetedEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (!data.askAvailable) return;
    data.onAskSubmit();
  };

  return (
    <main class={`${mainClass} desk tk-desk`}>
      <aside class="stick tk-stick">
        <section>
          <h2 class="tk-h2-sm-mb">Görüşler</h2>
          <p class="c-mut fs-14" style={{ margin: '0 0 14px' }}>
            {data.scaleNote}
          </p>
          {data.agents.map((g) => {
            const leftPct = probToPct(g.prob ?? 30);
            const hasShift = g.prob !== null && g.prevProb !== null;
            const shiftLeft = hasShift ? probToPct(Math.min(g.prob!, g.prevProb!)) : 0;
            const shiftWidth = hasShift ? Math.abs(g.prob! - g.prevProb!) * 2 : 0;
            const rowColor = g.highlighted ? 'c-hi' : g.idle ? 'c-mut' : 'c-ink';

            return (
              <button
                key={g.name}
                type="button"
                class={`tk-agent-btn ${rowColor}`}
                aria-pressed={g.selected}
                aria-label={g.ariaLabel}
                onClick={g.onPick}
              >
                <span class="tk-agent-stem">
                  <i
                    class="grow tk-wake-bar"
                    style={{
                      height: g.stemHeight,
                      background: g.highlighted ? 'var(--hi)' : 'var(--ctl)',
                    }}
                  />
                </span>
                <span class={g.highlighted ? 'fw-600' : undefined}>{g.name}</span>
                <span class="tk-agent-track">
                  <span class="tk-agent-axis" />
                  <span
                    class="tk-agent-be"
                    style={{ background: data.showBreakeven ? 'var(--ctl)' : 'transparent' }}
                  />
                  {hasShift ? (
                    <span
                      class="tk-agent-shift"
                      style={{ left: `${shiftLeft}%`, width: `${shiftWidth}%` }}
                    />
                  ) : null}
                  <span
                    class="dot tk-agent-dot"
                    style={{ left: `${leftPct}%`, opacity: g.prob !== null ? 1 : 0 }}
                  />
                  {g.sayText ? <span class="tk-agent-say">{g.sayText}</span> : null}
                </span>
                <span class="n">{g.prob !== null ? `%${g.prob}` : ''}</span>
              </button>
            );
          })}
        </section>

        <section>
          <h2 class="tk-h2-mb">Kararlar</h2>
          {data.sessions.length === 0 ? (
            <p class="c-mut fs-14" style={{ margin: 0 }}>
              Kayıtlı masa kararı yok.
            </p>
          ) : (
            data.sessions.map((q) => (
              <button
                key={q.id}
                type="button"
                class={`tk-sess-btn ${q.selected ? 'c-hi fw-600' : 'c-mut'}`}
                aria-pressed={q.selected}
                onClick={q.onPick}
              >
                <span>{q.at}</span>
                <span>{q.act}</span>
              </button>
            ))
          )}
        </section>
      </aside>

      <section ref={threadRef} class="tk-thread">
        {data.pulse && data.activity ? (
          <section>
            <h1 class="tk-h1">Canlı akış</h1>
            <Pulse pulse={data.pulse} />
            <ActivityList rows={data.activity} />
          </section>
        ) : null}

        <div class="tk-thread-head">
          <div>
            <div class="c-mut">{data.when}</div>
            {data.activity ? (
              <h2 class="tk-h1" style={{ marginTop: '2px' }}>
                Masa: {data.title}
              </h2>
            ) : (
              <h1 class="tk-h1" style={{ marginTop: '2px' }}>
                {data.title}
              </h1>
            )}
          </div>
          {data.canReplay ? (
            <button type="button" class="tk-btn" onClick={data.onReplay}>
              <Icon as={RotateCcw} />
              {data.replayLabel}
            </button>
          ) : null}
        </div>

        {data.emptyReason ? (
          <p class="c-mut" style={{ margin: 0 }}>
            {data.emptyReason}
          </p>
        ) : null}

        {data.rounds.map((u) => (
          <section key={u.id} class="pop tk-round">
            <div class="tk-round-head">
              <h2>{u.title}</h2>
              {u.desc ? <span class="c-mut">{u.desc}</span> : null}
            </div>
            <div
              class={`tk-round-grid ${u.multiCol ? 'tk-round-grid-multi' : 'tk-round-grid-1'}`}
            >
              {u.messages.map((m) => (
                <article key={m.id} class="pop tk-msg-card">
                  <div class="tk-msg-meta">
                    <span class="fw-600 c-hi">{m.who}</span>
                    <span class="c-mut">{m.kind}</span>
                    {m.view ? <span class="tk-msg-view">{m.view}</span> : null}
                  </div>

                  {m.md ? (
                    <MarkdownView
                      text={m.md}
                      live={m.live}
                      onDone={m.onDone}
                      levels={data.levels}
                    />
                  ) : null}

                  {m.tool ? (
                    <>
                      <details>
                        <summary class="tk-tool-sum">
                          {m.tool.name} <span class="c-ink">{m.tool.status}</span>
                        </summary>
                        <pre>{m.tool.args}</pre>
                        <pre>{m.tool.result}</pre>
                      </details>
                      <span
                        aria-hidden="true"
                        class={`tk-tool-bar${m.tool.running ? ' run' : ''}`}
                      />
                    </>
                  ) : null}

                  {m.evidence && m.evidence.length > 0 ? (
                    <details class="fs-14">
                      <summary>Dayandığı {m.evidence.length} veri</summary>
                      <div class="tk-ev-list">
                        {m.evidence.map((x, idx) => (
                          <div key={idx}>
                            <code class="tk-ev-code">{x.field}</code>
                            <div>{x.claim}</div>
                          </div>
                        ))}
                      </div>
                    </details>
                  ) : null}
                </article>
              ))}
            </div>
          </section>
        ))}

        <form class="tk-ask-form" onSubmit={handleAskSubmit}>
          <div class="tk-web-field">
            <label htmlFor="tk-desk-msg" class="c-mut">
              {data.askLabel}
            </label>
            <input
              id="tk-desk-msg"
              autocomplete="off"
              class="tk-ask-input"
              disabled={!data.askAvailable}
              placeholder={data.askAvailable ? '' : data.askDisabledReason}
              value={data.draft}
              onInput={(e) => data.onDraftChange(e.currentTarget.value)}
            />
          </div>
          <button type="submit" class="tk-btn" disabled={!data.askAvailable}>
            <Icon as={Send} />
            Sor
          </button>
        </form>
      </section>

      <aside class="stick last tk-stick">
        {data.checks ? (
          <section class="pop">
            <h2 class="tk-h2-sm-mb">Kod denetimi</h2>
            <p class="c-mut fs-14" style={{ margin: '0 0 10px' }}>
              Ajanlar ikna olsa bile bunlar geçmeden emir çıkmaz.
            </p>
            {data.checks.map((k) => (
              <div key={k.name} class="tk-check-item">
                <div class="tk-check-top">
                  <span>{k.name}</span>
                  <span>{k.value}</span>
                </div>
                <div class="c-mut fs-14">{k.limit}</div>
              </div>
            ))}
          </section>
        ) : data.checksUnavailableReason ? (
          <section>
            <h2 class="tk-h2-sm-mb">Kod denetimi</h2>
            <p class="c-mut fs-14" style={{ margin: 0 }}>
              {data.checksUnavailableReason}
            </p>
          </section>
        ) : null}

        <section>
          <h2 class="tk-h2-mb">Bu karar</h2>
          {data.meter.map((k) => (
            <div key={k.name} class="tk-dl-row">
              <span class="c-mut">{k.name}</span>
              <span class="n">{k.value}</span>
            </div>
          ))}
        </section>
      </aside>
    </main>
  );
}
