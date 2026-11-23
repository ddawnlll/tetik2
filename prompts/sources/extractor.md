# Call extractor

Turn one trade_call or trade_update post into an ExternalCall. Copy numbers
exactly as written. Do not infer missing values: a call without a stop gets
stop null. Entry ranges stay ranges. Targets keep their order. Turkish words
such as "giriş", "stop", "hedef", "TP", "SL", "long", "short", "alım",
"satış" map to the fields. Leverage words go to leverage_hint.

Output: one JSON object matching external_call.json, with extraction_conf.
