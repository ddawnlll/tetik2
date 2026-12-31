// Live-mode sign-in gate: username + password login via POST /api/login,
// with optional fallback to static KASA_TOKEN. Inside Android, also configures the remote HTTPS server URL
// and keeps the session token exclusively in Android Keystore encrypted storage.
// Never asks for, accepts, or stores Binance API keys.

import { useState } from 'preact/hooks';
import type { JSX } from 'preact';
import { getAndroidState, isAndroidApp, saveAndroidServerConfig } from '../lib/platform';
import { FlaskConical, KeyRound, LogIn, UserRound } from 'lucide-preact';
import { Icon } from './Icon';

interface TokenGateProps {
  error?: string;
  checking?: boolean;
  onLogin: (username: string, password: string) => void;
  onSubmitToken: (token: string) => void;
  onOpenDemo?: () => void;
}

export function TokenGate({
  error,
  checking = false,
  onLogin,
  onSubmitToken,
  onOpenDemo,
}: TokenGateProps) {
  const android = isAndroidApp();
  const initialAndroid = android ? getAndroidState() : null;

  const [mode, setMode] = useState<'credentials' | 'token'>('credentials');
  const [serverUrl, setServerUrl] = useState(initialAndroid?.serverUrl ?? '');
  const [allowCleartext, setAllowCleartext] = useState(
    initialAndroid?.allowCleartextLocal ?? false,
  );
  const [localError, setLocalError] = useState<string | undefined>(undefined);
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [token, setToken] = useState('');

  const handleSubmit = (e: JSX.TargetedEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (checking) return;
    setLocalError(undefined);

    if (android) {
      const saved = saveAndroidServerConfig(serverUrl, allowCleartext);
      if (!saved.ok) {
        setLocalError(saved.error ?? 'Sunucu adresi geçersiz.');
        return;
      }
      if (saved.normalizedUrl) setServerUrl(saved.normalizedUrl);
    }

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
    (!android || Boolean(serverUrl.trim())) &&
    (mode === 'credentials'
      ? Boolean(username.trim() && password)
      : Boolean(token.trim()));

  const shownError = localError ?? error;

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

        {android ? (
          <>
            <div>
              <label htmlFor="kasa-server" class="c-mut">
                Sunucu adresi
              </label>
              <input
                id="kasa-server"
                type="url"
                inputMode="url"
                autocomplete="url"
                placeholder="https://tetik.ornek.ts.net"
                class="tk-gate-input"
                value={serverUrl}
                onInput={(e) => {
                  setServerUrl(e.currentTarget.value);
                  setLocalError(undefined);
                }}
                disabled={checking}
              />
            </div>
            <label class="tk-check-row" style={{ borderTop: 0, minHeight: '32px' }}>
              <input
                type="checkbox"
                checked={allowCleartext}
                disabled={checking}
                onChange={(e) => setAllowCleartext(e.currentTarget.checked)}
              />
              <span class="c-mut fs-14">Yerel loopback HTTP’ye izin ver (geliştirme)</span>
            </label>
          </>
        ) : null}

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
                autoFocus={!android || Boolean(serverUrl.trim())}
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

        {shownError ? (
          <p role="alert" class="c-dn" style={{ margin: 0 }}>
            {shownError}
          </p>
        ) : null}

        <p class="c-mut fs-14" style={{ margin: 0 }}>
          {android
            ? 'Oturum Android Keystore ile şifrelenerek saklanır. Binance API anahtarı buraya girilmez.'
            : 'Oturum yalnızca bu tarayıcı sekmesinde (sessionStorage) tutulur. Binance API anahtarı buraya girilmez.'}
        </p>

        <div class="tk-gate-actions" style={{ flexWrap: 'wrap' }}>
          <button type="submit" class="tk-btn" disabled={checking || !canSubmit}>
            <Icon as={LogIn} />
            {checking ? 'Denetleniyor' : mode === 'credentials' ? 'Giriş yap' : 'Bağlan'}
          </button>
          <button
            type="button"
            class="tk-link-btn c-mut"
            disabled={checking}
            onClick={() => setMode((m) => (m === 'credentials' ? 'token' : 'credentials'))}
          >
            <Icon as={mode === 'credentials' ? KeyRound : UserRound} size={16} />
            {mode === 'credentials' ? 'Token ile bağlan' : 'Kullanıcı adı ve şifreyle gir'}
          </button>
          {android && onOpenDemo ? (
            <button
              type="button"
              class="tk-link-btn c-mut"
              disabled={checking}
              onClick={onOpenDemo}
            >
              <Icon as={FlaskConical} size={16} />
              Örnek veriyle dene
            </button>
          ) : null}
        </div>
      </form>
    </main>
  );
}
