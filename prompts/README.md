# Prompts

Every LLM-facing text lives here. Rust contains no prompt text: the loader only
knows file names, variable names and the assembly order below.

The text is English. The trader prompt tells the model to answer the owner in
Turkish; those owner-facing strings come from `i18n/tr.toml`, not from here.

## Which files are templates

[`templates.toml`](templates.toml) is the marker. Only files listed there are
compiled as minijinja templates. Every other prompt file in this tree is loaded
and hashed but never parsed, so documentation such as this file may show
`{% ... %}` examples freely and a new plain-markdown note never breaks a load.

A listed file must exist, must be in the loader's required-file list, and must
declare exactly the variables in its contract. A template that is not listed
fails to load, and so does a listed file that does not exist.

`templates.toml` is loader metadata, not prompt material: it is checked on every
load but is not part of the prompt set, so it does not change the set hash.

## Template language

Templates use [minijinja](https://github.com/mitsuhiko/minijinja), a Jinja2
subset.

- `{{ name }}` substitutes a variable.
- `{{ name | default("none") }}` substitutes a fallback when the caller omits it.
- `{% include "shared/house_rules.md" %}` inserts a fragment. Include paths are
  relative to this directory and use `/` on every platform.
- Undefined variables are an error. The loader sets strict undefined behaviour,
  so a typo in a template fails at startup instead of reaching the model.
- No template may use loops over unbounded data, filters that read the network,
  or any dynamic template loading (`{% extends %}` from a runtime value). The
  prompt set is a closed graph of files on disk.

## Assembly order

The context is built in four blocks. Only block A must be byte-stable for the
provider's prefix cache.

1. **Block A, fixed.** Rendered from `trader.md` plus the two shared fragments,
   followed by the tool schemas. It is rendered once at startup. It carries no
   clock, price, balance or other changing value.
2. **Block B, period.** Playbook, risk policy, active directives and source
   modes. It is rewritten only when one of those changes and at compaction.
3. **Block C, running.** Wake messages, tool calls and results, appended in order.
4. **Block D, tail.** The newest wake message. Once the next wake arrives it
   becomes part of block C.

`tetik-cli prompts-check` renders block A twice and compares the bytes, then
renders every other template with the sample context in `prompts-check`. It
prints every `TODO(owner)` marker in a template with its file and line; those
are expected holes, not failures.

## Variables

| Template | Variables |
| --- | --- |
| `trader.md` | none (block A) |
| `heartbeat.md` | `close_utc`, `close`, `delta`, `tf5`, `regime`, `band_pos`, `position`, `orders`, `new_events` (optional), `condition`, `budget_pct`, `max_sleep` |
| `wake.md` | `wake_id`, `now_utc`, `reason`, `state_version`, `condition`, `budget_pct`, `max_sleep`, `event_json`, `account_line`, `dossier_compact`, `recall_block` (optional), `directives` (optional) |
| `session_plan.md` | `session` |
| `analysts/*.md` | none |
| `reviewer.md` | none |
| `compaction.md` | none |
| `sources/*.md` | none |
| `radar/chief.md` | none |
| `radar/skeptic.md` | none |

The analyst, reviewer, source and radar prompts receive their JSON input as a
message body, so they have no template variables of their own. The radar desk
uses `schemas/radar_verdict.json` for both calls.

## Validation at load

`prompts::Set::load` fails loudly, before the process serves anything, when:

- a required prompt file is missing or an unexpected file is present;
- a marked template is missing or a file with a variable contract is unmarked;
- a template does not parse, or an include points outside this tree;
- a template uses an undeclared variable, or block A has any variable at all;
- a prompt names a schema file that does not exist;
- a `prompts/schemas/*.json` file is not valid JSON Schema 2020-12.

The schema check covers the meta-schema, every `$ref` target inside the same
document, and every schema name that a prompt mentions.

## Hashing

Each file is hashed individually and the set gets one aggregate hash.

- Per file: SHA-256 over the file bytes as stored on disk, lowercase hex.
- Set: build a manifest of `<relative path>\0<file sha-256>\n` for every prompt
  file in sorted path order, then SHA-256 that manifest. `prompts::Set::sha` is
  this value. `templates.toml` is metadata and is not part of the set.
- Ledger rows use the aggregate `prompt_sha` for the step and `file_hashes()` to
  reproduce the exact prompt version from the archive.

A prompt edit is a new version. It may only enter live trading as a challenger
arm, never by rewriting a running session's block A.

## Adding a prompt

1. Add the file under this directory using the existing naming style.
2. Add it to the loader's required-file list so the tree check stays exact.
3. If it is a template, list it in `templates.toml` and give it a variable
   contract; if it has variables, add a row to the table above and a value to
   the `prompts-check` sample context.
4. If it names a schema, add the schema file under `schemas/`.
5. Run `cargo run -p tetik-cli -- prompts-check`.

## Owner holes

Where DESIGN.md does not state a rule, the prompt contains `TODO(owner)`
instead of an invented rule. Those markers are listed in the T24 report and
must be closed by the owner, not by a later coding agent guessing.
