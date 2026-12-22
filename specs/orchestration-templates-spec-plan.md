# Orchestration Templates — Specification and Implementation Plan

**Status:** Proposed; implementation has not started

**Audience:** Implementation agent, reviewers, and QA

**Primary command:** `/orchestrate`

**Required selection marker:** `:template:xyz`

## 1. Executive summary

Add named orchestration templates that select a topology and a complete set of role bindings. Each role can bind a provider, model, thinking level, prompt, tools, context window, and token limits using the existing orchestration configuration model.

The implementation must extend the current configuration → command resolution → runtime construction path. It must not introduce another workflow engine or duplicate provider/model handling in the UI.

The feature includes:

- YAML-configured named templates.
- An optional default template.
- Literal `:template:xyz` command selection.
- An interactive template picker with `+ New template`.
- Full template CRUD under `/config → Orchestrator → Templates`.
- Shared editor and persistence logic between orchestration and `/config`.
- Backward-compatible behavior for configurations without templates.
- Deterministic resume through immutable per-run resolved configuration.
- Deterministic mock regression coverage.
- Real Kimi 3.1 Pro orchestrator and Kimi 3.2 Flash executor validation in both native TUI and WEBUI.

## 2. Current architecture and design boundary

The current implementation already provides:

- `hub`, `fanout`, and `pipeline` topologies.
- Per-role `provider`, `model`, `thinking_level`, prompt, tools, context window, and token settings.
- `OrchestrateCommand` resolution into an effective `config.OrchestratorConfig`.
- `OrchestratorAdapter` construction of the runtime and role agents.
- Role/model/provider/thinking evidence in orchestration event records.
- Interactive selectors shared by native TUI and WEBUI.

The missing layer is named template definition, selection, management, and durable run provenance.

### Design decision

A template is **topology plus role configuration**. It is not a new execution graph, provider abstraction, or workflow language.

Existing pipeline behavior sorts role names. Template maps must not imply YAML insertion order or user-defined stage order. Ordered stages are out of scope and require a separate design.

Pool, retention, and run/activity timeout settings remain global orchestrator settings. Templates must not claim to override them.

## 3. Goals and non-goals

### 3.1 Goals

1. Define templates through the existing YAML configuration cascade.
2. Select a template explicitly or interactively.
3. Configure provider, model, and thinking level independently for every role.
4. Create a template without leaving the orchestration flow.
5. Provide equivalent create, read, update, and delete behavior in `/config`.
6. Preserve all existing behavior when no templates are configured.
7. Never change the active chat session provider or model as a side effect.
8. Keep running and resumed runs independent of later template edits or deletion.
9. Validate the feature in native TUI and WEBUI with real requested Kimi models.
10. Keep selectors, errors, completions, and tests deterministic.

### 3.2 Non-goals

- A new orchestration runtime or topology implementation.
- Ordered pipeline stages or a workflow DSL.
- Credentials stored in templates.
- Template-specific pool, retention, or timeout overrides.
- Separate WEBUI product logic for flows already shared with the TUI.
- Silent installation of unknown models.
- Silent provider, model, or thinking-level fallback.
- Automatic migration of legacy role configuration into templates.

## 4. Configuration specification

### 4.1 Schema

Add the following fields to `OrchestratorConfig`:

```go
Templates       map[string]OrchestratorTemplate `yaml:"templates,omitempty" json:"templates,omitempty"`
DefaultTemplate string                          `yaml:"default_template,omitempty" json:"default_template,omitempty"`
```

Add a template type equivalent to:

```go
type OrchestratorTemplate struct {
    Topology string                     `yaml:"topology" json:"topology"`
    Roles    map[string]OrchestratorRole `yaml:"roles" json:"roles"`
}
```

The map key is the template ID. Do not duplicate a mutable name inside the template.

Reuse `OrchestratorRole`; do not create a second role-binding type.

### 4.2 Example

The model IDs below follow existing repository precedent. Their configured IDs, provider IDs, wire names, and thinking support must be verified before live use. In particular, do not assume the Kimi 3.2 Flash ID or wire name.

```yaml
orchestrator:
  default_template: kimi-review

  templates:
    kimi-review:
      topology: hub
      roles:
        orchestrator:
          provider: kimi
          model: k3-1-pro
          thinking_level: xhigh
          prompt: |
            Coordinate the task, delegate implementation to worker,
            and synthesize the completed result.

        worker:
          provider: kimi
          model: k3-2-flash
          thinking_level: xhigh
          allowed_tools:
            - read
            - write
            - edit
            - bash

        reviewer:
          provider: kimi
          model: k3-1-pro
          thinking_level: high
          prompt: |
            Review the artifact and report concrete correctness findings.

  # Existing global operational settings remain unchanged.
  pool: {}
  defaults: {}
  retention: {}
```

No API key, token, password, or provider secret may appear in a template or run snapshot.

### 4.3 Template IDs

Template IDs must:

- Contain 1–64 characters.
- Start with an ASCII letter or digit.
- Contain only ASCII letters, digits, `.`, `_`, and `-` thereafter.
- Be case-sensitive.
- Reject surrounding or embedded whitespace.
- Reject `:`, `/`, and `\\`.
- Reject empty IDs, `.`, and `..`.

Recommended validation expression:

```text
^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$
```

The wizard may trim accidental surrounding whitespace before applying these rules. It must not silently normalize case or merge two IDs.

### 4.4 Role requirements

For a template saved through the UI or selected for a new run:

- Topology must be valid for the existing orchestrator.
- Existing topology-specific role requirements continue to apply.
- Every role name must be nonempty and valid under existing role rules.
- Every role must resolve to a known provider/model pair.
- Provider and model must be selected atomically.
- Thinking level must use the existing vocabulary: `off`, `minimal`, `low`, `medium`, `high`, or `xhigh`.
- Missing or unresolved bindings must produce an actionable error; they must not fall back to the active session model.
- Optional prompt, tools, context window, and token settings retain existing semantics.

The strict save/selection checks coexist with loader healing. If stale catalog references are sanitized, an incomplete template may remain visible for repair but cannot be run until valid.

## 5. Cascade and persistence semantics

### 5.1 Template merge behavior

Template merge behavior must be explicit rather than inherited accidentally from generic map merging.

Given the cascade:

```text
embedded → home → project → local → environment → flags
```

apply these rules:

1. Templates with different IDs merge into the catalog.
2. A template with the same ID in a higher-precedence layer replaces the entire lower-precedence template.
3. Replacement includes topology and the complete role map.
4. Missing roles must not be inherited from a lower-precedence template of the same ID.
5. All role maps, tool slices, prompts, and nested values must be deep-copied.
6. `default_template` uses normal scalar last-write-wins behavior.
7. Existing legacy role, pool, defaults, and retention merge behavior remains unchanged.

Whole-template replacement prevents a higher-precedence topology change from accidentally retaining incompatible lower-precedence roles.

### 5.2 CRUD writes

Reuse the existing orchestrator section writer and YAML preservation mechanisms.

Every create, update, or delete must:

1. Deep-copy the current candidate configuration.
2. Mutate only the copy.
3. Validate the complete candidate.
4. Save once through the existing writer.
5. Update visible state only after persistence succeeds.

Cancellation must not call the writer.

Deleting the default template must clear or deliberately reassign `default_template` in the same candidate and save.

Template IDs are immutable during editing. Renaming is represented by creating a new ID and deleting the old one, avoiding ambiguous references.

CRUD continues to use the existing home-config save location unless the surrounding configuration UI already offers layer selection. If a higher-precedence project or local layer still overrides an operation, the UI must not falsely report that the effective template was changed or removed.

## 6. Command specification

### 6.1 Names

Preserve `/orchestrate` and `/orch`.

Register `/orchestration` as an additional alias for the requested product terminology. Do not rename or remove existing names.

### 6.2 Required forms

The following forms must work:

```text
/orchestrate :template:xyz
/orchestrate new :template:xyz
/orchestrate new template:xyz
/orchestration :template:xyz
```

The first two forms select `xyz` and continue through the new-run objective flow. The key/value form follows existing orchestrate argument conventions.

An explicit topology remains supported:

```text
/orchestrate new :template:xyz topology:fanout
```

The explicit run topology overrides the template topology for that run only.

### 6.3 Parser changes

Update `core/commands/orchestrate_input.go`:

- Add `Template` to `OrchestrateInput`.
- Add `template` to `orchestrateKnownKeys["new"]`.
- Recognize standalone literal `:template:xyz` as new-run template selection.
- Recognize `template:xyz` as the key/value convenience form.
- Preserve existing topology, name, goal, objective, list, status, and resume parsing.
- Treat the marker only as a standalone option token, never as text embedded in an objective.
- Reject empty IDs.
- Reject duplicate or conflicting template arguments.
- Reject malformed markers with missing or extra components.
- Reject template arguments on `resume`, `list`, `status`, and other non-new-run subcommands.
- Return an unknown-template error that lists available IDs in sorted order where practical.

Do not change the global slash router's colon-splitting behavior. Handle this syntax locally in orchestrate parsing and completion.

### 6.4 Completion and help

Completion must offer:

- The literal `:template:` form.
- `template:` for the `new` subcommand.
- Sorted configured template IDs.

Usage and long help must show literal examples and explain that selection does not change the active session model.

## 7. Selection and resolution specification

### 7.1 Selection matrix

| Invocation | Templates | Default | Required behavior |
|---|---:|---:|---|
| Explicit template argument | Any | Any | Use the named template or fail clearly |
| Interactive new run without template | Any | Any | Show the template picker |
| Noninteractive new run without template | None | None | Preserve current legacy behavior |
| Noninteractive new run without template | One or more | Set | Use `default_template` |
| Noninteractive new run without template | One or more | Unset | Fail with an explicit selection error |

Never implicitly select a random, first, or alphabetically first map entry.

An invalid configured default must produce a configuration error, not legacy fallback.

### 7.2 Interactive picker

The new-run picker must contain:

- Template IDs sorted lexicographically.
- The configured default marked as `default` and initially highlighted when present.
- `Legacy roles / active model`.
- `+ New template`.
- Back/cancel behavior consistent with existing menus.

Template details must show topology and sorted role bindings, for example:

```text
hub
orchestrator  kimi/k3-1-pro   xhigh
worker        kimi/k3-2-flash xhigh
reviewer      kimi/k3-1-pro   high
```

Selecting `+ New template` must:

1. Open the shared creation wizard.
2. Build and validate a complete draft.
3. Save only on explicit confirmation.
4. Return to the picker after success.
5. Preselect the newly created template.
6. Start a run only after the user selects a configuration and supplies a valid objective.

Canceling creation must return without creating a run or partial template.

### 7.3 Resolver

Implement one pure resolution path, preferably in a focused file such as:

```text
core/commands/orchestrate_template.go
```

If picker code would exceed complexity limits, separate pure resolution from interactive code.

The resolver should return:

- A deep-copied effective `config.OrchestratorConfig`.
- Template source: template or legacy.
- Selected template name, if any.
- Snapshot schema version.
- A deterministic digest of the resolved execution configuration.

It must not construct agents or mutate global state.

### 7.4 Precedence

For a selected template, topology precedence is:

```text
explicit run topology override
    → selected template topology
    → existing legacy default topology
```

Role definitions come from the selected template.

Without a selected template:

- Use existing `orchestrator.roles`.
- Preserve active-model orchestrator/coder/reviewer synthesis when legacy roles are empty.
- Preserve all existing no-template behavior.

Global pool, retention, and timeout values remain global. They are not inherited from or replaced by a template.

The resolved configuration passed to the runtime must not alias the live template catalog. The persisted resolved copy should omit the full template catalog and default-template field to avoid recursive, irrelevant snapshot growth.

### 7.5 Session isolation

Template selection and execution must never:

- Change `ActiveModel`.
- Change the active chat provider.
- Rewrite legacy `orchestrator.roles`.
- Mutate `ctx.Config` or any nested role map.
- Modify an existing run when a template is edited.

## 8. `/config` CRUD specification

Add:

```text
/config → Orchestrator → Templates
```

Required operations:

- List templates in sorted order.
- View topology and complete role details.
- Create a template.
- Edit topology.
- Add, edit, and remove roles.
- Select provider and model.
- Select thinking level.
- Edit existing optional role instructions and tools.
- Set or clear the default template.
- Delete with confirmation.

### 8.1 Shared editor

The `/config` manager and orchestration's `+ New template` action must use the same:

- Draft type.
- Validation functions.
- Editor wizard.
- Persistence helpers.

A completion callback may return orchestration to its picker after saving. Do not maintain separate orchestration-only and config-only creation implementations.

Split implementation into a focused file such as `config_orchestrator_templates.go` if needed to satisfy complexity budgets.

### 8.2 Model and thinking selection

Reuse `selectModelPageFull` from `core/commands/config_models.go` so provider and model are returned atomically.

Reuse the thinking-picker pattern from `core/commands/config_teams.go`, based on `internal.AllThinkingLevels()`.

Do not independently free-text provider and model.

Do not silently call `upsertModelConfig` for an unknown model. If a requested model is absent:

- Preserve the current template draft.
- Explain that the model must first be configured under Models.
- Either return to the draft or enter an explicit existing model-setup flow.

No cancellation or failed model lookup may save a partial role.

## 9. Run provenance and deterministic resume

### 9.1 Problem

Current resume behavior uses current orchestrator configuration plus snapshot topology. Editing or deleting a selected template could therefore change provider, model, thinking, prompt, tools, or limits for an unfinished run.

That behavior is unacceptable for template-based runs.

### 9.2 Required snapshot data

Persist with every new run:

- Configuration source: template or legacy.
- Template name when applicable.
- Snapshot schema version, initially `1`.
- SHA-256 digest of canonical resolved execution configuration.
- Deep copy of the resolved orchestrator configuration.

The digest must use a canonical JSON representation so map iteration order cannot change it.

The snapshot contains provider/model IDs and role configuration only. It must never contain provider credentials.

### 9.3 Recording

Extend the existing run-start/snapshot event path rather than creating a parallel persistence format.

Relevant files:

- `core/orchestrator/runtime.go`
- `core/orchestrator/run_snapshot.go`
- `core/orchestrator/runtime_record.go`

Requirements:

- Keep new JSON fields optional for backward-compatible decoding.
- Ensure snapshot reconstruction replays all new fields.
- Persist the resolved snapshot before provider/model execution begins.
- Abort startup if required run-state persistence fails; do not start an unrecoverable run.
- Keep dependency direction clean. If importing `config` into `core/orchestrator` creates a cycle, use a dedicated snapshot DTO and convert at the command/app boundary.

### 9.4 Resume behavior

For runs with resolved snapshot data:

- Restore topology and role definitions from the snapshot.
- Restore provider, model, thinking level, prompt, tools, context window, and token limits from the snapshot.
- Do not re-resolve or require the original template.
- Template edits or deletion after the original run must not affect resume.
- A missing or changed current template may be reported as informational provenance only.
- Malformed snapshot data must fail clearly rather than silently use current configuration.
- A deleted model catalog entry may still prevent provider construction, but must produce an explicit error and never active-model fallback.

For old logs without resolved snapshot data:

- Preserve existing current-config resume behavior.
- Continue restoring topology from the old snapshot as currently implemented.

Interactive resume and headless `--orchestrate` resume must share one snapshot-restore helper in `internal/app/headless.go` and the interactive command path.

Pool, retention, and run/activity timeout helpers remain on current global configuration because those controls are not template-scoped. Documentation must distinguish operational settings from snapshotted role execution settings.

## 10. File-specific implementation plan

### Phase 1 — Configuration foundation

Modify:

- `config/config_orchestrator.go`
  - Add template catalog, default template, and template type.
- `config/config_merge.go`
  - Implement per-ID whole-template replacement and deep copies.
- `config/config_validate.go`
  - Generalize role validation with a path prefix.
  - Produce paths such as `orchestrator.templates.kimi-review.roles.worker.thinking_level`.
  - Validate IDs, topology, roles, thinking vocabulary, and default reference.
- `config/config_lookup.go`
  - Extend `ClearModelReferences` to every template role.
- `config/loader_overrides.go`
  - Extend `sanitizeDanglingModelRefs` to template roles with template-specific warnings.
- `config/config_deepcopy.go`
  - Reuse the generic copier unless a concrete defect is found.
  - Add focused nested-template isolation tests regardless.

Reuse `config/loader_edit.go` and `config/loader_yaml.go`; modify them only for a demonstrated template-specific persistence failure.

Tests in this phase must cover YAML round trips, merge behavior, validation paths, sanitization warnings, deep-copy isolation, and model-reference clearing.

### Phase 2 — Parser and pure resolution

Modify:

- `core/commands/orchestrate_input.go`
  - Add template input, literal marker parsing, key/value parsing, validation, and tests.
- `core/commands/orchestrate.go`
  - Route new runs through the resolver.
  - Preserve the existing path into `Builder.NewRuntime`.
  - Reject template selection for incompatible subcommands.
  - Add the `orchestration` alias in the command's existing registration metadata.

Add focused resolver code rather than increasing `doNew` complexity.

Test selection rules, topology precedence, default handling, active-model synthesis, unknown bindings, config immutability, and deterministic output.

### Phase 3 — Snapshot and resume

Modify:

- `core/orchestrator/runtime.go`
- `core/orchestrator/run_snapshot.go`
- `core/orchestrator/runtime_record.go`
- `internal/app/headless.go`

Add provenance and resolved config to the existing run record and snapshot replay. Share restore logic between interactive and headless resume.

`internal/app/orchestrator_adapter.go` should require little or no production change because it already consumes resolved role configuration. Add adapter tests proving the selected bindings reach `multiagent.AgentConfig` and effective handles.

### Phase 4 — Interactive picker and shared CRUD

Modify or add:

- `core/commands/config_orchestrator.go`
- `core/commands/config_orchestrator_templates.go`
- `core/commands/orchestrate_template.go`
- A separate picker/editor file if required by complexity limits.
- `core/commands/config.go` only if existing back-history integration requires a hook.
- `internal/app/subsystems_assembly.go` only if registration wiring demonstrably requires it; do not add a second registration point.

Reuse:

- `core/commands/config_models.go` for atomic provider/model selection.
- `core/commands/config_teams.go` for the thinking-level selector pattern.
- Existing selector, input, confirmation, and history behavior.

Sort every map-backed selector and error list.

### Phase 5 — Help and documentation

Update:

- `core/commands/help/orchestrate.long.md`
- `docs/ORCHESTRATOR.md`
- `docs/CONFIGURATION.md`

Document:

- YAML schema and a complete example.
- Literal `:template:xyz` syntax.
- `/orchestrate`, `/orch`, and `/orchestration` names.
- Picker and `+ New template` behavior.
- `/config` CRUD and default-template management.
- Selection/default rules.
- Explicit topology precedence.
- Per-template cascade replacement.
- Legacy no-template compatibility.
- Active-session model isolation.
- Global pool/timeout behavior.
- Snapshot resume and old-log fallback.
- Existing lexicographic pipeline role ordering.

### Phase 6 — Deterministic integration tests

Use the existing mock LLM and command/UI harnesses to exercise complete flows before live validation.

Add native PTY and headless WEBUI regression scenarios for picker rendering, creation, selection, cancellation, and role bindings. Do not add separate WEBUI business logic unless a concrete shared-rendering defect is reproduced.

### Phase 7 — Live Kimi validation and final gates

Perform model setup and preflight, run native TUI and WEBUI live scenarios, collect evidence, execute all quality gates, and clean up every owned process.

## 11. Regression test matrix

### 11.1 Configuration unit tests

Table-driven coverage:

- Template YAML round trip.
- Deep merge of distinct template IDs.
- Whole-template replacement for the same ID.
- No accidental role inheritance during same-ID replacement.
- Default-template cascade override.
- Unknown default reference.
- Empty and invalid template IDs.
- Invalid topology and topology-specific role requirements.
- Invalid thinking levels with exact template paths.
- Missing provider/model rejected on save and selection.
- Unknown provider/model rejected without active-model fallback.
- Deep-copy isolation of role maps, prompts, and tool slices.
- Model-reference clearing across multiple templates.
- Dangling-reference sanitization and template-specific warnings.
- Unrelated YAML preserved by create/update/delete.
- Invalid candidate not written.
- Delete clearing default atomically.
- Cancellation causing zero writes.

### 11.2 Parser and completion tests

Cover:

- `:template:xyz`.
- `new :template:xyz`.
- `new template:xyz`.
- `/orchestration` alias.
- Supported argument orders.
- Existing topology/name/goal/objective arguments unchanged.
- Objective text containing template-like text unchanged.
- Empty, malformed, duplicate, and conflicting template arguments.
- Unknown template with sorted available IDs.
- Template arguments rejected for resume/list/status.
- Sorted completions.
- Every existing parser test remains unchanged and passing unless the new feature explicitly adds behavior.

### 11.3 Resolver tests

Cover:

- Explicit topology > template topology > legacy default.
- Template role bindings preserved exactly.
- Legacy behavior with zero templates.
- Active-model role synthesis unchanged.
- Default-template selection for noninteractive calls.
- Ambiguous noninteractive invocation error.
- Interactive invocation always reaches picker when no template is specified.
- No active model, provider, global role, or template catalog mutation.
- Resolved maps and slices do not alias source configuration.
- Global pool/retention/default operational values remain intact.
- Digest stable across map insertion orders.

### 11.4 Picker and CRUD tests

Using scripted selector/input functions:

- Sorted templates and role details.
- Default marker and initial highlight.
- Legacy option.
- `+ New template` visibility even with an empty catalog.
- Creation returns to picker and preselects the new ID.
- Cancel/back creates neither template nor run.
- Create/view/edit/delete/set-default flows.
- Provider/model selection remains atomic.
- Unknown model does not silently create catalog entries.
- Failed save leaves prior state intact.
- Deleting a template used by an existing run does not alter that run.

### 11.5 Runtime and resume tests

Cover:

- Runtime receives selected provider/model/thinking/prompt/tools/limits.
- Run-start record includes provenance and resolved config before agent startup.
- Snapshot replay restores all new fields.
- Current run remains unchanged after template edits.
- Resume uses original bindings after template edit.
- Resume uses original bindings after template deletion.
- Changed or missing current template never replaces snapshot data.
- Old logs retain legacy resume fallback.
- Malformed new snapshots fail explicitly.
- Interactive and headless resume use identical restored config.
- No credentials appear in event records or snapshots.

Every defect discovered during implementation must gain a regression test that fails before the fix and passes afterward.

## 12. Deterministic TUI and WEBUI scenarios

These scenarios use the mock LLM and run quickly enough for regular regression coverage.

### 12.1 Native TUI

Using `e2e/ptydrive`:

1. Start in an isolated temporary project.
2. Open `/config → Orchestrator → Templates`.
3. Create, view, edit, and delete a template through scripted input.
4. Verify cancellation and failed validation do not persist changes.
5. Open the orchestrate picker and verify sorted entries, legacy, and `+ New template`.
6. Exercise literal `/orchestrate :template:xyz` against a mock provider.
7. Assert raw PTY output and on-disk events show the expected role/model/thinking bindings.

### 12.2 WEBUI

Using the existing headless `agent-browser` harness:

1. Start an owned `goa server` on an isolated port.
2. Open the actual orchestrate picker.
3. Assert `+ New template` is visible.
4. Create and select a template through the shared wizard.
5. Complete a mock orchestration.
6. Assert DOM/virtual-terminal output and on-disk event records.
7. Capture screenshots of the picker, role editor, and completed run.

A rendering defect must be reproduced and fixed in the shared component path where possible, not hidden with WEBUI-only command logic.

## 13. Live Kimi validation specification

Mock coverage is additional regression protection and does not replace the explicitly requested live runs.

### 13.1 Model setup and preflight

1. Inspect the configured Kimi provider and model catalog.
2. Verify exact configured IDs and wire model names for:
   - Kimi 3.1 Pro.
   - Kimi 3.2 Flash.
3. Existing precedent suggests `k3-1-pro` with wire name `k3.1-pro`; confirm rather than assume.
4. Verify the Kimi 3.2 Flash entry independently; do not infer `k3-2-flash` or `k3.2-flash` solely from naming precedent.
5. Configure both models using existing model configuration mechanisms. This setup is authorized by the request.
6. Use isolated throwaway project configuration layered over existing auth resolution.
7. Never duplicate credentials into project YAML, source, fixtures, logs, screenshots, or reports.
8. Preflight both models and requested thinking levels with minimal real requests.
9. The live template must use:
   - Orchestrator: Kimi 3.1 Pro, `xhigh`.
   - Worker/executor: Kimi 3.2 Flash, `xhigh`.
   - Reviewer, when included: Kimi 3.1 Pro, `high`.
10. Do not silently substitute another model or downgrade thinking support. An unsupported requested configuration is a reported validation failure.
11. Set the interactive session's active model to a third, different model so accidental fallback is visible.

### 13.2 Live objective

Use a unique temporary project and artifact:

```text
kimi-template-e2e-<unique-token>.txt
```

Required file content:

```text
KIMI_TEMPLATE_OK_<unique-token>
```

The objective must require:

- Exactly one explicit orchestrator `delegate` call to `worker`.
- Only the worker creates the named file.
- Exact file content with the unique token.
- A short orchestrator synthesis after the worker result.

A three-role template may also configure the reviewer to validate schema and role editing. The mandatory live execution assertions concern the orchestrator and worker; reviewer execution is required only if the objective explicitly requests review.

### 13.3 Required evidence for each live run

Assert all of the following:

- `run_finished` exists with `ok=true`.
- Orchestrator `agent_started` records expected provider, configured model, and `xhigh`.
- Worker `agent_started` records expected provider, configured model, and `xhigh`.
- Reviewer records `high` if reviewer execution is part of the objective.
- The resolved run record contains all configured template roles and bindings.
- A complete orchestrator `delegate` tool call targets `worker` exactly once.
- The delegate call completes successfully; a started call alone is insufficient.
- Worker messages/events exist and complete successfully.
- Artifact bytes exactly match the required content.
- No agent crashed.
- No role fell back to the active session model.

Where available, retain both configured model ID and provider wire-model diagnostics to detect incorrect catalog mapping.

### 13.4 Native TUI live scenario

Use a preseeded non-secret template so this scenario focuses on literal selection syntax:

1. Launch Goa through `e2e/ptydrive` in the isolated project.
2. Run `/orchestrate :template:<verified-template-id>`.
3. Supply the unique objective.
4. Capture raw PTY output.
5. Assert rendered orchestrator and worker role/model/thinking evidence.
6. Independently parse `events.jsonl` and verify all required records.
7. Read the artifact and compare exact bytes.

### 13.5 WEBUI live scenario

Use a separate isolated project or template ID to avoid collisions:

1. Start an owned `goa server`.
2. Drive Chromium headless with `agent-browser`.
3. Open the actual template picker.
4. Assert `+ New template` is visible.
5. Create a template through the shared wizard.
6. Select Kimi 3.1 Pro/`xhigh` for orchestrator and Kimi 3.2 Flash/`xhigh` for worker.
7. Save and return to the picker.
8. Select the newly created template and run the unique objective.
9. Assert DOM/virtual-terminal completion evidence.
10. Independently assert event records, delegation, and artifact bytes.
11. Capture picker, configured-role, and completed-run screenshots.

Grant only necessary browser permissions explicitly, emulate focus, and foreground the page before timing-sensitive assertions. Use page-owned key vocabulary only. Do not use headed Chromium or browser clipboard shortcuts.

### 13.6 Live script policy and artifacts

Add explicit opt-in scripts, for example:

```text
e2e/live_kimi_orchestration_tui.sh
e2e/live_kimi_orchestration_webui.sh
```

Do not add credentialed live Kimi runs to the default LM Studio suite. During feature implementation, however, both requested live scripts must actually be run and reported as pass or fail. They must not be silently skipped.

Store sanitized evidence under a unique results directory:

- Raw PTY capture.
- Browser screenshots.
- `results.tsv` with scenario and assertion status.
- Orchestration `events.jsonl` copies.
- Exact artifact output.
- Sanitized provider/model diagnostics.
- Process cleanup results.

A transient or provider failure must be reported with its exact error. It must not be converted into a pass by retrying until an unrelated run succeeds.

## 14. Quality gates

Run focused tests with enforced timeouts during development, then execute:

```bash
go vet ./...
go test -count=1 -race -cover -timeout 30s ./...
gocognit -over 15
gocyclo -over 12
git diff --check
```

Also run the deterministic orchestration and WEBUI regression scenarios plus both live Kimi scenarios.

Do not report a command as passing unless it was executed and its actual output checked. Mark any unexecuted live validation as unverified or failed, never passed.

The working tree already contains an unrelated change in `internal/agentic/provider/models/api.json`. Do not overwrite, revert, or claim ownership of that existing change. If model setup legitimately regenerates the catalog, inspect the resulting diff and preserve any pre-existing user edits.

## 15. Cleanup requirements

Every PTY, server, and browser validation script needs an exit trap covering resources it owns.

At completion:

- Stop owned PTY child processes.
- Close the owned `agent-browser` session and test Chrome profile.
- Stop the owned `goa server` PID.
- Because `goa server` currently ignores SIGINT and SIGTERM, verify with `ps`; use `kill -9` on the owned PID if still alive.
- Verify the PID is gone.
- Verify the owned test port no longer listens.
- Verify no test Chrome process remains for the owned profile.
- Report stopped PIDs, ports, and browser sessions in the final summary.

Do not kill unrelated user servers, terminal sessions, or browser instances.

## 16. Implementation risks and required controls

| Risk | Required control |
|---|---|
| Global colon parsing breaks existing commands | Handle literal marker only in orchestrate parser; regression-test existing parser behavior |
| Map iteration changes picker or pipeline behavior | Sort selectors/errors; document existing lexicographic pipeline semantics |
| Higher-layer config creates hybrid templates | Replace whole template per ID; test same-ID overrides |
| Template edit mutates a running run | Deep-copy resolved config before runtime construction |
| Template deletion breaks resume | Persist and restore resolved run snapshot; test edit and deletion |
| Old run logs fail to decode | Optional snapshot fields and explicit legacy fallback tests |
| Unknown model silently enters catalog | Atomic configured-model picker; no implicit `upsertModelConfig` |
| Wrong Kimi model or thinking level used | Preflight exact IDs/wire names and assert `agent_started` bindings |
| Mock success hides live provider failure | Separate mandatory live TUI and WEBUI scenarios with event/artifact evidence |
| UI cancellation writes partial config | Draft-copy candidate and single validated save |
| Test infrastructure remains running | Owned-PID/browser traps and post-cleanup PID/port verification |
| Complexity regressions in command files | Split pure resolver, picker, editor, and persistence by responsibility |

## 17. Definition of done

The feature is complete only when all items are true:

- [ ] Named YAML templates support topology and complete role bindings.
- [ ] Optional `default_template` behavior is implemented and validated.
- [ ] `/orchestrate :template:xyz` works exactly.
- [ ] `new :template:xyz` and `new template:xyz` work.
- [ ] Existing `/orchestrate` and `/orch` behavior remains available; `/orchestration` aliases the same command.
- [ ] Interactive selection includes sorted templates, legacy/default, and `+ New template`.
- [ ] New-template creation returns to selection without automatically starting a run.
- [ ] `/config` provides full template CRUD through shared editor/store logic.
- [ ] Provider/model selection is atomic and thinking levels are editable per role.
- [ ] Unknown models are never silently installed.
- [ ] Existing configurations without templates retain legacy behavior, including active-model role synthesis.
- [ ] Resolution never mutates active session model or live global configuration.
- [ ] Template edits/deletion cannot alter running or resumed role configuration.
- [ ] Interactive and headless resume share deterministic snapshot restoration.
- [ ] Old run logs retain their legacy resume behavior.
- [ ] Configuration, parser, resolver, CRUD, cancellation, runtime, and resume regression tests pass.
- [ ] Deterministic native TUI and WEBUI scenarios pass.
- [ ] Real Kimi 3.1 Pro orchestrator and Kimi 3.2 Flash worker runs pass in native TUI and WEBUI with event and artifact evidence.
- [ ] Help and documentation describe schema, precedence, CRUD, pipeline ordering, and resume semantics.
- [ ] All quality gates execute successfully.
- [ ] Evidence contains no credentials.
- [ ] Every validation server, PTY child, and browser session is stopped and verified gone.
