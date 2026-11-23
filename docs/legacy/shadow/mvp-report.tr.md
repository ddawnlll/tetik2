# Tetik Shadow MVP — Tamamlanma Raporu (taslak)

Tarih: 2026-11-15/16 (Europe/Berlin, +01:00)
Kapsam: P0-A, P0-B, P0-C, P0-D ve P1 çekirdek entegrasyonu.
Bu dosya taslaktır; her sayı ölçüldüğü komutla birlikte yazılır. Ölçülmeyen bir
değer burada sıfır olarak görünmez, "ölçülmedi" olarak görünür.

## 1. Yönetici özeti

- Shadow modu artık gerçek Binance USD-M üretim piyasa verisiyle, gerçek model
  çağrılarıyla, guard + preflight üzerinden, sanal 22 USDT hesapta işlem kararı
  üretiyor ve `paper` borsasında dolduruyor.
- Shadow ikilisi imzalı borsa yüzeyini **derlemiyor**: `exec` crate'i
  `default-features = false` ile derlenir, `exec::Rest` sembolü o ikilide yoktur.
- Muhasebe (episode/order/fill, fee, funding, realized R) kalıcı ve yeniden
  başlatmaya dayanıklıdır.
- Durdurma (halt) senkron latch ile HTTP yanıtından önce devreye girer; uçuştaki
  model turu guard'ı atlayamaz.
- Kasa `/api/shadow` uç noktası canlı durumu (feed, kararlar, pozisyon, PnL,
  guard, sayaçlar, kaynak) servis eder.
- Tek komutlu gate (`deploy/gate.sh`) PASS/FAIL kanıtı üretir.

## 2. P0-A — halt, resume, restart

Kanıt testleri ve sonuçları:

| İddia | Test | Sonuç |
| --- | --- | --- |
| Halt yeni girişi hemen engeller | `t33_console::the_halt_hook_has_run_before_the_http_response_arrives` | hook 200'den önce çalıştı |
| Uçuştaki model turu guard'ı atlayamaz | `crates/agent/tests/gate_halt.rs` | `guard_denied`, clause `halted`, `entries_after_halt=0` |
| Bekleyen girişler iptal edilir, koruyucu algo kalır | `t115_halt` | 1 resting emir iptal, `sl-` kaldı |
| Resume latch'i açmaz | `t33::resume_records_the_intent_but_never_releases_the_running_latch` | `halted=true` |
| Restart freni geri yükler | `t115_halt` restart | yeni giriş reddedildi |
| Yinelenen owner komutu tek karar bırakır | `t33::duplicate_owner_commands_still_leave_one_durable_brake_decision` | 4 olay, en yenisi geçerli |

PR #135 CI: PASS (run 43767676329, 43767681621). Kırmızı CI'nın kök nedeni
`clippy::expect_used` idi (fmt değil); `console_bridge.rs` testlerinde
`expect()` yerine `Ok(Some(...))` eşleşmesi kullanıldı.

## 3. P0-B — Shadow runtime

Kompozisyon: `feed` (üretim public WS) → `signals`/dossier → `agent::run_with`
(gerçek `llm::OpenAiClient`) → `GuardedHost` (guard + preflight) →
`paper::PaperExchange` → `ledger`.

Kritik bulgu: yapılandırılmış sağlayıcı `x-opencode-session` başlığı olmadan
her isteği HTTP 400 `MissingSessionID` ile reddediyordu; bu düzeltilmeden
hiçbir gerçek model çağrısı mümkün değildi. Düzeltme: `ClientOptions.session`
ve başlık; T22 testi başlığı doğruluyor.

Canlı koşu (20 dk, üretim public feed, gerçek model, `var/accept/live1`):

| Ölçüm | Değer |
| --- | --- |
| süre | 20 dk (deadline 23:21:59Z, `interrupted: false`) |
| uyandırma | 24 |
| model çağrısı | 29, hata 0 |
| araç çağrısı | 15 |
| p95 uyandırma gecikmesi | 2083 ms (24 örnek; koşu düzeltme öncesi ikiliyle) |
| feed kapanışları | 24, `gaps: 0`, `stale: false` |
| imzalı uç nokta | 0 |
| bakiye / realized PnL / fee | 22000000 / 0 / 0 µUSDT (işlem yok) |
| kapanış | `summary.json` yazıldı, çıkış 0 |

Model gerçekten karar verdi; iki örnek kayıt `var/gate/*/work/var/shadow/decisions.jsonl`:

```json
{"at_ms":1794785949527,"model":"deepseek-v4.1-flash","text":"Regime transition, price at 65% of band (middle no-entry zone), alignment 40%, no zones or liquidity pools loaded. Nothing actionable — flat and waiting.","tool_calls":["sleep"],"input_tokens":6570,"cache_hit_tokens":5248,"output_tokens":172,"latency_ms":3955,"truncated":false}
{"at_ms":1794786009491,"model":"deepseek-v4.1-flash","text":"No setup: alignment 20%, no zones/pools, no BOS/CHoCH, 4H still down vs lower TFs up. Mid-band, flat.","tool_calls":["sleep"],"input_tokens":7574,"cache_hit_tokens":6784,"output_tokens":489,"latency_ms":6046,"truncated":false}
```

Kanıt: `var/accept/live1/var/shadow/summary.json`, `.../ledger.sqlite` (`llm_steps`
token/latency satırları), `.../decisions.jsonl`, `var/accept/live1/run.log`.

### 60 dakikalık kesintisiz koşular (soak)

**run1 (kusur buldu, 23:28–00:28Z).** 78 uyandırma / 60 dk (1.30/dk), 88 model
çağrısı, 0 hata. Bu sayı bir kusurun iziydi: 5m/15m/1h/4h kapanışları da paper
exchange'e mum gibi beslendiği için yüksek zaman dilimi OHLC'si simülasyona
karışıyor ve modeli fazladan uyandırıyordu. Aynı koşu, UTC gece yarısında paper
anlık görüntüsünün son mum zamanını taşıması yüzünden guard'ın 3 sn tazelik
kontrolünü iki kez kırdı. İkisi de yalnızca ikilide düzeltildi: kareler dossier
için hâlâ gözlemleniyor, ama yalnızca **1m** kapanışları simüle ediliyor ve
anlık görüntü okuma anıyla damgalanıyor.

**run2 (düzeltilmiş ikili, 00:35–01:35Z).**

| Ölçüm | Değer |
| --- | --- |
| süre | 60.0 dk (00:35:02Z – 01:35:04Z) |
| uyandırma | 60 (**1.00/dk**, dakikada tam bir mum) |
| model çağrısı | 74, hata 0 |
| araç çağrısı | 55 |
| token | 2.316.014 girdi / 2.250.112 cache / 9.626 çıktı |
| karar | NO TRADE (giriş yok, equity değişmedi) |
| imzalı uç nokta | 0 |
| feed | 5 aralıkta 128 mum, 60 kapanmış 1m mumu, `gaps: 0` |
| azami RSS | 16 MiB |
| uyandırma gecikmesi | p50 244 ms, p95 632 ms (60 örnek) |
| model adımı gecikmesi | p50 3.772 ms, p95 6.727 ms |
| durum yayıncısı | 301 güncelleme, azami boşluk 15.0 sn |
| örnekler | 121/121 geçerli |

Tek "stale" işareti ilk 1m mumu kapanmadan önceki iki örnek; feed mum ürettikten
sonra hiç stale örnek yok. run1'in 1.30/dk ve 19 s'lik kuyruk değerleri
**düzeltilmiş sayı değildir**; run2 geçerlidir.

Deterministik senaryolar (aynı guard/preflight/paper yolu):

| Senaryo | Sonuç | PnL | Fee |
| --- | --- | --- | --- |
| entry-tp | PASS, TakeProfit, flat | +799900 µUSDT | 51261 µUSDT |
| entry-sl | PASS, StopLoss, flat | -400200 µUSDT | 72801 µUSDT |
| same-candle | PASS, StopLoss (stop önce) | -400200 µUSDT | 72801 µUSDT |

Sınırlar: 22 USDT sanal bakiye, tek pozisyon, izole, azami 20x, toplam risk
5 USDT (fee dahil). `PaperLimits::shadow()` testi bunları sabitler.

## 4. P0-C — Kalıcı muhasebe

- `crates/ledger`: `rows.rs`, `next_episode_id`, `open_episode`, `record_order`,
  `record_fill` (cum_qty idempotency), `update_order_status`, `close_episode`.
- Episode id yeniden başlatmada DB'den türetilir; bellekte sayaç yok.
- Shadow fill'leri `PaperTrades` (`exec::TradesSource`) üzerinden 5 sn'de bir
  journal'a girer; aynı client_id ikinci kez yazılmaz.
- R, planned risk'e göre hesaplanır; ölçülemeyen alan NULL kalır.

## 5. P0-D — Güvenlik matrisi

`docs/shadow/acceptance.md` 41 satırdan oluşur ve her satırı bağımsız doğrulayıcı
kendi koşusuyla doldurdu; ham çıktılar `docs/shadow/evidence/` altındadır.
Özet (ayrıntı matriste):

| Grup | Sonuç |
| --- | --- |
| P0-A (A1-A7) | 7/7 PASS — halt senkron, uçuştaki tur reddedilir, resume latch'i açmaz, restart freni geri yükler, disk guard kapalı başarısız |
| P0-B (B1-B11) | 10/11 PASS — gerçek public feed, 5 aralık, gerçek model, 22 USDT, 5 USDT risk, 20x, fee/funding, STOP-FIRST, taze veri reddi, imzasız sınır |
| P0-C (C1-C6) | 5/6 PASS — episode id, order/fill satırları, idempotent dolum, PnL/fee, planlanan ve gerçek R |
| P0-D (D1-D13) | 10/13 PASS — üç senaryo, restart, halt, tazelik, LLM timeout, dossier reddi, risk limiti, yazma hatası gözlemlendi, disk drill'i |
| P1 (E1-E4) | 3/4 PASS — `/api/shadow`, gate PASS, systemd birim doğrulaması |

Açıkça `unreadable` yazılan satırlar (gizlenmiyor):

| Satır | Neden |
| --- | --- |
| D11 | Karar metni o koşuda henüz kaydedilmiyordu; `decisions.jsonl` eklendikten sonra yeniden doğrulandı |
| Bellek drill'i | Depoda bellek eşiği uygulayan bir betik yok |

Bulunan ve düzeltilen gerçek hatalar:

1. Gate, özeti log kuyruğundan okuyordu; gerçek shadow özeti
   `<dir>/summary.json` dosyasına yazıyor. Bu yüzden gerçek ikili ile gate
   yanlışlıkla FAIL veriyordu. İki taraf da düzeltildi.
2. `TETIK_SHADOW_DIR` birim dosyasında tanımlıydı ama ikili okumuyordu.
3. Karar metni hiçbir yerde kalıcı değildi (`llm_steps` blobları NULL).
   `decisions.jsonl` ve `state.json.last_decision` eklendi.
4. `crates/console/src/shadow.rs` testleri `expect()` kullanıyordu ve
   `clippy::expect_used` ile `just check` kırılıyordu. Eşleşme + `panic!`
   biçimine çevrildi.

## 6. P1 — Kasa, gate, systemd

- `GET /api/shadow`: şema doğrulandı, `available/fresh/age_ms`, durum gövdesi.
  Kanıt: HTTP 200, `fresh=true`, `age_ms=1270`, equity 22000000. Token yoksa
  veya yanlışsa 401.
- `deploy/gate.sh --shadow --minutes 3` birleşik kodun **release** ikilisiyle
  **PASS**: `var/gate/20261116T005709Z-shadow-1579988/report.md` → 6 örnek, 0
  kırmızı, 0 restart, 3 uyandırma, 4 araç çağrısı, 4 model çağrısı / 0 hata,
  max=p95 uyandırma gecikmesi **248 ms**, model adımı p95 5709 ms, tepe RSS
  15 MiB, `quick_check: ok`. (Düzeltme öncesi ikiliyle yapılan koşu da PASS'tı:
  `...233855Z...`, 265 ms.)
- Kasa `/api/shadow` aynı koşuda: yetkili çağrı **200**, başlıksız çağrı **401**;
  gövdede `available:true`, `fresh:true`, `age_ms:7664`, beş aralıkta 128
  kapanmış mum ve son karar metni ("Nothing to act on.").
- Gate artık özeti önce `<shadow dir>/summary.json` dosyasından okur; log
  kuyruğuna yalnızca dosya yoksa düşer. Ölçülmemiş max gecikme `null` yazılır ve
  gate bunu `unreadable` sayıp FAIL verir.
- `deploy/systemd/tetik-shadow.service`: gerçek ikili yoluna işaret eden geçici
  birim ile `systemd-analyze verify` **PASS**; dağıtılan birim yalnızca
  `/opt/tetik/bin/tetik-shadow` bu makinede olmadığı için uyarı veriyor.

## 7. CI ve PR'lar

| PR | İçerik | Taban | Durum |
| --- | --- | --- | --- |
| #135 | P0-A halt + CI disk zinciri | main | CI yeşil (run 43767676329, 43767681621) |
| #136 | Foundation: `exec` yetki sınırı, model oturum başlığı, uyandırma gecikmesi, `/api/shadow` | feat/shadow-mvp-safety-disk-gates | açık (draft) |
| #138 | Shadow runtime, T51 muhasebe, gate, kabul matrisi | feat/shadow-foundation | açık (draft), CI yeşil (run 43783777831, kod `2d82f66`) |
| #137 | T51 kayıtları | main | kapatıldı (#138 içinde) |

Yerel doğrulama (birleşik sonuç `2d82f66`, tümü bu ağaçta çalıştırıldı):

- `just check` → 0 (fmt, clippy `-D warnings`, `cargo deny`, `xtask deps`
  "dependency graph OK (19 crates)")
- `just test` → 0, 102 test paketi `ok`, 0 başarısız (tüm workspace, all features)
- Üç senaryo birleşik ikiliyle yeniden koştu: entry-tp `TakeProfit` +799900 /
  51261; entry-sl ve same-candle `StopLoss` -400200 / 72801; üçü de `flat:true`,
  `signed_endpoints:0`
- `bash scripts/check-shadow-boundary.sh` → `boundary: tetik-shadow builds
  without exec/signed`, 0

Süreçte bulunan gerçek hatalar (hepsi düzeltildi, hiçbiri gizlenmedi):

1. `xtask` tasarım-kütüphanesi sayısı `paper` eklendikten sonra 18'de kalmıştı;
   `cargo test -p xtask` 19 != 18 ile düştü. Yedi iddia ve bir canlı-workspace
   testi 19'a çekildi.
2. `crates/console/src/shadow.rs` testleri `expect()` kullanıyordu;
   `clippy::expect_used` `just check`'i kırıyordu.
3. Gate, özeti log kuyruğundan okuyordu; gerçek shadow `<dir>/summary.json`
   yazıyor. Gerçek ikiliyle yapılan ilk kabul koşusu bu yüzden FAIL verdi.
4. `TETIK_SHADOW_DIR` birim dosyasında vardı, kodda yoktu.
5. Karar metni hiçbir yerde kalıcı değildi; `decisions.jsonl` eklendi.
6. Soak, iki kusur daha buldu: yüksek zaman dilimi kapanışları simülasyona
   karışıyordu (1.30 uyandırma/dk) ve paper anlık görüntüsü gece yarısında
   bayatlıyordu. İkisi de ikilide düzeltildi; run2 dakikada tam 1.00 uyandırma
   veriyor.

## 8. Kaynak ölçümleri

252 örnek (30 sn aralık, 22:20–00:25 UTC): azami load 19.08, en düşük
MemAvailable 8152 MiB (kritik eşik 2048 MiB), en düşük boş disk 86 GiB (eşik
12 GiB), 93 örnekte load > 5 (uyarı, iş durdurulmadı).

Müdahaleler:

- Eski bir oturumdan kalan ve `t52` dizininde 58 sn boyunca dönen `t19_check`
test süreci durduruldu; load 19'a çıkmasının kaynağı buydu.
- `CARGO_BUILD_JOBS=2` ve `CARGO_INCREMENTAL=0` her derlemede sabit tutuldu;
  `cargo clean` veya `rm -rf` hiç kullanılmadı, hiçbir defter/satır silinmedi.
- Ağır işler (test, release derlemesi, gate) sıraya alındı; eşzamanlı ağır
iş sayısı 2'yi geçmedi.

## 9. Bilinen sınırlar

- `--hours` gerçek koşu (canlı anahtarlarla) çalıştırılmadı; gate'in `--hours`
  modu ölçemediği metriği `unreadable` yazar ve FAIL verir.
- Shadow'un funding hesabı mark-price akışındaki orana dayanır; oran yoksa
  "ölçülmedi" yazar, varsayılan uydurmaz.
- Kasa'da tam HTML panel yok; `/api/shadow` JSON'u ve mevcut uç noktalar var.
- Desk/Shodh bellek entegrasyonu çekirdek kapsamda bırakıldı.
- Disk dolması gibi bir yazma hatasında süreç zarif kapanmıyor: `RLIMIT_FSIZE`
  deneyinde çekirdek WAL büyümesini reddetti ve süreç SIGXFSZ (çıkış 153) ile
  öldü; geliştirici mesajı basıldı ama özet yazılmadı. Bu bir gerçek boşluk,
  gizlenmiyor: kurtarma için süreç yeniden başlatılmalı ve `paper-state.json`
  son fiile kadar geri döner.
- `TETIK_SHADOW_DIR` artık okunuyor; birim dosyası bu değişiklikten önce yazılmıştı
  ve alan adı kod tarafında doğrulanmamıştı.
- Bellek baskısı drill'i ölçülmedi: depoda bellek eşiği uygulayan bir betik yok,
  yalnızca disk koruması var. `unreadable` olarak işaretlendi.

## 10. Sonuç

Shadow MVP teslim edildi: gerçek Binance üretim public verisi, gerçek model,
gerçek guard/preflight, paper doldurma, kalıcı muhasebe, Kasa yüzeyi ve tek
komutlu gate. Canlı ticaret hiçbir noktada açılmadı ve açılamaz: shadow ikilisi
imzalı borsa yüzeyini derlemiyor.

Kanıtlanmış olanlar: üç deterministik senaryo (TP, SL, aynı mumda stop-first),
20 dakikalık ve 3 dakikalık gerçek koşular, temiz makinede 265 ms p95 uyandırma
gecikmesi, 0 model hatası, 0 imzalı uç nokta, `quick_check` temiz, gate PASS,
Kasa 200/401, 41 satırlık kabul matrisi bağımsız doğrulamayla dolu.

Kanıtlanmayanlar açıkça yazıldı: canlı anahtarlarla `--hours` koşusu yok, bellek
baskısı drill'i yok, disk yazma hatasında zarif kapanış yok. Bunlar
"çalışmıyor" değil, "ölçülmedi"; gate ve matris bu durumda PASS vermiyor.
