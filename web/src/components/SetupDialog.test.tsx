import { render } from 'preact';
import { act } from 'preact/test-utils';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { describeOutcome, type SetupController } from '../data/setup';
import { SetupDialog } from './SetupDialog';

const KEY = 'test-key-000000000000000000';
const SECRET = 'test-secret-000000000000000';

let host: HTMLDivElement;

function controller(over: Partial<SetupController> = {}): SetupController {
  return {
    phase: 'ready',
    reason: '',
    items: [{ id: 'opencode-go', configured: true, hint: 'WXYZ', updated_ms: 1 }],
    save: vi.fn(async () => ({ ok: true }) as const),
    remove: vi.fn(async () => ({ ok: true }) as const),
    ...over,
  };
}

function mount(setup: SetupController, onClose = () => {}) {
  host = document.createElement('div');
  document.body.appendChild(host);
  act(() => render(<SetupDialog open setup={setup} onClose={onClose} />, host));
}

function type(id: string, value: string) {
  const input = host.querySelector<HTMLInputElement>(`#${id}`)!;
  act(() => {
    input.value = value;
    input.dispatchEvent(new Event('input', { bubbles: true }));
  });
}

function click(label: string) {
  const btn = [...host.querySelectorAll('button')].find((b) => b.textContent?.trim() === label)!;
  act(() => btn.click());
}

async function submit() {
  await act(async () => {
    host.querySelector('form')!.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
  });
}

afterEach(() => {
  act(() => render(null, host));
  host.remove();
});

describe('SetupDialog', () => {
  it('shows only the hint and saves then clears a masked model key', async () => {
    const setup = controller();
    mount(setup);
    expect(host.textContent).toContain('sonu WXYZ');
    expect(host.querySelector<HTMLInputElement>('#tk-setup-key')!.type).toBe('password');
    type('tk-setup-key', `  ${KEY} `);
    host.querySelector<HTMLInputElement>('#tk-setup-key')!.focus();
    await submit();
    expect(setup.save).toHaveBeenCalledWith('opencode-go', KEY, '');
    expect(host.querySelector<HTMLInputElement>('#tk-setup-key')!.value).toBe('');
    expect(host.textContent).toContain('Kaydedildi');
    expect(document.activeElement).toBe(host.querySelector('[role="dialog"]'));
  });

  it('requires both Binance demo parts', async () => {
    const setup = controller();
    mount(setup);
    click('Binance demo');
    type('tk-setup-key', KEY);
    await submit();
    expect(setup.save).not.toHaveBeenCalled();
    type('tk-setup-secret', SECRET);
    await submit();
    expect(setup.save).toHaveBeenCalledWith('binance-demo', KEY, SECRET);
  });

  it('drops a typed key when the provider changes', () => {
    mount(controller());
    type('tk-setup-key', KEY);
    click('DeepSeek');
    expect(host.querySelector<HTMLInputElement>('#tk-setup-key')!.value).toBe('');
  });

  it('keeps the typed value and shows the server reason when saving fails', async () => {
    mount(controller({ save: async () => ({ ok: false, error: 'Anahtar biçimi geçersiz.' }) }));
    type('tk-setup-key', KEY);
    await submit();
    expect(host.querySelector('[role="alert"]')!.textContent).toContain('Anahtar biçimi geçersiz.');
    expect(host.querySelector<HTMLInputElement>('#tk-setup-key')!.value).toBe(KEY);
  });

  it('offers no input when the server has no key store', () => {
    mount(controller({ phase: 'unavailable', reason: describeOutcome({ kind: 'not_found' }) }));
    expect(host.querySelector('input')).toBeNull();
    expect(host.textContent).toContain('--secrets-dir');
  });

  it('closes on Escape and keeps shortcuts from reaching the page', () => {
    const onClose = vi.fn();
    const onWindow = vi.fn();
    window.addEventListener('keydown', onWindow);
    mount(controller(), onClose);
    const box = host.querySelector('[role="dialog"]')!;
    act(() => {
      box.dispatchEvent(new KeyboardEvent('keydown', { key: '2', bubbles: true }));
      box.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
    });
    window.removeEventListener('keydown', onWindow);
    expect(onWindow).not.toHaveBeenCalled();
    expect(onClose).toHaveBeenCalledTimes(1);
  });
});
