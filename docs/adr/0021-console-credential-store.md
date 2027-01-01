# ADR 0021: The console stores API keys in private files

Status: **requested by the owner on 2026-12-31.** It replaces the earlier rule that the web page never accepts Binance API keys. Numbers 0017 to 0020 are used on `main`.

## Decision

1. `tetik console --secrets-dir DIR` turns on a setup window. Without the flag, `/api/setup` answers 404 and the page offers no key field.
2. The directory is an approved secret store in the sense of rule 5 in `AGENTS.md`. It must belong to the console user with mode 0700. The files have mode 0600 and are replaced atomically.
3. Model keys go to `model.env` and Binance demo keys to `binance-demo.env`. The files are separate so that a paper or shadow unit loads only the first one (rule 4).
4. Only fixed names can be written: `OPENCODE_GO_API_KEY`, `GEMINI_GATEWAY_KEY` (ADR 0023), `DEEPSEEK_API_KEY`, `CLIPROXY_API_KEY`, `TETIK_DEMO_API_KEY` and `TETIK_DEMO_API_SECRET`. The client sends an entry id, never a variable or file name. Values may contain only letters, digits and `-_.:/+=`, so a value cannot add a second variable.
5. There is no entry for live Binance keys. Live trading stays disabled.
6. The API returns whether a key exists, its last four characters when it has at least 20, and the time of the last change of its file. It never returns a value. Values are not logged and not written to the ledger.
7. A file with other permissions, a symbolic link or an unknown line makes the store unusable (503). The console does not repair or overwrite it.

## Consequences

- Every console session can replace or delete keys, but cannot read them. The bind stays on loopback; remote access needs HTTPS.
- The console does not test a key and does not restart a process. A running process reads a new key only after a restart.
- `binance-demo.env` does not set `BINANCE_ENV`. Demo commands still need the owner to set it.
