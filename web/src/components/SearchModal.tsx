// '/' keyboard-accessible search dialog for coins and web topics.

import { useEffect, useMemo, useRef, useState } from 'preact/hooks';
import type { JSX } from 'preact';
import type { SearchCoinItem } from '../data/types';
import { toneClass } from '../lib/format';
import { CoinIcon } from './CoinIcon';
import { Globe } from 'lucide-preact';
import { Icon } from './Icon';

interface SearchModalProps {
  open: boolean;
  coins: readonly SearchCoinItem[];
  canWebSearch: boolean;
  webSearchDisabledReason?: string;
  onClose: () => void;
  onWebSearch: (query: string) => void;
}

export function SearchModal({
  open,
  coins,
  canWebSearch,
  webSearchDisabledReason,
  onClose,
  onWebSearch,
}: SearchModalProps) {
  const [query, setQuery] = useState('');
  const [hot, setHot] = useState(0);
  const inputRef = useRef<HTMLInputElement | null>(null);

  useEffect(() => {
    if (open) {
      setQuery('');
      setHot(0);
      window.setTimeout(() => inputRef.current?.focus(), 0);
    }
  }, [open]);

  const trimmed = query.trim();
  const normalized = trimmed.toLocaleLowerCase('tr');

  const hits = useMemo(() => {
    const list = normalized
      ? coins.filter((c) => `${c.sym} ${c.name}`.toLowerCase().includes(normalized))
      : [...coins].sort((a, b) => (b.watched ? 1 : 0) - (a.watched ? 1 : 0));
    return list.slice(0, 7);
  }, [coins, normalized]);

  if (!open) return null;

  const totalCount = hits.length + (trimmed && canWebSearch ? 1 : 0);
  const activeIndex = totalCount > 0 ? Math.min(hot, totalCount - 1) : 0;

  const handleKeyDown = (e: JSX.TargetedKeyboardEvent<HTMLDivElement>) => {
    if (e.key === 'Escape') {
      e.stopPropagation();
      onClose();
      return;
    }
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      e.stopPropagation();
      if (totalCount > 0) {
        setHot((prev) => (prev + (e.key === 'ArrowDown' ? 1 : totalCount - 1)) % totalCount);
      }
      return;
    }
    if (e.key === 'Enter' && (e.target as HTMLElement | null)?.tagName === 'INPUT') {
      e.preventDefault();
      e.stopPropagation();
      const hit = hits[activeIndex];
      if (hit) {
        onClose();
        hit.onOpen();
      } else if (trimmed && canWebSearch) {
        onClose();
        onWebSearch(trimmed);
      }
    }
  };

  return (
    <div role="dialog" aria-label="Arama" class="tk-dialog-root" onKeyDown={handleKeyDown}>
      <button
        type="button"
        aria-label="Aramayı kapat"
        tabIndex={-1}
        class="tk-dialog-backdrop"
        onClick={onClose}
      />
      <div class="pop tk-dialog-box">
        <label htmlFor="tk-search-q" class="sr-only">
          Coin adı, sembol veya konu
        </label>
        <input
          id="tk-search-q"
          ref={inputRef}
          autocomplete="off"
          placeholder="Coin adı, sembol veya konu"
          class="tk-dialog-input"
          value={query}
          onInput={(e) => {
            setQuery(e.currentTarget.value);
            setHot(0);
          }}
        />
        <div class="tk-dialog-list">
          {hits.map((c, idx) => (
            <button
              key={c.sym}
              type="button"
              class="row tk-search-row"
              aria-pressed={idx === activeIndex}
              onClick={() => {
                onClose();
                c.onOpen();
              }}
            >
              <CoinIcon sym={c.sym} size={28} />
              <span>
                <span class="fw-600 c-hi">{c.sym}</span>{' '}
                <span class="c-mut">
                  {c.name}
                  {c.watched ? ', izleniyor' : ''}
                </span>
              </span>
              <span>{c.priceText}</span>
              <span class={`n ${toneClass(c.change24hTone)}`}>{c.change24hText}</span>
            </button>
          ))}
          {trimmed && canWebSearch ? (
            <button
              type="button"
              class="row tk-search-web"
              aria-pressed={activeIndex === hits.length}
              onClick={() => {
                onClose();
                onWebSearch(trimmed);
              }}
            >
              <Icon as={Globe} />
              İnternette ara: <span class="fw-600 c-hi">{trimmed}</span>
            </button>
          ) : null}
          {trimmed && !canWebSearch && webSearchDisabledReason ? (
            <div class="tk-search-note">{webSearchDisabledReason}</div>
          ) : null}
        </div>
      </div>
    </div>
  );
}
