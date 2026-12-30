// Live-mode sign-in gate: username + password login via POST /api/login,
// with optional fallback to static KASA_TOKEN. Stores session token in sessionStorage only.
// Never asks for, accepts, or stores Binance API keys.

import { useState } from 'preact/hooks';
import type { JSX } from 'preact';

interface TokenGateProps {
  error?: string;
  checking?: boolean;
  onLogin: (username: string, password: string) => void;
  onSubmitToken: (token: string) => void;
}

export function TokenGate({ error, checking = false, onLogin, onSubmitToken }: TokenGateProps) {
  const [mode, setMode] = useState<'credentials' | 'token'>('credentials');
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [token, setToken] = useState('');

  const handleSubmit = (e: JSX.TargetedEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (checking) return;
    if (mode === 'credentials') {
      const u = username.trim();
      if (!u || !password) return;
      onLogin(u, password);
      return;
    }
    const cleaned = token.trim();
    if (!cleaned) return;
    onSubmitToken(cleaned);
  };

  const canSubmit =
    mode === 'credentials'
      ? Boolean(username.trim() && password)
      : Boolean(token.trim());

  return (
    <main class="tk-gate">
      <form class="tk-gate-form" onSubmit={handleSubmit}>
        <div class="tk-brand">
          <svg aria-hidden="true" width="24" height="24" viewBox="0 0 24 24" fill="currentColor">
            <path d="M2 3h20v2.5H2zM10.75 3h2.5v18h-2.5zM2 3h2.5v7H2zM19.5 3H22v7h-2.500z" />
          </svg>
          <span>Tetik2</span>
        </div>

        <h1 class="tk-gate-title">Kasa girişi</h1>

        {mode === 'credentials' ? (
          <>
            <div>
              <label htmlFor="kasa-user" class="c-mut">
                Kullanıcı adı
              </label>
              <input
                id="kasa-user"
                type="text"
                autocomplete="username"
                class="tk-gate-input"
                value={username}
                onInput={(e) => setUsername(e.currentTarget.value)}
                disabled={checking}
                autoFocus
              />
            </div>

            <div>
              <label htmlFor="kasa-pass" class="c-mut">
                Şifre
              </label>
              <input
                id="kasa-pass"
                type="password"
                autocomplete="current-password"
                class="tk-gate-input"
                value={password}
                onInput={(e) => setPassword(e.currentTarget.value)}
                disabled={checking}
              />
            </div>
          </>
        ) : (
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
        )}

        {error ? (
          <p role="alert" class="c-dn" style={{ margin: 0 }}>
            {error}
          </p>
        ) : null}

        <p class="c-mut fs-14" style={{ margin: 0 }}>
          Oturum yalnızca bu tarayıcı sekmesinde (sessionStorage) tutulur. Binance API anahtarı
          buraya girilmez.
        </p>

        <div class="tk-gate-actions">
          <button type="submit" class="tk-btn" disabled={checking || !canSubmit}>
            {checking ? 'Denetleniyor' : mode === 'credentials' ? 'Giriş yap' : 'Bağlan'}
          </button>
          <button
            type="button"
            class="tk-link-btn c-mut"
            disabled={checking}
            onClick={() => setMode((m) => (m === 'credentials' ? 'token' : 'credentials'))}
          >
            {mode === 'credentials' ? 'Token ile bağlan' : 'Kullanıcı adı ve şifreyle gir'}
          </button>
        </div>
      </form>
    </main>
  );
}
