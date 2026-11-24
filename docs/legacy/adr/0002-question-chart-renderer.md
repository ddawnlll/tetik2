# 0002 — Question: chart renderer deviates from the named crate (`plotters`)

**Status:** open question for the owner, recorded while implementing T14
**Card:** T14 (`chart`: deterministic four-panel annotated PNG)
**Date:** 2026-11-14
**Decided by:** coordinator, overnight, without the owner. Reversible.

## What DESIGN.md says

Two places name the plotting library:

- line 111: `| **Chart** (chart) | ... | plotters |`
- line 1195: `| Grafik görüntüsü | plotters (get_chart aracı için PNG) |`

The file list at line ~1566 also names the modules: `chart/src/ lib.rs render.rs layout.rs palette.rs`.

## What was built instead

A hand-rolled renderer in `crates/chart`:

- `raster.rs` — flat RGB buffer, integer primitives (Bresenham line, rect, dashed line, bar), `png` encoder with no metadata chunks.
- `font.rs` — a 3x5 bitmap face covering `A-Z 0-9 - . : / space`.
- `layout.rs`, `palette.rs`, `render.rs` — the module names the design lists are kept.

Dependencies added: `png 0.17`, `sha2` (already in the tree).

## Why

The card's acceptance criterion is `Same input -> same SHA-256 of PNG`, and replay records the hash. `plotters` renders text through a font stack (`font-kit`/`ttf-parser`, platform font lookup) and draws with anti-aliasing. Byte-for-byte reproducibility then depends on which font files exist on the machine, the font version, and rasterisation rounding. That is a property we cannot test hermetically and would not notice breaking until a replay audit.

The hand-rolled version is ~600 lines including tests, has no C toolchain, adds two already-licensed dependencies, and its determinism is provable by construction: integer coordinates, one fixed palette, one encoder mode.

## Cost of the deviation

- The chart is plainer than `plotters` output: no font smoothing, no automatic axis ticks or price labels, fixed panel order.
- Anything that later wants interactive or scalable charts would need a second renderer; this one is deliberately PNG-square-only.
- If the owner wants `plotters` for visual quality, T14 should be re-opened and this module thrown away rather than extended.

## Question for the owner

Keep the hand-rolled deterministic renderer, or require `plotters` and accept a font-stack dependency in the hash contract?

If the latter, DESIGN.md should also say which font is bundled, because without a bundled font the SHA-256 differs between machines.
