import { describe, expect, it } from 'vitest';
import { render } from 'preact';
import { parseMarkdown } from './markdown';
import { MarkdownView } from '../components/MarkdownView';

describe('safe markdown parser and renderer', () => {
  it('parses headings, quotes, checklists, tables, code blocks, and level references', () => {
    const blocks = parseMarkdown(
      '## Başlık\n**Kalın** *italik* `kod` [[F1]]\n> İtiraz\n- [x] Geçti\n- [ ] Kaldı\n- [?] Bilinmiyor\n| A | B |\n| 1 | 2 |\n```\nsatir\n```',
    );
    expect(blocks.map((b) => b.kind)).toEqual(['h', 'p', 'p', 'li', 'li', 'li', 'table', 'code']);
    const p = blocks[1];
    expect(p?.kind).toBe('p');
    if (p?.kind === 'p') {
      expect(p.spans.some((s) => s.cls === 'l' && s.text === '68.412')).toBe(true);
    }
  });

  it('never interprets HTML or scripts inside untrusted text', () => {
    const container = document.createElement('div');
    const malicious = '<script>window.__xss = 1</script><img src=x onerror="window.__xss=2"> **dikkat**';
    render(<MarkdownView text={malicious} />, container);

    expect(container.querySelector('script')).toBeNull();
    expect(container.querySelector('img')).toBeNull();
    expect(container.textContent).toContain('<script>window.__xss = 1</script>');
    expect(container.textContent).toContain('<img src=x onerror="window.__xss=2">');
  });
});
