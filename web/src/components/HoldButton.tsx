// 1.2-second press-and-hold button supporting pointer and keyboard (Space / Enter).

import { useEffect, useRef, useState } from 'preact/hooks';
import type { JSX } from 'preact';
import { triggerHapticConfirm } from '../lib/platform';
import { type LucideIcon } from 'lucide-preact';
import { Icon } from './Icon';

const HOLD_DURATION_MS = 1200;

interface HoldButtonProps {
  className: string;
  fillVariant?: 'hold' | 'sel';
  icon?: LucideIcon;
  ariaLabel: string;
  title?: string;
  disabled?: boolean;
  label: string;
  shortLabel?: string;
  holdingLabel?: string;
  holdingShortLabel?: string;
  onComplete: () => void;
}

export function HoldButton({
  className,
  fillVariant = 'hold',
  icon,
  ariaLabel,
  title,
  disabled = false,
  label,
  shortLabel,
  holdingLabel = 'Bırakma, 1 saniye',
  holdingShortLabel = 'Bırakma',
  onComplete,
}: HoldButtonProps) {
  const [holding, setHolding] = useState(false);
  const timerRef = useRef<number | null>(null);
  const onCompleteRef = useRef(onComplete);
  onCompleteRef.current = onComplete;

  const cancelHold = () => {
    if (timerRef.current !== null) {
      window.clearTimeout(timerRef.current);
      timerRef.current = null;
    }
    setHolding(false);
  };

  useEffect(() => cancelHold, []);

  useEffect(() => {
    if (disabled) cancelHold();
  }, [disabled]);

  const startHold = () => {
    if (disabled || timerRef.current !== null) return;
    setHolding(true);
    timerRef.current = window.setTimeout(() => {
      timerRef.current = null;
      setHolding(false);
      triggerHapticConfirm();
      onCompleteRef.current();
    }, HOLD_DURATION_MS);
  };

  const handleKeyDown = (e: JSX.TargetedKeyboardEvent<HTMLButtonElement>) => {
    if (disabled) return;
    if ((e.key === ' ' || e.key === 'Enter') && !e.repeat) {
      e.preventDefault();
      startHold();
    }
  };

  const fillCls = `fill fill-${fillVariant}${holding ? ' on' : ''}`;

  return (
    <button
      type="button"
      disabled={disabled}
      aria-label={ariaLabel}
      title={title}
      class={className}
      onPointerDown={startHold}
      onPointerUp={cancelHold}
      onPointerLeave={cancelHold}
      onPointerCancel={cancelHold}
      onKeyDown={handleKeyDown}
      onKeyUp={cancelHold}
      onBlur={cancelHold}
    >
      <span class={fillCls} aria-hidden="true" />
      {icon ? (
        <span class="tk-btn-rel">
          <Icon as={icon} />
        </span>
      ) : null}
      {shortLabel ? (
        <>
          <span class="wide tk-btn-rel">{holding ? holdingLabel : label}</span>
          <span class="slim tk-btn-rel">{holding ? holdingShortLabel : shortLabel}</span>
        </>
      ) : (
        <span class="tk-btn-rel">{holding ? holdingLabel : label}</span>
      )}
    </button>
  );
}
