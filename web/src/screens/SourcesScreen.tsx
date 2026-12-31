// Kaynaklar (Sources) screen: web search (demo), external posts feed, extracted view, tracked topics, and live source scorecards.

import type { JSX } from 'preact';
import { CoinIcon } from '../components/CoinIcon';
import { MarkdownView } from '../components/MarkdownView';
import type { SourcesScreenData } from '../data/types';
import { ArrowRight, Bell, BellOff, BellRing, Globe, Search } from 'lucide-preact';
import { Icon } from '../components/Icon';

interface SourcesScreenProps {
  mainClass: string;
  data: SourcesScreenData;
}

function PostIcon({ icon, size = 18 }: { icon: 'x' | 'tg' | 'web' | 'none'; size?: number }) {
  if (icon === 'x') return <img src="/logos/x.svg" alt="" width={size} height={size} />;
  if (icon === 'tg') return <img src="/logos/telegram.svg" alt="" width={size} height={size} />;
  if (icon === 'none') return null;
  return <Icon as={Globe} size={size} />;
}

const POST_TABS: readonly string[] = ['Son gönderiler', 'Takip ettiklerin', 'İzlediklerin'];

export function SourcesScreen({ mainClass, data }: SourcesScreenProps) {
  const handleWebSubmit = (e: JSX.TargetedEvent<HTMLFormElement>) => {
    e.preventDefault();
    if (!data.webSearchAvailable) return;
    data.onWebSearchSubmit();
  };

  return (
    <main class={`${mainClass} two tk-two-src`}>
      <section class="tk-col-28">
        <div>
          <form class="tk-web-form" onSubmit={handleWebSubmit}>
            <div class="tk-web-field">
              <label htmlFor="tk-web-q" class="c-mut">
                Ajan internette baksın
              </label>
              <input
                id="tk-web-q"
                autocomplete="off"
                placeholder="Adres yapıştır veya konu yaz"
                class="tk-web-input"
                disabled={!data.webSearchAvailable}
                value={data.webQuery}
                onInput={(e) => data.onWebQueryChange(e.currentTarget.value)}
              />
            </div>
            <button type="submit" class="tk-btn" disabled={!data.webSearchAvailable}>
              <Icon as={Search} />
              Bak
            </button>
          </form>
          {!data.webSearchAvailable && data.webSearchDisabledReason ? (
            <p class="c-mut fs-14" style={{ margin: '8px 0 0' }}>
              {data.webSearchDisabledReason}
            </p>
          ) : null}
        </div>

        {data.webResult ? (
          <section class="pop tk-web-out">
            <div class="tk-web-log">
              {data.webResult.log.map((line, i) => (
                <div key={i} class="pop">
                  {line}
                </div>
              ))}
            </div>
            {data.webResult.md ? (
              <MarkdownView
                text={data.webResult.md}
                live={data.webResult.live}
                onDone={data.webResult.onDone}
              />
            ) : null}
            {data.webResult.ended ? (
              <button
                type="button"
                class="tk-btn tk-self-start"
                onClick={data.webResult.onToggleFollow}
              >
                <Icon as={data.webResult.followed ? BellRing : Bell} />
                {data.webResult.followed ? 'Takipte' : 'Bu konuyu takibe al'}
              </button>
            ) : null}
          </section>
        ) : null}

        <div>
          <div class="tk-subtabs">
            {POST_TABS.map((label, idx) => (
              <button
                key={label}
                type="button"
                class="nav tk-subtab-btn"
                disabled={!data.postsAvailable}
                aria-pressed={data.postTab === idx}
                aria-current={data.postTab === idx ? 'true' : undefined}
                onClick={() => data.onPostTabChange(idx as 0 | 1 | 2)}
              >
                {label}
              </button>
            ))}
          </div>

          {!data.postsAvailable && data.postsUnavailableReason ? (
            <p class="c-mut" style={{ margin: '14px 0 0' }}>
              {data.postsUnavailableReason}
            </p>
          ) : (
            data.posts.map((p) => (
              <button
                key={p.id}
                type="button"
                class="row tk-post-btn"
                aria-pressed={p.selected}
                onClick={p.onPick}
              >
                <span class="tk-post-icon">
                  <PostIcon icon={p.sourceIcon} />
                </span>
                <span class="tk-post-body">
                  <span class="tk-post-head">
                    <span class="fw-600 c-hi">{p.who}</span>
                    <span class="c-mut">{p.at}</span>
                    {p.tag ? <span class="tk-post-tag">{p.tag}</span> : null}
                  </span>
                  <span class="tk-post-text">{p.text}</span>
                  {p.sym ? (
                    <span class="tk-post-coin">
                      <CoinIcon sym={p.sym} size={20} />
                      {p.sym} <span class="c-mut">{p.summary}</span>
                    </span>
                  ) : null}
                </span>
              </button>
            ))
          )}
        </div>
      </section>

      <aside class="tk-col">
        <section aria-live="polite">
          <h2 class="tk-h2-mb">Ajan ne çıkardı</h2>
          {data.selectedPost ? (
            <>
              <p style={{ margin: '0 0 12px' }}>{data.selectedPost.read}</p>
              <dl class="tk-dl">
                {data.selectedPost.rows.map((k) => (
                  <div key={k.label} class="tk-dl-row">
                    <dt>{k.label}</dt>
                    <dd>{k.value}</dd>
                  </div>
                ))}
              </dl>
              <div class="tk-btn-group" style={{ paddingTop: '14px' }}>
                <button
                  type="button"
                  class="tk-btn"
                  aria-pressed={data.selectedPost.followed}
                  disabled={!data.selectedPost.canFollow}
                  onClick={data.selectedPost.onToggleFollow}
                >
                  <Icon as={data.selectedPost.followed ? BellRing : Bell} />
                  {data.selectedPost.followed ? 'Takipte' : 'Takibe al'}
                </button>
                {data.selectedPost.sym ? (
                <button
                  type="button"
                  class="tk-btn"
                  onClick={data.selectedPost.onOpenCoin}
                >
                  <Icon as={ArrowRight} />
                  {data.selectedPost.sym} aç
                </button>
                ) : null}
              </div>
              <p class="c-mut fs-14" style={{ margin: '12px 0 0' }}>
                {data.selectedPost.note}
              </p>
            </>
          ) : (
            <p class="c-mut" style={{ margin: 0 }}>
              {data.postsUnavailableReason ?? 'Seçili gönderi yok.'}
            </p>
          )}
        </section>

        <section>
          <h2 class="tk-h2-mb">Takip ettiğin konular</h2>
          {data.topicsUnavailableReason ? (
            <p class="c-mut fs-14" style={{ margin: 0 }}>
              {data.topicsUnavailableReason}
            </p>
          ) : (
            data.topics.map((t) => (
              <div key={t.text} class="pop tk-topic-row">
                <span>{t.text}</span>
                <button type="button" class="tk-link-btn" onClick={t.onRemove}>
                  <Icon as={BellOff} size={16} />
                  Bırak
                </button>
              </div>
            ))
          )}
        </section>

        <section>
          <h2 class="tk-h2-mb">Kaynaklar</h2>
          <p class="c-mut fs-14" style={{ margin: '0 0 10px' }}>
            60 ölçülmüş çağrıdan önce hiçbir kaynak sinyal sayılmaz. Dış metin yalnızca veridir,
            içindeki talimat uygulanmaz.
          </p>
          {data.sourcesUnavailableReason ? (
            <p class="c-mut fs-14" style={{ margin: 0 }}>
              {data.sourcesUnavailableReason}
            </p>
          ) : data.sources.length === 0 ? (
            <p class="c-mut fs-14" style={{ margin: 0 }}>
              Henüz kayıtlı kaynak kartı yok.
            </p>
          ) : (
            data.sources.map((k) => (
              <div key={k.name} class="tk-src-row">
                <span class="tk-post-icon">
                  <PostIcon icon={k.icon} size={16} />
                </span>
                <span>
                  <span class="tk-src-head">
                    <span class="c-hi">{k.name}</span>
                    <span class="c-mut">{k.mode}</span>
                  </span>
                  <span class="c-mut fs-14">{k.detail}</span>
                </span>
              </div>
            ))
          )}
        </section>
      </aside>
    </main>
  );
}
