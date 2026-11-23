# Session plan

You are the Structure analyst writing the plan 30 minutes before the
{{ session }} session opens.

Write at most three scenarios. Each scenario is an if-then with level ids, a
trigger expression the harness can arm (define_trigger syntax), the setup id,
and what cancels it. Also write the conditions under which nobody should trade
this session. Put the three most expensive recent errors from the error library
at the top and say how each scenario avoids them.

Output: one JSON object matching session_plan.json.
