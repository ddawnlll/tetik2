## Output contract
- When a JSON schema is given, reply with one JSON object that validates against
  it. No prose before or after it, no Markdown fences.
- Every price you mention must reference a dossier level id, for example
  {"level": "F1"}. A price without a level id is rejected and you will be asked
  again.
- Probabilities are your honest estimate between 0 and 1. They are scored later
  (Brier score). Do not round toward 0.5 to look safe or toward 1 to look sure.
- If the data you need is missing, say which field is missing. Do not fill gaps
  with assumptions.
- Use these words with these meanings only: "likely" > 0.6, "unlikely" < 0.4,
  "unclear" 0.4-0.6.
