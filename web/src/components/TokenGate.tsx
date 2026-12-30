// Live-mode token entry gate. Stores the Kasa Bearer token in sessionStorage only.
// Never asks for, accepts, or stores Binance API keys.

import { useState } from 'preact/hooks';
import type { JSX } from 'preact';

interface TokenGateProps {
  error?: string;
  checking?: boolean;
  onSubmit: (token: string) => void;
}

export function TokenGate({ error, checking = false, onSubmit }: TokenGateProps) {
  const [token, setToken] = useState('');

  const handleSubmit = (e: JSX.TargetedEvent<HTMLFormElement>) => {
    e.preventDefault();
    const cleaned = token.trim();
    if (!cleaned || checking) return;
    onSubmit(cleaned);
  };

  return (
    <main class="tk-gate">
      <form class="tk-gate-form" onSubmit={handleSubmit}>
        <div class="tk-brand">
          <svg aria-hidden="true" width="24" height="24" viewBox="0 0 24 24" fill="currentColor">
            <path d="M2 3h20v2.5H2zM10.75 3h2.5v18h-2.5zM2 3h2.5v7H2zM19.5 3H22v7h-2.500z" />
          </svg>
          <span>Tetik2</span>
        </div>
        <h1 class="tk-gate-title">Kasa bağlantısı</h1>
        <div>
          <label htmlFor="kasa-token" class="c-mut">
            Kasa erişim tokenı
          </label>
          <input
            id="kasa-token"
            type="password"
            autocomplete="off"
            placeholder="KASA_TOKEN değerini gir"
            class="tk-gate-input"
            value={token}
            onInput={(e) => setToken(e.currentTarget.value)}
            disabled={checking}
            autoFocus
          />
        </div>
        {error ? (
          <p role="alert" class="c-dn" style={{ margin: 0 }}>
            {error}
          </p>
        ) : null}
        <p class="c-mut fs-14" style={{ margin: 0 }}>
          Token yalnızca bu tarayıcı sekmesinde (sessionStorage) tutulur. Binance API anahtarı
          buraya girilmez.
        </p>
        <div class="tk-gate-actions">
          <button type="submit" class="tk-btn" disabled={checking || !token.trim()}>
            {checking ? 'Denetleniyor' : 'Bağlan'}
          </button>
        </div>
      </form>
    </main>
  );
}
