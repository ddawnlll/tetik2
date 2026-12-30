import { describe, expect, it, vi } from 'vitest';
import { render } from 'preact';
import { HoldButton } from './HoldButton';

describe('HoldButton 1.2s press-and-hold', () => {
  it('cancels on early release and fires only after full 1200ms hold (pointer and keyboard)', () => {
    vi.useFakeTimers();
    const onComplete = vi.fn();
    const container = document.createElement('div');
    render(
      <HoldButton
        className="tk-halt-btn"
        ariaLabel="Durdur"
        label="Girişleri durdur"
        onComplete={onComplete}
      />,
      container,
    );

    const btn = container.querySelector('button')!;

    // Early pointer release does NOT trigger
    btn.dispatchEvent(new Event('pointerdown', { bubbles: true }));
    vi.advanceTimersByTime(1100);
    btn.dispatchEvent(new Event('pointerup', { bubbles: true }));
    vi.advanceTimersByTime(500);
    expect(onComplete).not.toHaveBeenCalled();

    // Full 1200ms keyboard hold DOES trigger
    btn.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }));
    vi.advanceTimersByTime(1200);
    expect(onComplete).toHaveBeenCalledTimes(1);

    vi.useRealTimers();
  });

  it('never fires when disabled', () => {
    vi.useFakeTimers();
    const onComplete = vi.fn();
    const container = document.createElement('div');
    render(
      <HoldButton
        className="tk-halt-btn"
        ariaLabel="Durdur"
        label="Girişleri durdur"
        disabled
        onComplete={onComplete}
      />,
      container,
    );
    const btn = container.querySelector('button')!;
    btn.dispatchEvent(new Event('pointerdown', { bubbles: true }));
    vi.advanceTimersByTime(1500);
    expect(onComplete).not.toHaveBeenCalled();
    vi.useRealTimers();
  });
});
