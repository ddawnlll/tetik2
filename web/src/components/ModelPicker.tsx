// Model and reasoning level of the Trader and the desk, saved together.

import { useEffect, useState } from 'preact/hooks';
import { Save } from 'lucide-preact';
import type { ModelRole, ModelsController } from '../data/models';
import { MODEL_PROVIDERS } from '../data/setup';
import { Icon } from './Icon';

const EFFORTS: Record<string, string> = { low: 'Düşük', medium: 'Orta', high: 'Yüksek', max: 'En yüksek' };
const provider = (id: string) => MODEL_PROVIDERS.find((p) => p.id === id)?.name ?? id;

function RoleForm({ role, label, models }: { role: ModelRole; label: string; models: ModelsController }) {
  const saved = models.roles[role];
  const [model, setModel] = useState(saved.model);
  const [effort, setEffort] = useState(saved.effort);
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState<{ ok: boolean; text: string } | null>(null);
  useEffect(() => {
    setModel(saved.model);
    setEffort(saved.effort);
  }, [saved.model, saved.effort]);

  const option = models.options.find((o) => o.model === model);
  const changed = model !== saved.model || effort !== saved.effort;
  const pick = (next: string) => {
    setModel(next);
    setMessage(null);
    const efforts = models.options.find((o) => o.model === next)?.efforts ?? [];
    if (!efforts.includes(effort)) setEffort(efforts[efforts.length - 1] ?? '');
  };
  return (
    <form
      class="tk-model-form"
      onSubmit={(e) => {
        e.preventDefault();
        if (!option || !changed || busy) return;
        setBusy(true);
        void models.save(role, { model, effort }).then((error) => {
          setBusy(false);
          setMessage(
            error
              ? { ok: false, text: error }
              : { ok: true, text: 'Kaydedildi. Bir sonraki model çağrısında geçerli.' },
          );
        });
      }}
    >
      <label>
        <span class="c-mut">{label} modeli</span>
        <select id={`model-${role}`} value={model} disabled={busy} onChange={(e) => pick(e.currentTarget.value)}>
          {option ? null : <option value={model}>{model || 'Seçilmedi'} (anahtarı yok)</option>}
          {models.options.map((o) => (
            <option key={o.model} value={o.model}>
              {o.model} ({provider(o.provider)})
            </option>
          ))}
        </select>
      </label>
      <label>
        <span class="c-mut">Düşünme düzeyi</span>
        <select
          id={`effort-${role}`}
          value={effort}
          disabled={busy || !option}
          onChange={(e) => {
            setEffort(e.currentTarget.value);
            setMessage(null);
          }}
        >
          {(option?.efforts ?? [effort]).map((v) => (
            <option key={v} value={v}>
              {EFFORTS[v] ?? v}
            </option>
          ))}
        </select>
      </label>
      <button type="submit" class="tk-btn" disabled={busy || !changed || !option}>
        <Icon as={Save} />
        Kaydet
      </button>
      <p role="status" class={`tk-model-msg ${message?.ok === false ? 'c-dn' : 'c-mut'}`}>
        {message?.text}
      </p>
    </form>
  );
}

export function ModelPicker({ models, running }: { models: ModelsController; running: string }) {
  return (
    <section>
      <h1 class="tk-sys-h1 tk-sys-h1-flat">Modeller</h1>
      {models.phase === 'ready' ? (
        <>
          <RoleForm role="trader" label="Trader" models={models} />
          <RoleForm role="desk" label="Masa" models={models} />
          <p class="c-mut fs-14">
            {running ? `Trader şu an ${running} kullanıyor. ` : ''}
            Yalnızca anahtarı kayıtlı sağlayıcıların modelleri listelenir.
          </p>
        </>
      ) : (
        <p class="c-mut">{models.phase === 'loading' ? 'Denetleniyor' : models.reason}</p>
      )}
    </section>
  );
}
