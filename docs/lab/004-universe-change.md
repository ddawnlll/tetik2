# Experiment 004 - planned items, 10 and 20 symbols

Made on 2026-12-23, before any outcome of the new universe exists and without reading an old one.
The new universe also drops commodity, stock and index contracts and allows five missing days (ADR 0016).

| | 10 symbols | 20 symbols |
| --- | --- | --- |
| episode digest | f31bd46f7a0a625e720f48d6a4e593edef2cb7567e6ecc7eb483ac99162c5fc5 | 98d158d4c6271aedbb83de84512fb9aae63dcf8369a19817169cc0858fa7b840 |
| candidates with enough items (upper bound) | 18 of 72 | 28 of 72 |

## Armed signals

| setup | timeframe | split | 10 symbols | 20 symbols |
| --- | --- | --- | --- | --- |
| sweep_reversal | 1h | discovery | 262 | 507 |
| sweep_reversal | 1h | embargo | 1 | 2 |
| sweep_reversal | 1h | holdout | 33 | 90 |
| sweep_reversal | 4h | discovery | 14 | 31 |
| sweep_reversal | 4h | holdout | 1 | 7 |
| target_first_fvg | 1h | discovery | 2315 | 4711 |
| target_first_fvg | 1h | embargo | 11 | 21 |
| target_first_fvg | 1h | holdout | 561 | 1090 |
| target_first_fvg | 4h | discovery | 307 | 624 |
| target_first_fvg | 4h | embargo | 1 | 3 |
| target_first_fvg | 4h | holdout | 81 | 158 |

## Planned items, discovery split

Upper bounds: every armed signal is assumed to fill. The minimum is 50 in-items and 200 out-items.
"take" and "skip" of a condition have the same items, so each line stands for two candidates.

| setup | timeframe | condition | in, 10 | in, 20 | out, 10 | out, 20 | enough, 10 | enough, 20 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| sweep_reversal | 1h | band_edge | 31 | 63 | 215 | 369 | no | yes |
| sweep_reversal | 1h | btc_aligned | 145 | 256 | 86 | 171 | no | no |
| sweep_reversal | 1h | funding_extreme | 49 | 81 | 196 | 353 | no | yes |
| sweep_reversal | 1h | htf_aligned | 94 | 169 | 149 | 274 | no | yes |
| sweep_reversal | 1h | ny_ldn_hours | 163 | 278 | 81 | 163 | no | no |
| sweep_reversal | 1h | regime_range | 13 | 34 | 227 | 391 | no | no |
| sweep_reversal | 1h | regime_trend | 6 | 13 | 235 | 404 | no | no |
| sweep_reversal | 1h | rr_ge_2 | 119 | 222 | 129 | 234 | no | yes |
| sweep_reversal | 1h | vol_high | 92 | 170 | 152 | 250 | no | yes |
| sweep_reversal | 4h | band_edge | 0 | 6 | 14 | 23 | no | no |
| sweep_reversal | 4h | btc_aligned | 6 | 15 | 7 | 13 | no | no |
| sweep_reversal | 4h | funding_extreme | 1 | 3 | 13 | 26 | no | no |
| sweep_reversal | 4h | htf_aligned | 4 | 10 | 10 | 19 | no | no |
| sweep_reversal | 4h | ny_ldn_hours | 8 | 17 | 6 | 13 | no | no |
| sweep_reversal | 4h | regime_range | 2 | 4 | 12 | 25 | no | no |
| sweep_reversal | 4h | regime_trend | 0 | 0 | 14 | 29 | no | no |
| sweep_reversal | 4h | rr_ge_2 | 4 | 6 | 10 | 24 | no | no |
| sweep_reversal | 4h | vol_high | 6 | 11 | 8 | 17 | no | no |
| target_first_fvg | 1h | band_edge | 131 | 238 | 934 | 1295 | yes | yes |
| target_first_fvg | 1h | btc_aligned | 566 | 858 | 496 | 779 | yes | yes |
| target_first_fvg | 1h | funding_extreme | 270 | 439 | 854 | 1211 | yes | yes |
| target_first_fvg | 1h | htf_aligned | 499 | 804 | 750 | 1055 | yes | yes |
| target_first_fvg | 1h | ny_ldn_hours | 692 | 985 | 451 | 697 | yes | yes |
| target_first_fvg | 1h | regime_range | 105 | 163 | 942 | 1304 | yes | yes |
| target_first_fvg | 1h | regime_trend | 98 | 185 | 940 | 1289 | yes | yes |
| target_first_fvg | 1h | rr_ge_2 | 606 | 917 | 659 | 956 | yes | yes |
| target_first_fvg | 1h | vol_high | 628 | 891 | 549 | 802 | yes | yes |
| target_first_fvg | 4h | band_edge | 28 | 42 | 130 | 187 | no | no |
| target_first_fvg | 4h | btc_aligned | 78 | 132 | 71 | 113 | no | no |
| target_first_fvg | 4h | funding_extreme | 41 | 64 | 124 | 179 | no | no |
| target_first_fvg | 4h | htf_aligned | 75 | 126 | 101 | 146 | no | no |
| target_first_fvg | 4h | ny_ldn_hours | 68 | 108 | 93 | 138 | no | no |
| target_first_fvg | 4h | regime_range | 9 | 14 | 135 | 194 | no | no |
| target_first_fvg | 4h | regime_trend | 24 | 48 | 132 | 186 | no | no |
| target_first_fvg | 4h | rr_ge_2 | 50 | 91 | 119 | 168 | no | no |
| target_first_fvg | 4h | vol_high | 91 | 138 | 73 | 114 | no | no |
