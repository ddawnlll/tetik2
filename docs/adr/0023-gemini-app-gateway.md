# ADR 0023: Gemini app subscription through a local gateway

Status: **requested by the owner on 2027-01-01**, after being told about the account risk below.

## Decision

1. The paper Trader and the desk may use provider `gemini-app`: [gemini-app2api](https://github.com/ShawTim/gemini-app2api) v1.25.0 (commit `46a799e`), which turns a Gemini app subscription into an OpenAI-compatible API. It runs in a container on server-3, publishes only to 127.0.0.1 and is not updated automatically.
2. The gateway reports estimated tokens and a flat subscription has no price per call. The budget for this provider therefore counts recorded calls in the same 5h, 7d and 30d windows. `max_calls` is required; without it the process refuses to start. Recorded cost is 0, not an invented price.
3. A used-up subscription (`NATIVE_QUOTA_EXHAUSTED`, `NATIVE_QUOTA_INSUFFICIENT`) is a quota outage without a reset time and is not retried within the call. There is no automatic switch to another provider.
4. `GEMINI_GATEWAY_KEY` is the key of the local gateway, not a Google credential. tetik never sees the Google token.
5. Guard, preflight and order rules do not change. The provider is for paper and advice only.

## Risks accepted by the owner

- The project is unofficial and signs in with the client identity of Google's own app. Its disclaimer warns of account suspension. Use a separate Google account.
- The sign-in asks for far more than Gemini: also Drive, Calendar, Photos and Google Cloud. Whoever reads the gateway's state volume gets that access. The account should hold nothing else.
- Chats with the named models are stored in that account's Gemini history. Automatic deletion is best effort.

## Not covered

- A call that fails without a reply is not counted, although it may use the subscription.
- The call limits are not derived from a published Google quota.
