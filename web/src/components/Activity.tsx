// Live status line and the list of agent decisions, shared by Bugün and Masa.

import { MarkdownView } from './MarkdownView';
import type { ActivityRow, PulseInfo } from '../data/types';

export function Pulse({ pulse }: { pulse: PulseInfo }) {
  return (
    <div class="tk-pulse">
      <span aria-hidden="true" class={`tk-pulse-dot${pulse.live ? ' live' : ''}`} />
      <span class="c-hi">{pulse.text}</span>
      {pulse.next ? <span class="c-mut">{pulse.next}</span> : null}
    </div>
  );
}

export function ActivityList({ rows }: { rows: readonly ActivityRow[] }) {
  if (rows.length === 0) {
    return <p class="c-mut" style={{ margin: 0 }}>Trader henüz karar yazmadı.</p>;
  }
  const newest = rows.find((r) => r.md)?.id;
  return (
    <div class="tk-act">
      {rows.map((r) => {
        const head = (
          <>
            <span class="tk-act-meta c-mut">
              {[r.when, r.who, r.why].filter(Boolean).join(' · ')}
            </span>
            <span class={r.problem ? 'tk-act-title c-dn' : 'tk-act-title c-hi'}>{r.title}</span>
          </>
        );
        if (!r.md) {
          return (
            <div key={r.id} class="tk-act-row">
              {head}
            </div>
          );
        }
        return (
          <details key={r.id} class="tk-act-row" open={r.id === newest}>
            <summary>{head}</summary>
            <MarkdownView text={r.md} />
            {r.actions.length > 0 ? (
              <p class="c-mut fs-14">Kullandığı araçlar: {r.actions.join(', ')}</p>
            ) : null}
          </details>
        );
      })}
    </div>
  );
}
