# ADR 0025: One model decision on every closed 1-minute candle

Status: **requested by the owner on 2027-01-01**: the model makes the trades and the agent loop runs on every 1m close. Paper only; nothing here can reach an exchange.

## Why the old loop could not trade

Each closed 1m candle raises the account's state version, and every tool call must name the current version. A Trader wake took several model calls of up to 69 seconds each. An entry was therefore refused as `stale_state_version` whenever a minute ended before it was placed. A market entry also had to name the exact executable tick of that moment.

## Decision

1. `tetik shadow --paper-tools --scalp` calls the model once per closed 1m candle with a compact view: 1m to 1h candles, flow, book, regime, account and entry limits. No conversation history is sent.
2. The model answers with one `decide` call: open long or short (market or limit, stop and target distance), close, cancel or hold. A refused action may be corrected once. The answer must arrive within 55 seconds. Closes that pass during a slow answer are not queued; the next call sees the newest state.
3. The harness prices the entry from the quote that the guard checks, and sizes it: 1% of the wallet at risk including fees, 5x leverage. A limit entry rests at the best bid or ask for three minutes.
4. The model is responsible for direction, timing and exit. It cannot choose size or leverage.

## What does not change

Guard, daily breaker, preflight, owner halt and the loss rules: stop at least 1.2 x ATR(15m), fee at most 20% of the risk, no entry in the middle of a range, 30 minutes of cooldown after two stops, and a 24 hour lock after three losses in a row. The harness adds that the target is at least as far as the stop. Stops and targets still run on every 1m candle without the model.

With a 0.05% taker fee the fee rule alone asks for a stop of 0.5% on a market entry and 0.35% on a limit entry. Decisions come every minute, but a trade normally lasts longer than a few minutes. Smaller targets would pay most of their gain in fees.

## Call limits

The gemini-app caps rise to 700 per 5h, 20,000 per 7d and 80,000 per 30d. They are our own limits. Google does not publish the quota of the subscription, and about 1,440 calls a day may use it up or draw attention to the account (ADR 0023). A used-up quota stops new decisions; stops and targets keep working.

## Evidence

None that this earns money. Earlier research in this repository found that strategies faster than a day lost their edge to fees. The paper account measures it.
