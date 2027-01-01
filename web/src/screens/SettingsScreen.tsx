// Ayarlar (Settings) screen: accounts list, API key status with the setup window, system processes, max_size directive, and theme toggle.

import type { JSX } from 'preact';
import { useEffect, useState } from 'preact/hooks';
import { ModelPicker } from '../components/ModelPicker';
import type { ModelsController } from '../data/models';
import { HoldButton } from '../components/HoldButton';
import type { SettingsScreenData, ThemeMode } from '../data/types';
import { formatMicroUsdt, microPnlTone, toneClass } from '../lib/format';
import {
  getAndroidState,
  isAndroidApp,
  requestAndroidNotificationPermission,
  sendAndroidTestNotification,
  setAndroidNotificationsEnabled,
  setAndroidRealtimeService,
  type AndroidStateSnapshot,
} from '../lib/platform';
import { Bell, BellRing, CircleCheck, CircleDashed, KeyRound, LogOut, Moon, Plus, Sun, Trash2, Wallet, X } from 'lucide-preact';
import { Icon } from '../components/Icon';
import { BINANCE_DEMO, MODEL_PROVIDERS, type SetupController } from '../data/setup';

interface SettingsScreenProps {
  mainClass: string;
  data: SettingsScreenData;
  theme: ThemeMode;
  onFlipTheme: () => void;
  setup: SetupController;
  models: ModelsController;
  onOpenSetup: () => void;
}

export function SettingsScreen({
  mainClass,
  data,
  theme,
  onFlipTheme,
  setup,
  models,
  onOpenSetup,
}: SettingsScreenProps) {
  const { newAccount: nw, selectedAccount: va } = data;
  const android = isAndroidApp();
  const [androidState, setAndroidState] = useState<AndroidStateSnapshot | null>(() =>
    android ? getAndroidState() : null,
  );

  useEffect(() => {
    if (!android) return;
    const refresh = () => setAndroidState(getAndroidState());
    window.__tetikNativeStateChanged = refresh;
    return () => {
      if (window.__tetikNativeStateChanged === refresh) {
        delete window.__tetikNativeStateChanged;
      }
    };
  }, [android]);

  const refreshAndroid = () => setAndroidState(getAndroidState());

  const handleNewSubmit = (e: JSX.TargetedEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (!nw.available) return;
    nw.onSubmit();
  };

  return (
    <main class={`${mainClass} tk-settings`}>
      <section class="two-left tk-two-left">
        <div>
          <div class="tk-acc-list-head">
            <h1 class="tk-h1">Hesaplar</h1>
            <button
              type="button"
              class="tk-btn"
              onClick={data.onStartAdd}
            >
              <Icon as={Plus} />
              Hesap ekle
            </button>
          </div>

          {data.accounts.map((q) => {
            const kindCls = q.type === 'real' ? 'c-dn' : 'c-mut';
            const dayCls =
              q.dayMicroUsdt === null ? 'c-mut' : toneClass(microPnlTone(q.dayMicroUsdt));
            return (
              <button
                key={q.id}
                type="button"
                class="row tk-acc-item"
                aria-pressed={q.selectedForView}
                onClick={q.onInspect}
              >
                <span>
                  {q.type === 'paper' ? (
                    <Icon as={Wallet} size={22} />
                  ) : (
                    <img src="/logos/binance.svg" alt="" width={22} height={22} />
                  )}
                </span>
                <span>
                  <span class="fw-500 c-hi" style={{ display: 'block' }}>
                    {q.name}
                    {q.active ? ', seçili' : ''}
                  </span>
                  <span class={`fs-14 ${kindCls}`}>
                    {q.kindLabel}, {q.permissionLabel}
                  </span>
                </span>
                <span class="n">
                  {q.waitingKey || q.equityMicroUsdt === null
                    ? ''
                    : formatMicroUsdt(q.equityMicroUsdt, 2, false)}
                  <span class={`fs-14 ${dayCls}`} style={{ display: 'block' }}>
                    {q.waitingKey || q.dayMicroUsdt === null
                      ? ''
                      : formatMicroUsdt(q.dayMicroUsdt, 2, true)}
                  </span>
                </span>
              </button>
            );
          })}
        </div>

        <div class="tk-acc-detail">
          {data.adding ? (
            <form class="pop tk-new-acc" onSubmit={handleNewSubmit}>
              <h2 class="tk-h2">Yeni hesap</h2>

              {!nw.available && nw.disabledReason ? (
                <>
                  <p class="c-mut" style={{ margin: 0 }}>
                    {nw.disabledReason}
                  </p>
                  <div class="tk-btn-group">
                    <button type="button" class="tk-btn-plain" onClick={nw.onCancel}>
                      <Icon as={X} />
                      Vazgeç
                    </button>
                  </div>
                </>
              ) : (
                <>
                  <div>
                    <div class="tk-lbl-pb">Tür</div>
                    <div class="tk-opt-row">
                      {nw.types.map((z) => (
                        <button
                          key={z.id}
                          type="button"
                          class="tk-opt-btn"
                          aria-pressed={z.active}
                          onClick={z.onPick}
                        >
                          {z.label}
                        </button>
                      ))}
                    </div>
                    <p style={{ margin: '10px 0 0' }}>{nw.about}</p>
                  </div>

                  <div>
                    <label htmlFor="tk-new-acc-name" class="c-mut">
                      Ad
                    </label>
                    <input
                      id="tk-new-acc-name"
                      autocomplete="off"
                      class="tk-ask-input"
                      value={nw.name}
                      onInput={(e) => nw.onNameChange(e.currentTarget.value)}
                    />
                  </div>

                  {nw.isPaper ? (
                    <div>
                      <div class="tk-lbl-pb">Başlangıç bakiyesi, USDT</div>
                      <div class="tk-opt-row">
                        {nw.starts.map((z) => (
                          <button
                            key={z.label}
                            type="button"
                            class="tk-opt-btn"
                            aria-pressed={z.active}
                            onClick={z.onPick}
                          >
                            {z.label}
                          </button>
                        ))}
                      </div>
                    </div>
                  ) : null}

                  {nw.envSnippet ? (
                    <div>
                      <div class="c-mut">API anahtarı</div>
                      <p style={{ margin: '4px 0 0' }}>
                        Demo anahtarını Bağlantılar bölümünden gir. Gerçek hesap anahtarı buradan
                        kabul edilmez. Sunucudaki değişken adları:
                      </p>
                      <pre>{nw.envSnippet}</pre>
                      <p class="c-mut" style={{ margin: '8px 0 0' }}>
                        Binance’te çekim yetkisini kapalı tut ve anahtarı sunucunun IP’siyle
                        sınırla.
                      </p>
                    </div>
                  ) : null}

                  <div class="tk-btn-group">
                    <button type="submit" class="tk-btn">
                      <Icon as={Plus} />
                      Hesabı ekle
                    </button>
                    <button type="button" class="tk-btn-plain" onClick={nw.onCancel}>
                      <Icon as={X} />
                      Vazgeç
                    </button>
                  </div>
                </>
              )}
            </form>
          ) : (
            <div class="tk-acc-panel">
              <div class="tk-sec-head">
                <h2 class="c-hi fw-500" style={{ margin: 0, fontSize: '24px' }}>
                  {va.name}
                </h2>
                {va.canUse ? (
                  <button type="button" class="tk-btn" onClick={va.onUse}>
                    Bu hesaba geç
                  </button>
                ) : null}
              </div>

              <div>
                <div class="tk-lbl-pb">Ajan bu hesapta</div>
                <div class="tk-opt-row">
                  {va.modes.map((z) => (
                    <button
                      key={z.label}
                      type="button"
                      class="tk-opt-btn"
                      disabled={!va.canEdit}
                      aria-pressed={z.active}
                      onClick={z.onPick}
                    >
                      {z.label}
                    </button>
                  ))}
                </div>
                <p class="c-mut fs-14" style={{ margin: '8px 0 0' }}>
                  {va.editDisabledReason ?? va.modeNote}
                </p>
              </div>

              <div class="tk-acc-limits-grid">
                <div>
                  <div class="tk-lbl-pb">Günlük zarar limiti</div>
                  {va.dailyLimits.length > 0 ? (
                    <div class="tk-opt-row">
                      {va.dailyLimits.map((z) => (
                        <button
                          key={z.label}
                          type="button"
                          class="tk-opt-btn"
                          disabled={!va.canEdit}
                          aria-pressed={z.active}
                          onClick={z.onPick}
                        >
                          {z.label}
                        </button>
                      ))}
                    </div>
                  ) : (
                    <div class="c-mut">Ölçülmedi</div>
                  )}
                </div>

                <div>
                  <div class="tk-lbl-pb">İşlem başına risk</div>
                  {va.riskLimits.length > 0 ? (
                    <div class="tk-opt-row">
                      {va.riskLimits.map((z) => (
                        <button
                          key={z.label}
                          type="button"
                          class="tk-opt-btn"
                          disabled={!va.canEdit}
                          aria-pressed={z.active}
                          onClick={z.onPick}
                        >
                          {z.label}
                        </button>
                      ))}
                    </div>
                  ) : (
                    <div class="c-mut">Ölçülmedi</div>
                  )}
                </div>

                <div>
                  <div class="tk-lbl-pb">En yüksek kaldıraç</div>
                  {va.leverageLimits.length > 0 ? (
                    <div class="tk-opt-row">
                      {va.leverageLimits.map((z) => (
                        <button
                          key={z.label}
                          type="button"
                          class="tk-opt-btn"
                          disabled={!va.canEdit}
                          aria-pressed={z.active}
                          onClick={z.onPick}
                        >
                          {z.label}
                        </button>
                      ))}
                    </div>
                  ) : (
                    <div class="c-mut">Ölçülmedi</div>
                  )}
                </div>
              </div>

              <div>
                <dl class="tk-dl">
                  {va.rows.map((k) => (
                    <div key={k.label} class="tk-dl-row-9">
                      <dt>{k.label}</dt>
                      <dd class={k.tone ? toneClass(k.tone) : undefined}>{k.value}</dd>
                    </div>
                  ))}
                </dl>
                {va.note ? (
                  <p class="c-mut fs-14" style={{ margin: '6px 0 0' }}>
                    {va.note}
                  </p>
                ) : null}
              </div>

              {va.canDelete ? (
                <HoldButton
                  className="tk-del-hold"
                  fillVariant="hold"
                  icon={Trash2}
                  ariaLabel="Hesabı kaldır, basılı tut"
                  label="Hesabı kaldır, basılı tut"
                  onComplete={va.onDeleteComplete}
                />
              ) : null}
            </div>
          )}
        </div>
      </section>

      <ModelPicker models={models} running={data.runningModel ?? ''} />

      <section>
        <div class="tk-sec-head">
          <h1 class="tk-sys-h1 tk-sys-h1-flat">Bağlantılar</h1>
          <button type="button" class="tk-btn" onClick={onOpenSetup}>
            <Icon as={KeyRound} />
            Anahtarları ayarla
          </button>
        </div>
        {setup.phase === 'ready' ? (
          <dl class="tk-dl tk-setup-list">
            {[...MODEL_PROVIDERS, BINANCE_DEMO].map((c) => {
              const status = setup.items.find((i) => i.id === c.id);
              return (
                <div key={c.id} class="tk-dl-row-9">
                  <dt>{c.name}</dt>
                  <dd class={`tk-setup-state ${status?.configured ? 'c-up' : 'c-mut'}`}>
                    <Icon as={status?.configured ? CircleCheck : CircleDashed} size={16} />
                    {status?.configured
                      ? `Kayıtlı${status.hint ? `, sonu ${status.hint}` : ''}`
                      : 'Girilmedi'}
                  </dd>
                </div>
              );
            })}
          </dl>
        ) : (
          <p class="c-mut" style={{ margin: '12px 0 0' }}>
            {setup.phase === 'loading' ? 'Denetleniyor' : setup.reason}
          </p>
        )}
      </section>

      <h1 class="tk-sys-h1">{data.systemTitle}</h1>

      <div class="tk-sys-grid">
        {data.systemGroups.map((g) => (
          <section key={g.title}>
            <h2 class="tk-h2-mb">{g.title}</h2>
            <dl class="tk-dl">
              {g.rows.map((r) => (
                <div key={r.key} class="tk-dl-row-9">
                  <dt>{r.key}</dt>
                  <dd class={r.tone ? toneClass(r.tone) : undefined}>{r.value}</dd>
                </div>
              ))}
            </dl>
            {g.note ? (
              <p class="c-mut fs-14" style={{ margin: '6px 0 0' }}>
                {g.note}
              </p>
            ) : null}
          </section>
        ))}

        <section>
          <h2 class="tk-h2-mb">Azami işlem boyutu</h2>
          <p class="c-mut" style={{ margin: '0 0 12px' }}>
            Bunu sen koyarsın, ajan aşamaz.
          </p>
          <div class="tk-opt-row">
            {data.maxSize.options.map((z) => (
              <button
                key={z.label}
                type="button"
                class="tk-size-btn"
                disabled={!data.maxSize.available}
                aria-pressed={z.active}
                onClick={z.onPick}
              >
                {z.label}
              </button>
            ))}
          </div>
          <p class="c-mut fs-14" style={{ margin: '8px 0 24px' }}>
            {!data.maxSize.available && data.maxSize.disabledReason
              ? data.maxSize.disabledReason
              : data.maxSize.note}
          </p>
          <div class="tk-btn-group">
            <button type="button" class="tk-btn" onClick={onFlipTheme}>
              <Icon as={theme === 'light' ? Moon : Sun} />
              {theme === 'light' ? 'Koyu tema' : 'Açık tema'}
            </button>
            {data.canLogout && data.onLogout ? (
              <button type="button" class="tk-btn" onClick={data.onLogout}>
                <Icon as={LogOut} />
                Oturumu kapat
              </button>
            ) : null}
          </div>
        </section>

        {android && androidState ? (
          <section>
            <h2 class="tk-h2-mb">Bildirimler ve sunucu</h2>
            <dl class="tk-dl">
              <div class="tk-dl-row-9">
                <dt>Sunucu</dt>
                <dd style={{ overflowWrap: 'anywhere' }}>
                  {androidState.serverUrl || 'Tanımlı değil'}
                </dd>
              </div>
              <div class="tk-dl-row-9">
                <dt>İzin</dt>
                <dd class={androidState.notifications.permissionGranted ? undefined : 'c-dn'}>
                  {androidState.notifications.permissionGranted ? 'Açık' : 'Kapalı'}
                </dd>
              </div>
            </dl>
            <div style={{ marginTop: '12px' }}>
              <label class="tk-check-row">
                <input
                  type="checkbox"
                  checked={androidState.notifications.enabled}
                  onChange={(e) => {
                    setAndroidNotificationsEnabled(e.currentTarget.checked);
                    refreshAndroid();
                  }}
                />
                Bildirimleri aç (arka planda 15 dk’da bir)
              </label>
              <label class="tk-check-row">
                <input
                  type="checkbox"
                  checked={androidState.notifications.realtimeService}
                  disabled={!androidState.notifications.enabled}
                  onChange={(e) => {
                    setAndroidRealtimeService(e.currentTarget.checked);
                    refreshAndroid();
                  }}
                />
                Anlık izleme servisi (30 sn’de bir)
              </label>
            </div>
            {androidState.notifications.lastError ? (
              <p class="c-dn fs-14" style={{ margin: '8px 0 0' }}>
                {androidState.notifications.lastError}
              </p>
            ) : null}
            <div class="tk-btn-group" style={{ marginTop: '16px' }}>
              {!androidState.notifications.permissionGranted ? (
                <button
                  type="button"
                  class="tk-btn"
                  onClick={() => {
                    requestAndroidNotificationPermission();
                  }}
                >
                  <Icon as={Bell} />
                  Bildirim izni ver
                </button>
              ) : null}
              <button
                type="button"
                class="tk-btn"
                onClick={() => {
                  sendAndroidTestNotification();
                }}
              >
                <Icon as={BellRing} />
                Test bildirimi
              </button>
            </div>
          </section>
        ) : null}
      </div>
    </main>
  );
}
