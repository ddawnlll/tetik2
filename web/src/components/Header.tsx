// Sticky top header with Tetik2 mark, animated nav underline, search, account switcher, and 1.2s hold halt button.

import { useEffect, useRef } from 'preact/hooks';
import type { AccountMenuItem, HaltControl, HeaderAccount } from '../data/types';
import { formatMicroUsdt, microPnlTone, toneClass } from '../lib/format';
import { NAV_TABS, type NavScreenId, type ScreenId } from '../lib/router';
import { HoldButton } from './HoldButton';
import { ChevronDown, CirclePause, CirclePlay, History, LayoutDashboard, MessagesSquare, Plus, Radar, Rss, Search, Settings, SlidersHorizontal, type LucideIcon } from 'lucide-preact';
import { Icon } from './Icon';

const NAV_ICONS: Record<NavScreenId, LucideIcon> = {
  bugun: LayoutDashboard,
  radar: Radar,
  kaynak: Rss,
  masa: MessagesSquare,
  gecmis: History,
  ayar: Settings,
};

interface HeaderProps {
  screen: ScreenId;
  menuOpen: boolean;
  onToggleMenu: () => void;
  onNavigate: (screen: NavScreenId) => void;
  onOpenSearch: () => void;
  onAddAccount: () => void;
  onManageAccounts: () => void;
  account: HeaderAccount;
  accounts: readonly AccountMenuItem[];
  halt: HaltControl;
}

export function Header({
  screen,
  menuOpen,
  onToggleMenu,
  onNavigate,
  onOpenSearch,
  onAddAccount,
  onManageAccounts,
  account,
  accounts,
  halt,
}: HeaderProps) {
  const navRef = useRef<HTMLElement | null>(null);
  const barRef = useRef<HTMLSpanElement | null>(null);

  useEffect(() => {
    const syncBar = () => {
      const nav = navRef.current;
      const bar = barRef.current;
      if (!nav || !bar) return;
      const active = nav.querySelector<HTMLButtonElement>('[aria-current="page"]');
      if (!active) return;
      bar.style.left = `${active.offsetLeft}px`;
      bar.style.width = `${active.offsetWidth}px`;
      bar.style.top = `${active.offsetTop + active.offsetHeight - 2}px`;
    };

    syncBar();
    window.addEventListener('resize', syncBar);
    document.fonts?.ready.then(syncBar);
    return () => window.removeEventListener('resize', syncBar);
  }, [screen]);

  const away = screen !== 'bugun';
  const numCls = account.dimmed ? 'c-mut' : 'c-hi';
  const dayCls =
    account.dayMicroUsdt === null
      ? 'c-mut'
      : toneClass(microPnlTone(account.dayMicroUsdt, account.dimmed));
  const kindCls = account.type === 'real' ? 'c-dn' : 'c-mut';

  const haltLabel = halt.halted ? 'Girişleri aç' : 'Girişleri durdur';
  const haltShort = halt.halted ? 'Aç' : 'Durdur';
  const haltAria = halt.available
    ? halt.halted
      ? 'Yeni girişleri aç, basılı tut'
      : 'Yeni girişleri durdur, basılı tut'
    : halt.disabledReason ?? 'Durdurma kapalı';

  return (
    <header class="pad tk-header">
      <div class="tk-brand">
        <svg aria-hidden="true" width="24" height="24" viewBox="0 0 24 24" fill="currentColor">
          <path d="M2 3h20v2.5H2zM10.75 3h2.5v18h-2.5zM2 3h2.5v7H2zM19.5 3H22v7h-2.500z" />
        </svg>
        <span class="wide word">Tetik2</span>
      </div>

      <nav class="menu tk-menu" aria-label="Ekranlar" ref={navRef}>
        {NAV_TABS.map((tab) => {
          const isCurrent = tab.id === screen || (tab.id === 'radar' && screen === 'coin');
          return (
            <button
              key={tab.id}
              type="button"
              class="nav tk-nav-btn"
              aria-current={isCurrent ? 'page' : undefined}
              onClick={() => onNavigate(tab.id)}
            >
              <Icon as={NAV_ICONS[tab.id]} />
              {tab.label}
            </button>
          );
        })}
        <span class="bar tk-nav-bar" aria-hidden="true" ref={barRef} />
      </nav>

      <button
        type="button"
        class="find tk-find-btn"
        aria-label="Coin veya konu ara"
        onClick={onOpenSearch}
      >
        <Icon as={Search} size={16} />
        <span class="wide">Coin ara</span>
        <span class="wide tk-find-slash">/</span>
      </button>

      <div class="tk-header-right">
        <div class="tk-acc-wrap">
          <button
            type="button"
            aria-expanded={menuOpen}
            aria-label="Hesap değiştir"
            class="tk-acc-trigger"
            onClick={onToggleMenu}
          >
            <span>
              <span class="tk-acc-name">{account.name}</span>
              <span class="tk-acc-sub">
                <span class={`${away ? 'wide ' : ''}${kindCls}`}>{account.kindLabel} </span>
                {away && account.equityMicroUsdt !== null ? (
                  <span class={numCls}>
                    {formatMicroUsdt(account.equityMicroUsdt, 2, false)}{' '}
                    {account.dayMicroUsdt !== null ? (
                      <span class={dayCls}>
                        {formatMicroUsdt(account.dayMicroUsdt, 2, true)}
                      </span>
                    ) : null}
                  </span>
                ) : null}
              </span>
            </span>
            <Icon as={ChevronDown} size={16} />
          </button>

          {menuOpen ? (
            <div class="pop menupane tk-menupane">
              {accounts.map((item) => {
                const itemKindCls = item.type === 'real' ? 'c-dn' : 'c-mut';
                const itemDayCls =
                  item.dayMicroUsdt === null
                    ? 'c-mut'
                    : toneClass(microPnlTone(item.dayMicroUsdt));
                return (
                  <button
                    key={item.id}
                    type="button"
                    class="row tk-menu-row"
                    aria-pressed={item.active}
                    onClick={item.onSelect}
                  >
                    <span>
                      <span class={`c-hi ${item.active ? 'fw-600' : ''}`} style={{ display: 'block' }}>
                        {item.name}
                      </span>
                      <span class={`fs-14 ${itemKindCls}`}>{item.kindLabel}</span>
                    </span>
                    <span class="tk-menu-row-bal">
                      <span style={{ display: 'block' }}>
                        {item.waitingKey || item.equityMicroUsdt === null
                          ? ''
                          : formatMicroUsdt(item.equityMicroUsdt, 2, false)}
                      </span>
                      <span class={`fs-14 ${itemDayCls}`}>
                        {item.waitingKey || item.dayMicroUsdt === null
                          ? ''
                          : formatMicroUsdt(item.dayMicroUsdt, 2, true)}
                      </span>
                    </span>
                  </button>
                );
              })}
              <div class="tk-menu-foot">
                <button type="button" class="fw-500" onClick={onAddAccount}>
                  <Icon as={Plus} size={16} />
                  Hesap ekle
                </button>
                <button type="button" onClick={onManageAccounts}>
                  <Icon as={SlidersHorizontal} size={16} />
                  Hesapları yönet
                </button>
              </div>
            </div>
          ) : null}
        </div>

        <HoldButton
          className="haltb tk-halt-btn"
          icon={halt.halted ? CirclePlay : CirclePause}
          fillVariant="hold"
          disabled={!halt.available}
          ariaLabel={haltAria}
          title={halt.available ? undefined : halt.disabledReason}
          label={haltLabel}
          shortLabel={haltShort}
          onComplete={halt.onTrigger}
        />
      </div>
    </header>
  );
}
