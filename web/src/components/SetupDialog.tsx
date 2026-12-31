// Setup window: model provider keys and Binance demo keys. Typed values leave the page only in the
// save request and are cleared after saving, switching or closing.

import type { JSX } from 'preact';
import { useEffect, useRef, useState } from 'preact/hooks';
import {
  Bot,
  CircleCheck,
  CircleDashed,
  Eye,
  EyeOff,
  Save,
  ShieldCheck,
  TriangleAlert,
  X,
} from 'lucide-preact';
import {
  BINANCE_DEMO,
  MODEL_PROVIDERS,
  type CredentialId,
  type CredentialInfo,
  type SetupController,
} from '../data/setup';
import { HoldButton } from './HoldButton';
import { Icon } from './Icon';

interface SetupDialogProps {
  open: boolean;
  setup: SetupController;
  onClose: () => void;
}

export function SetupDialog({ open, setup, onClose }: SetupDialogProps) {
  const [step, setStep] = useState<'model' | 'binance'>('model');
  const [provider, setProvider] = useState<CredentialId>('opencode-go');
  const [key, setKey] = useState('');
  const [secret, setSecret] = useState('');
  const [reveal, setReveal] = useState(false);
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState<{ ok: boolean; text: string } | null>(null);
  const boxRef = useRef<HTMLDivElement | null>(null);

  const reset = () => {
    setKey('');
    setSecret('');
    setReveal(false);
    setMessage(null);
  };

  useEffect(() => {
    reset();
    if (!open) return;
    const before = document.activeElement as HTMLElement | null;
    setStep('model');
    boxRef.current?.focus();
    return () => before?.focus();
  }, [open]);

  if (!open) return null;

  const info: CredentialInfo =
    step === 'binance'
      ? BINANCE_DEMO
      : (MODEL_PROVIDERS.find((p) => p.id === provider) ?? MODEL_PROVIDERS[0]!);
  const status = setup.items.find((c) => c.id === info.id);
  const canSave = !busy && key.trim() !== '' && (!info.needsSecret || secret.trim() !== '');

  const run = async (action: () => ReturnType<SetupController['save']>, done: string) => {
    // The used button gets disabled; keep focus inside so Escape and Tab still work.
    boxRef.current?.focus();
    setBusy(true);
    setMessage(null);
    const res = await action();
    setBusy(false);
    if (res.ok) {
      reset();
      setMessage({ ok: true, text: done });
    } else {
      setMessage({ ok: false, text: res.error });
    }
  };

  const handleSubmit = (e: JSX.TargetedEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (!canSave) return;
    void run(
      () => setup.save(info.id, key.trim(), info.needsSecret ? secret.trim() : ''),
      'Kaydedildi. Çalışan süreç yeni anahtarı yeniden başlatılınca okur.',
    );
  };

  // Global shortcuts (1-6, t, /) must not fire behind the window, and Tab stays inside it.
  const handleKeyDown = (e: JSX.TargetedKeyboardEvent<HTMLDivElement>) => {
    e.stopPropagation();
    if (e.key === 'Escape') {
      onClose();
      return;
    }
    if (e.key !== 'Tab' || !boxRef.current) return;
    const nodes = boxRef.current.querySelectorAll<HTMLElement>(
      'button:not(:disabled), input:not(:disabled)',
    );
    const first = nodes[0];
    const last = nodes[nodes.length - 1];
    const active = document.activeElement;
    if (e.shiftKey && (active === first || active === boxRef.current)) {
      e.preventDefault();
      last?.focus();
    } else if (!e.shiftKey && active === last) {
      e.preventDefault();
      first?.focus();
    }
  };

  const field = (id: string, label: string, value: string, onValue: (v: string) => void) => (
    <div>
      <label htmlFor={id} class="c-mut">
        {label}
      </label>
      <input
        id={id}
        type={reveal ? 'text' : 'password'}
        autocomplete="off"
        autocapitalize="off"
        spellcheck={false}
        class="tk-ask-input"
        value={value}
        disabled={busy}
        onInput={(e) => onValue(e.currentTarget.value)}
      />
    </div>
  );

  return (
    <div class="tk-dialog-root" onKeyDown={handleKeyDown}>
      <button
        type="button"
        aria-label="Kurulumu kapat"
        tabIndex={-1}
        class="tk-dialog-backdrop"
        onClick={onClose}
      />
      <div
        ref={boxRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby="tk-setup-title"
        tabIndex={-1}
        class="pop tk-dialog-box tk-setup"
      >
        <div class="tk-sec-head">
          <h2 id="tk-setup-title" class="tk-h2">
            Kurulum
          </h2>
          <button type="button" class="tk-icon-btn" aria-label="Kapat" onClick={onClose}>
            <Icon as={X} />
          </button>
        </div>

        {setup.phase !== 'ready' ? (
          <p class="c-mut" role="status" style={{ margin: 0 }}>
            {setup.phase === 'loading' ? 'Denetleniyor' : setup.reason}
          </p>
        ) : (
          <>
            <div class="tk-opt-row">
              {(
                [
                  ['model', 'Model sağlayıcı', Bot],
                  ['binance', 'Binance demo', ShieldCheck],
                ] as const
              ).map(([id, label, glyph]) => (
                <button
                  key={id}
                  type="button"
                  class="tk-opt-btn"
                  aria-pressed={step === id}
                  disabled={busy}
                  onClick={() => {
                    reset();
                    setStep(id);
                  }}
                >
                  <Icon as={glyph} size={16} />
                  {label}
                </button>
              ))}
            </div>

            <form class="tk-setup-form" onSubmit={handleSubmit}>
              {step === 'model' ? (
                <div>
                  <div class="tk-lbl-pb">Sağlayıcı</div>
                  <div class="tk-opt-row">
                    {MODEL_PROVIDERS.map((p) => (
                      <button
                        key={p.id}
                        type="button"
                        class="tk-opt-btn"
                        aria-pressed={provider === p.id}
                        disabled={busy}
                        onClick={() => {
                          reset();
                          setProvider(p.id);
                        }}
                      >
                        {p.name}
                      </button>
                    ))}
                  </div>
                </div>
              ) : null}

              <p style={{ margin: 0 }}>{info.about}</p>

              <div class={`tk-setup-state ${status?.configured ? 'c-up' : 'c-mut'}`}>
                <Icon as={status?.configured ? CircleCheck : CircleDashed} />
                {status?.configured
                  ? `Kayıtlı${status.hint ? `, sonu ${status.hint}` : ''}`
                  : 'Henüz girilmedi'}
              </div>

              {field(
                'tk-setup-key',
                status?.configured ? 'Yeni API anahtarı' : 'API anahtarı',
                key,
                setKey,
              )}
              {info.needsSecret ? field('tk-setup-secret', 'API secret', secret, setSecret) : null}

              {message ? (
                <p
                  role={message.ok ? 'status' : 'alert'}
                  class={`tk-setup-state ${message.ok ? 'c-up' : 'c-dn'}`}
                >
                  <Icon as={message.ok ? CircleCheck : TriangleAlert} />
                  {message.text}
                </p>
              ) : null}

              <div class="tk-btn-group">
                <button type="submit" class="tk-btn" disabled={!canSave}>
                  <Icon as={Save} />
                  {busy ? 'Kaydediliyor' : 'Kaydet'}
                </button>
                <button
                  type="button"
                  class="tk-btn-plain"
                  aria-pressed={reveal}
                  onClick={() => setReveal((v) => !v)}
                >
                  <Icon as={reveal ? EyeOff : Eye} />
                  {reveal ? 'Gizle' : 'Göster'}
                </button>
              </div>

              {status?.configured ? (
                <HoldButton
                  className="tk-del-hold"
                  ariaLabel={`${info.name} anahtarını sil, basılı tut`}
                  label="Anahtarı sil, basılı tut"
                  disabled={busy}
                  onComplete={() =>
                    void run(
                      () => setup.remove(info.id),
                      'Silindi. Çalışan süreç yeniden başlatılana kadar eski anahtarı kullanır.',
                    )
                  }
                />
              ) : null}
            </form>

            <p class="c-mut fs-14" style={{ margin: 0 }}>
              Anahtarlar yalnızca sunucuda, sahibine özel dosyalarda durur ve geri gösterilmez.
            </p>
          </>
        )}
      </div>
    </div>
  );
}
