Current objective: {{.Objective}}

{{if .Roles}}Specialist roles available to coordinate (delegate only to these roles):
{{.Roles}}

{{end}}Begin coordinating this objective using the workflow and handoff contract in your system prompt:
- Inspect read-only if needed, then plan briefly and delegate implementation to specialist roles with self-contained briefs (goal, exact file paths and findings, scope/constraints, deliverables, verification criteria).
- End your turn after `delegate`/`rework` — results arrive in your next turn. Use `ask_user` only if a requirement is genuinely blocking.
