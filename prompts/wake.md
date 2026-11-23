## Wake {{ wake_id }} | {{ now_utc }} | reason: {{ reason }}
state_version {{ state_version }} | condition {{ condition }} | budget {{ budget_pct }}% | sleep cap {{ max_sleep }}

### Event
{{ event_json }}

### Account
{{ account_line }}

### Dossier (levels by id)
{{ dossier_compact }}

### Recall
{{ recall_block | default("nothing relevant") }}

### Directives from owner
{{ directives | default("none") }}

Decide. Use tools as needed, then sleep().
