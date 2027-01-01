import { render } from 'preact';
import { act } from 'preact/test-utils';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { ModelsController } from '../data/models';
import { ModelPicker } from './ModelPicker';

let host: HTMLDivElement;
afterEach(() => {
  act(() => render(null, host));
  host.remove();
});

describe('model picker', () => {
  it('saves the chosen model with a level that it supports', async () => {
    const save = vi.fn(async () => '');
    const models: ModelsController = {
      phase: 'ready', reason: '', save,
      options: [
        { model: 'a', provider: 'gemini-app', efforts: ['low', 'high'] },
        { model: 'b', provider: 'opencode-go', efforts: ['low', 'medium'] },
      ],
      roles: { trader: { model: 'a', effort: 'high' }, desk: { model: 'a', effort: 'low' } },
    };
    host = document.createElement('div');
    document.body.appendChild(host);
    act(() => render(<ModelPicker models={models} running="a" />, host));
    const button = host.querySelector<HTMLButtonElement>('form button')!;
    expect(button.disabled).toBe(true);
    const select = host.querySelector<HTMLSelectElement>('#model-trader')!;
    act(() => {
      select.value = 'b';
      select.dispatchEvent(new Event('change', { bubbles: true }));
    });
    expect(button.disabled).toBe(false);
    await act(async () => button.click());
    expect(save).toHaveBeenCalledWith('trader', { model: 'b', effort: 'medium' });
    expect(host.textContent).toContain('Kaydedildi');
  });
});
