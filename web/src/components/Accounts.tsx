// Comparison of the two paper accounts and the trades of the rule book.

import type { AccountsPanel } from '../data/accounts';
import { formatMicroUsdt, microPnlTone, toneClass } from '../lib/format';
import { CoinIcon } from './CoinIcon';

const money = (v: number | null, signed = true) =>
  v === null ? <span class="c-mut">Ölçülmedi</span> : (
    <span class={signed ? toneClass(microPnlTone(v)) : undefined}>{formatMicroUsdt(v, 2, signed)}</span>
  );

export function Accounts({ data }: { data: AccountsPanel }) {
  return (
    <section>
      <div class="tk-pulse">
        <span aria-hidden="true" class={`tk-pulse-dot${data.problem ? '' : ' live'}`} />
        <span class="c-hi">{data.status}</span>
      </div>
      <div class="tk-acc-scroll">
        <table class="tk-acc">
          <caption>Paper hesaplar, ikisi de 100 USDT ile başladı</caption>
          <thead>
            <tr>
              <th scope="col">Hesap</th>
              <th scope="col">Kapanan net</th>
              <th scope="col">Açık kâr/zarar</th>
              <th scope="col">İşlem</th>
              <th scope="col">En büyük düşüş</th>
            </tr>
          </thead>
          <tbody>
            {data.rows.map((r) => (
              <tr key={r.name}>
                <th scope="row">
                  <span class="c-hi">{r.name}</span>
                  <span class="c-mut fs-14">{r.about}</span>
                </th>
                <td>{money(r.netMicro)}</td>
                <td>{r.open === 0 ? 'Açık yok' : money(r.openMicro)}</td>
                <td>
                  {r.trades ?? 'Ölçülmedi'}
                  {r.trades && r.wins !== null ? <span class="c-mut">, {r.wins} kazanç</span> : null}
                </td>
                <td>{money(r.drawdownMicro, false)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {data.lines.map((l) => (
        <div key={l.key} class="tk-order-row">
          <CoinIcon sym={l.sym} size={24} />
          <span class="c-hi fw-500">{l.title}</span>
          <span class="c-mut">{l.detail}</span>
          {l.pnlMicro !== null ? money(l.pnlMicro) : null}
        </div>
      ))}
      <p class="c-mut fs-14">{data.note}</p>
    </section>
  );
}
