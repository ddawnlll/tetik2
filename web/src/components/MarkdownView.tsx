// Safe Markdown renderer for untrusted text. Never emits raw HTML.
// Supports optional word-by-word streaming (55ms/word), disabled under reduced motion.

import { useEffect, useMemo, useRef, useState } from 'preact/hooks';
import {
  DEFAULT_LEVELS,
  markdownBlockWeight,
  markdownTotalWeight,
  parseMarkdown,
  type LevelLookup,
  type MdSpan,
} from '../lib/markdown';

interface MarkdownViewProps {
  text: string;
  live?: boolean;
  onDone?: () => void;
  levels?: LevelLookup;
}

function renderSpans(spans: readonly MdSpan[]) {
  return spans.map((s, idx) => (
    <span key={idx} class={s.cls || undefined} title={s.title}>
      {s.text}
    </span>
  ));
}

export function MarkdownView({
  text,
  live = false,
  onDone,
  levels = DEFAULT_LEVELS,
}: MarkdownViewProps) {
  const blocks = useMemo(() => parseMarkdown(text, levels), [text, levels]);
  const total = useMemo(() => markdownTotalWeight(blocks), [blocks]);
  const [count, setCount] = useState(live ? 0 : total);
  const doneRef = useRef(onDone);
  doneRef.current = onDone;

  useEffect(() => {
    const reduced =
      typeof window !== 'undefined' &&
      typeof window.matchMedia === 'function' &&
      window.matchMedia('(prefers-reduced-motion: reduce)').matches;

    if (!live || reduced) {
      setCount(total);
      if (live && reduced) {
        doneRef.current?.();
      }
      return;
    }

    setCount(0);
    let current = 0;
    let notified = false;
    const id = window.setInterval(() => {
      current += 1;
      setCount(current);
      if (current >= total) {
        window.clearInterval(id);
        if (!notified) {
          notified = true;
          doneRef.current?.();
        }
      }
    }, 55);

    return () => window.clearInterval(id);
  }, [text, live, total]);

  const reduced =
    typeof window !== 'undefined' &&
    typeof window.matchMedia === 'function' &&
    window.matchMedia('(prefers-reduced-motion: reduce)').matches;
  const streaming = live && !reduced;

  let left = streaming ? count : Number.MAX_SAFE_INTEGER;
  const visible: Array<{
    kind: 'h' | 'p' | 'li' | 'code' | 'table';
    cls?: string;
    mark?: string;
    markCls?: string;
    spans?: MdSpan[];
    code?: string;
    rows?: MdSpan[][][];
  }> = [];

  for (const b of blocks) {
    if (left <= 0) break;
    const w = markdownBlockWeight(b);
    if (b.kind === 'code') {
      visible.push({
        kind: 'code',
        code: b.lines.slice(0, Math.ceil(left / 3)).join('\n'),
      });
    } else if (b.kind === 'table') {
      visible.push({
        kind: 'table',
        rows: b.rows.slice(0, Math.ceil(left / 3)),
      });
    } else if (b.kind === 'h') {
      visible.push({ kind: 'h', spans: b.spans.slice(0, left) });
    } else if (b.kind === 'p') {
      visible.push({ kind: 'p', cls: b.cls, spans: b.spans.slice(0, left) });
    } else {
      visible.push({
        kind: 'li',
        mark: b.mark,
        markCls: b.markCls,
        spans: b.spans.slice(0, left),
      });
    }
    left -= w;
  }

  const last = visible[visible.length - 1];
  if (streaming && left <= 0 && last && last.spans && last.spans.length > 0) {
    last.spans = [...last.spans, { cls: 'cur', text: '' }];
  }

  return (
    <div class="md">
      {visible.map((b, idx) => {
        if (b.kind === 'h') {
          return <h3 key={idx}>{renderSpans(b.spans ?? [])}</h3>;
        }
        if (b.kind === 'p') {
          return (
            <p key={idx} class={b.cls || undefined}>
              {renderSpans(b.spans ?? [])}
            </p>
          );
        }
        if (b.kind === 'li') {
          return (
            <div key={idx} class="li">
              <span class={b.markCls}>{b.mark}</span>
              <span>{renderSpans(b.spans ?? [])}</span>
            </div>
          );
        }
        if (b.kind === 'code') {
          return <pre key={idx}>{b.code}</pre>;
        }
        return (
          <table key={idx}>
            <tbody>
              {(b.rows ?? []).map((row, ri) => (
                <tr key={ri} class={ri === 0 ? 'th' : undefined}>
                  {row.map((cell, ci) => (
                    <td key={ci}>{renderSpans(cell)}</td>
                  ))}
                </tr>
              ))}
            </tbody>
          </table>
        );
      })}
    </div>
  );
}
