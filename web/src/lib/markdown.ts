// Pure-data Markdown parser for untrusted agent/external text.
// Produces structured tokens rendered strictly as text nodes (never raw HTML).

export interface MdSpan {
  cls: '' | 'b' | 'i' | 'c' | 'l' | 'cur';
  text: string;
  title?: string;
}

export type MdBlock =
  | { kind: 'h'; spans: MdSpan[] }
  | { kind: 'p'; cls: '' | 'q'; spans: MdSpan[] }
  | { kind: 'li'; mark: string; markCls: 'li-mark-hi' | 'li-mark-mut' | 'li-mark-dn'; spans: MdSpan[] }
  | { kind: 'code'; lines: string[] }
  | { kind: 'table'; rows: MdSpan[][][] };

export type LevelLookup = Record<string, readonly [price: string, desc: string]>;

export const DEFAULT_LEVELS: LevelLookup = {
  F1: ['68.412', 'Boşluğun ortası'],
  L3: ['67.905', '4 saatlik dip'],
  L1: ['68.300', '1 saatlik dip'],
  H2: ['69.980', 'Karşı likidite'],
  P1: ['69.120', 'Ara direnç'],
  H1: ['68.290', '1 saatlik tepe'],
  F2: ['68.050', 'Boşluğun ortası'],
};

export function parseInline(text: string, levels: LevelLookup = DEFAULT_LEVELS): MdSpan[] {
  const parts = text.split(/(\*\*[^*]+\*\*|\*[^*]+\*|`[^`]+`|\[\[[A-Z]+\d+\]\])/).filter(Boolean);
  const out: MdSpan[] = [];

  for (const token of parts) {
    if (token.startsWith('[[') && token.endsWith(']]')) {
      const id = token.slice(2, -2);
      const entry = levels[id];
      out.push({
        cls: 'l',
        text: entry ? entry[0] : id,
        title: entry ? `${id}, ${entry[1]}` : id,
      });
      continue;
    }

    const cls: '' | 'b' | 'i' | 'c' = token.startsWith('**')
      ? 'b'
      : token.startsWith('`')
        ? 'c'
        : token.startsWith('*') && token.length > 2
          ? 'i'
          : '';
    const inner = cls === 'b' ? token.slice(2, -2) : cls ? token.slice(1, -1) : token;

    if (cls === 'b' && inner.includes('[[')) {
      for (const nested of parseInline(inner, levels)) {
        out.push({ ...nested, cls: nested.cls || 'b' });
      }
      continue;
    }

    if (cls === 'c') {
      out.push({ cls: 'c', text: inner });
      continue;
    }

    const words = inner.match(/\s*\S+\s*/g) ?? [inner];
    for (const w of words) {
      out.push({ cls, text: w });
    }
  }

  return out;
}

export function parseMarkdown(source: string, levels: LevelLookup = DEFAULT_LEVELS): MdBlock[] {
  const blocks: MdBlock[] = [];
  let codeLines: string[] | null = null;

  for (const line of source.split('\n')) {
    if (line.startsWith('```')) {
      if (codeLines !== null) {
        blocks.push({ kind: 'code', lines: codeLines });
        codeLines = null;
      } else {
        codeLines = [];
      }
      continue;
    }

    if (codeLines !== null) {
      codeLines.push(line);
      continue;
    }

    if (!line.trim()) continue;

    if (line.startsWith('|')) {
      const rawCells = line.split('|').slice(1, -1);
      const cells = rawCells.map((cell) => parseInline(cell.trim(), levels));
      const last = blocks[blocks.length - 1];
      if (last && last.kind === 'table') {
        last.rows.push(cells);
      } else {
        blocks.push({ kind: 'table', rows: [cells] });
      }
      continue;
    }

    if (line.startsWith('## ')) {
      blocks.push({ kind: 'h', spans: parseInline(line.slice(3), levels) });
      continue;
    }

    if (line.startsWith('> ')) {
      blocks.push({
        kind: 'p',
        cls: 'q',
        spans: parseInline(`“${line.slice(2)}”`, levels),
      });
      continue;
    }

    const checkMatch = line.match(/^- \[(.)\] (.*)/);
    if (checkMatch) {
      const sym = checkMatch[1];
      const rest = checkMatch[2] ?? '';
      const mark = sym === 'x' ? '✓' : sym === '?' ? '?' : '×';
      const markCls =
        sym === 'x' ? 'li-mark-hi' : sym === '?' ? 'li-mark-mut' : 'li-mark-dn';
      blocks.push({ kind: 'li', mark, markCls, spans: parseInline(rest, levels) });
      continue;
    }

    const listMatch = line.match(/^(-|\d+\.) (.*)/);
    if (listMatch) {
      const marker = listMatch[1] ?? '-';
      const rest = listMatch[2] ?? '';
      blocks.push({
        kind: 'li',
        mark: marker === '-' ? '–' : marker,
        markCls: 'li-mark-mut',
        spans: parseInline(rest, levels),
      });
      continue;
    }

    blocks.push({ kind: 'p', cls: '', spans: parseInline(line, levels) });
  }

  if (codeLines !== null && codeLines.length > 0) {
    blocks.push({ kind: 'code', lines: codeLines });
  }

  return blocks;
}

export function markdownBlockWeight(block: MdBlock): number {
  if (block.kind === 'code') return block.lines.length * 3;
  if (block.kind === 'table') return block.rows.length * 3;
  return block.spans.length;
}

export function markdownTotalWeight(blocks: MdBlock[]): number {
  return blocks.reduce((acc, b) => acc + markdownBlockWeight(b), 0);
}
