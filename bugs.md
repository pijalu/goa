# Bug and feature Tracking

## Guideline
1. Create a detailed fix plan for each bug - the plan must contain test approach and validation steps - execute the plan and validate the fix when all elements are in place.
2. Any issues found must be fixed and the fix plan must be updated accordingly.
3. Issues found during testing must be fixed and the fix plan must be updated accordingly.
4. Each bug should be moved to docs/archive when tested and closed as the associated plan.
5. Use interactive shell/filmstrip to validate the output of the tool - you must verify the actual terminal output.
6. Check code quality with each tool run separately (do not chain them with `;` or `&&`):
- `go vet ./...`
- `staticcheck ./...`
- `gocognit -over 15 .`
- `gocyclo -over 12 .`
- `go test -count=1 -race -cover ./...`
Fix any issues.
! For cognitive and cyclomatic complexity, Pre-existing warnings are acceptable only if they are unrelated to the change and explicitly noted !

At the end of the session - the bug list should be empty, change committed and this file should only contain the guidelines for bug reporting.
If new items are added, restart the process.

Use goals to execute the fix plan - focus on micro tasks goals with new contextto lower context usage - use todos for micro tasks that should share context

Commit at the end of each fix with a clear and descriptive commit message

## Report format
Describe the bug or feature request under `# To fix` below. Keep one section
per item with a short title, the observed behavior, and the expected behavior.

# To fix

## Config menu: show the actual inherited value in "inherit" hints when space allows

Logged and reviewed 2026-12-22. Refactoring and missing abstractions are in
scope (requested): prefer SOLID small primitives and one source of truth over
duplicated label math. Item 2 below promotes Per-model overrides in Compression;
both items touch `core/commands/config_compression*.go` and
`internal/app/config_compression_filmstrip_test.go` — execute sequentially (Item 2
navigation move first gives Item 1 filmstrips a stable direct path), not in
parallel worktrees editing the same lines blindly.

### Observed behavior

In `/config` (and its submenus), unset fields show a bare `"inherit"` hint (the
right-aligned grey `SelectorItem.Description` column) without the value that
will actually be used:

1. Per-model compression editor (`/config` → `Compression` → `Advanced…` →
   `Per-model overrides` → `<model>`), built in `settingCompressionPerModelEdit`
   (`core/commands/config_compression.go:671-705`): 12 field rows (`enabled`,
   `strategy`, `strategies.soft`, `strategies.hard`, `thresholds.soft_percent`,
   `thresholds.trigger_percent`, `thresholds.hard_percent`, `max_tokens`,
   `cache_gate`, `preserve_recent_turns`, `idle_summarize.trigger_percent`,
   `idle_summarize.delay_seconds`) all render `Description: "inherit"` when unset
   via `perModelStrategyLabel`, `perModelPctLabel`, `perModelMaxTokensLabel`,
   `perModelCacheGateLabel`, `perModelEnabledLabel`, `perModelIntInheritLabel`
   (`config_compression.go:786-846`) and `perModelIdleTriggerLabel` /
   `perModelIdleDelayLabel` (`core/commands/config_compression_idle.go:78-90`).
2. Per-model model picker (`settingCompressionPerModel`,
   `config_compression.go:637-641`): models without overrides say
   `"inherits global"`, models with overrides say only `"override set"` (neither
   shows which values apply).
3. Per-model field value pickers: the clear row Label is `"inherit (clear)"` and
   its hint (`Description`) is static prose with no value — `"use the global
   threshold"` (`config_compression.go:308`), `"use the global compression
   strategy"` (`:853`), `"use the global layer strategy"` (`:871`), `"use the
   global cache-gate setting"` (`:892`), `"follow the global flag; a stated
   ceiling still opts in"` (`:835`), `"use the global idle trigger"` / `"use the
   global idle delay"` (`config_compression_idle.go:42,61`). Free-text prompts
   say only `"(empty = inherit)"` (`config_compression.go:727-729`). Also
   `selectPerModelValue` passes `current = ""` to `SelectOption` (`:739`), so the
   `"inherit (clear)"` row never gets a `✓` even when the field is inherited
   (`✓` matches `item.Value == s.currentValue`, `tui/selector.go:749`).
4. Other `/config` surfaces with inherit-style hints:
   - Image generation jail (`imageGenJailDesc`,
     `core/commands/config_imagegen.go:528-540`): returns `"inherit (bash jail
     decides)"` — names the source, not its current state.
   - Teams member detail and pickers (`core/commands/config_teams.go`):
     `openMemberDetail` (`:396-398`) shows `"(none)"` via `orNone` (`:104-109`)
     for unset `Mode` and `Thinking level` (fields that inherit);
     `selectMemberMode` (`:450`) and `selectMemberThinking` (`:470`) use
     `Label: "(inherit)"` with static descriptions `"no mode override"` and
     `"model/role default (§3.6)"`.

### Expected behavior

1. Whenever a settable row's value is inherited rather than overridden, its hint
   shows the actual inherited value:
   - Space allows both value and provenance: `<value> (inherit)` — e.g.
     `Soft threshold   …   60% (inherit)`, `Cache gate   …   on (inherit)`,
     `Soft strategy   …   micro (inherit)`.
   - Space is tighter (full string does not fit in the description budget, but a
     shorter one does): `<value>` alone — e.g. `tool_elision`, `60%`. Never spend a
     narrow budget on the word `inherit` at the expense of cutting the value in
     half (see width mechanics below).
   - Rows with an explicit override keep showing the override's own value label
     (`hybrid`, `60%`, `off (forced)`, etc.), so inherited vs explicitly set to
     the same value stays distinguishable.
2. Per-model `"inherit (clear)"` picker rows keep `Label: "inherit (clear)"`
   (action clarity; existing `pick("inherit (clear)")` and unit tests use it) and
   gain a `Description` stating the concrete inherited value, plus `✓` when the
   field is currently inherited.
3. Free-text per-model prompts (`max_tokens`, `preserve_recent_turns`) include
   the concrete inherited value in the prompt text, e.g. `Max tokens for qwen
   (empty = inherit 65536):` or `empty = inherit auto`, using bare numeric/auto
   tokens (never unparsable `"(default)"` strings).
4. Image generation jail inherit hint shows the live bash jail value, e.g.
   `on (inherit: bash jail)` / `off (inherit: bash jail)` (full) and `on`/`off`
   (compact).
5. Teams member `Mode` and `Thinking level` rows show the role-correct inherited
   value (main vs pool member — different sources, see R3/D3); the `(inherit)`
   choice in those pickers actually clears the override in production and shows
   `✓` while active. `Model` is NOT an inherit field (activation fails on empty
   model) — an empty Model hint says `"required (not set)"`.

### Review (verified code paths, width mechanics, inheritance sources)

#### R1. How selector hints are laid out, and why "if space allow" belongs in `tui`

- `Selector.renderItem` (`tui/selector.go:745-762`) passes `item.Description`
  (or an animation frame when `item.Value == s.animItemValue` and row selected)
  into `layoutItemRow` (`tui/selector.go:800-808`).
- Overlay width: `buildOverlayLayers` calls `ov.comp.Render(w)` with full
  terminal width (`tui/tui_scene.go:349-350`; `OverlayOptions.Width` is not used
  there). `Selector.renderLocked` clamps width to `[30, 120]`
  (`selectorMinWidth = 30`, `selectorMaxWidth = 120`, `tui/selector.go:596-611`).
  So a 200-column terminal still gets a 120-column selector box.
- Row budget: `lw = visibleWidth(label)`; if `desc == ""` or
  `lw + selectorDescGap(2) + selectorDescMinWidth(12) > width`, description is
  omitted and only the label is shown. Otherwise description budget is
  `avail = width - lw - 2`, and `truncateToWidth(desc, avail, "…")` truncates the
  END (`tui/utils.go:42-57` cuts tail then appends `…`).
- Concrete numbers for `settingCompressionPerModelEdit`: `currentValue` is `""`
  (`config_compression.go:691`) so no row has a `✓`; label cell is `2 + len(Label)`.
  Longest label `"Idle summarize: minimum context %"` (32 cols) gives `lw = 34`, so
  `avail = min(termWidth, 120) - 36`. Terminal 80 → `avail = 44`; terminal 60 →
  `avail = 24`; terminal 50 → `avail = 14` (≥ 12, short value still fits); terminal
  47 → `avail = 11 < 12` (description omitted). `"inherit: tool_elision"` (21 cols)
  truncates to `"inherit: too…"` at `avail = 14`, starving the value; value-first
  `"tool_elision (inherit)"` (22) with compact `"tool_elision"` (12) renders whole
  at `avail = 14`. This is why `<value> (inherit)` + `<value>` compact beats
  `"inherit: <value>"`.
- Why NOT compute width inside `core/commands`: `core.Context`
  (`core/context.go:136-338`) exposes no terminal-width callback (only
  `RenderChat func(width int)`). Adding width plumbing to `core.Context` and
  `internal/app/commandcontext.go` would also force `core/commands` to duplicate
  unexported `tui` constants (`selectorMaxWidth`, `selectorDescGap`,
  `selectorDescMinWidth`), which would drift.
- SOLID choice (Open/Closed): add optional `CompactDescription` to
  `tui.SelectorItem` and let `tui` (which already owns all width constants and
  the animation override) choose between `Description` and `CompactDescription`
  by fit. Zero changes to `core.Context` or host wiring; reusable by compression,
  imagegen, and teams; zero effect on existing items where `CompactDescription`
  is empty.

#### R2. What each per-model compression field ACTUALLY inherits at runtime

Traced through `overlayCompressionForModel`
(`core/agentmanager_lifecycle.go:526-547`), `applyCompressionOverride`
(`core/compression_overlay.go:5-39`), `buildCompressionConfig`
(`core/agentmanager_lifecycle.go:375-430`), `resolveAgenticThresholds`
(`:570-586`), `CompressionEnabledForModel` / `overrideStatesThreshold`
(`config/config_compression_types.go:157-176`), and SDK defaults in
`internal/agentic/compression_thresholds.go:93-119` and
`internal/agentic/agent_compress_elision.go:70-73`. Sub-agents for a model get the
same overlay via `pool.CompressionConfigFor = agentMgr.SubAgentCompressionConfig`
(`internal/app/subsystems_wiring.go:109`, `agent_pool.go:514-516`).

Scalar merge rules use `!= 0` / `!= ""` / `!= nil` (`compression_overlay.go`), NOT
`<= 0` — current `perModelMaxTokensLabel` and `perModelIntInheritLabel` test
`<= 0` (minor drift for negative YAML values).

| Editor field (current row label) | Unset marker | Actual runtime value inherited when unset | Suggested full / compact hint |
|---|---|---|---|
| `enabled` (`Enabled`) | `ov.Enabled == nil` | `cc.CompressionEnabledForModel(modelID)`: global `EnabledValue()` (`true` unless `enabled: false`), EXCEPT global off + this override stating any non-zero threshold (`soft_percent`, `trigger_percent`, `hard_percent`, legacy `threshold_percent`) → implicitly `true` (`config_compression_types.go:157-176`). When model compression is off, proactive thresholds and idle delay are forced off in `buildCompressionConfig:398-407`. | `on (inherit)` / `on` or `off (inherit)` / `off`; global off + ceiling opt-in: full `on (inherit, ceiling opt-in)`, compact `on` |
| `strategy` (label today `"Trigger strategy"`) | `ov.Strategy == ""` | Misleading label: SDK model has soft/hard/(on-)error only — NO trigger layer (`compression_thresholds.go:61-63`). `buildCompressionConfig:412-415` maps `ov.strategy` onto `strategies.Hard` only when `strategies.hard` is empty. Effective hard strategy = `o.Strategies.Hard` → `cc.Strategies.Hard` → `o.Strategy` → `cc.Strategy` → SDK `summarize` (`compression_thresholds.go:114-117`). When `ov.Strategy` is unset, the value it would supply is `(cc.Strategy or cc.Strategies.Hard or summarize)` — show the resolved `HardStrategy` fallback and relabel row so label matches what it edits (archived retry-menu rule: one row = one setting = what it edits). | Value = effective inherited hard strategy (above): e.g. `summarize (inherit)` / `summarize`. Relabel row `"Legacy strategy (hard)"` or `"Strategy (hard fallback)"`; keep `Value: "strategy"` and config key unchanged. |
| `strategies.soft` (`Soft strategy`) | `ov.Strategies.Soft == ""` | `cc.Strategies.Soft` if non-empty, else SDK default `micro` (`compression_thresholds.go:110-113`). | `micro (inherit)` / `micro` (or configured value) |
| `strategies.hard` (`Hard strategy`) | `ov.Strategies.Hard == ""` | `cc.Strategies.Hard` if non-empty, else `cc.Strategy` if non-empty (`buildCompressionConfig:413` fallback), else `summarize`. Global menu `Hard ceiling method` (`compressionItems:57`) uses `layerMethodLabel(cc.Strategies.Hard, "summarize")` and MISSES `cc.Strategy` fallback — shared resolver fixes global row too. | `summarize (inherit)` / `summarize` (or resolved value) |
| `thresholds.soft_percent` (`Soft threshold`) | `ov.Thresholds.SoftPercent == 0` | `cc.Thresholds.SoftPercent` (`>0` → `N%`; `0` or negative disables layer — `compression_thresholds.go:101-103` clamps `soft < 0` to `0`). Use `off` for `0` to avoid `0% (disabled) (inherit)`. | `60% (inherit)` / `60%` or `off (inherit)` / `off` |
| `thresholds.trigger_percent` (label today `"Trigger threshold"`) | `ov.Thresholds.TriggerPercent == 0` | Legacy knob: `resolveAgenticThresholds` (`agentmanager_lifecycle.go:575-580`) folds `t.TriggerPercent` into hard ceiling ONLY when effective `HardPercent == 0` and `legacyTrigger` (`threshold_percent`) is `0`. Global `cc.ThresholdPercent` overrides `ov.legacyTrigger` unless model sets `o.ThresholdPercent` (`compression_overlay.go:15-17`). Also YAML-only per-model `o.ThresholdPercent != 0` is live (counts toward enable opt-in and `legacyTrigger`) yet not shown as override today. Relabel row `"Trigger % (legacy)"`. | When neither per-model percent is set: inherited global trigger value (`cc.Thresholds.TriggerPercent` or `cc.ThresholdPercent` alias via `compressionTriggerValue`, `off` when `0`): e.g. `off (inherit)` / `off` or `55% (inherit)` / `55%`. When `ov.ThresholdPercent != 0`: show it as override (e.g. `55% (legacy alias)`), never claim inherit. |
| `thresholds.hard_percent` (`Hard ceiling`) | `ov.Thresholds.HardPercent == 0` | Proactive hard layer from `cc.Thresholds.HardPercent` (`0` or negative = off). SDK `effectiveHard()` 95 fallback (`compression_thresholds.go:75-82`) is reactive safety net only — do NOT show `0` as `95%`. | `95% (inherit)` / `95%` or `off (inherit)` / `off` |
| `max_tokens` (`Max tokens`) | `ov.MaxTokens <= 0` label (merge uses `!= 0`) | `cc.MaxTokens`; `0` = auto (model runtime context window, `agentmanager_lifecycle.go:375-381`). | `65536 (inherit)` / `65536` or `auto (inherit)` / `auto` |
| `cache_gate` (`Cache gate`) | `ov.CacheGate == ""` | `cc.CacheGate`; runtime `DisableCacheGate = (effective == "off")` (`agentmanager_lifecycle.go:423`), so `""` and `"on"` both mean on. | `on (inherit)` / `on` or `off (inherit)` / `off` |
| `preserve_recent_turns` | `ov.PreserveRecentTurns <= 0` label (merge uses `!= 0`) | `cc.PreserveRecentTurns` if non-zero else `0` → SDK maps `0` to `2` (`agent_compress_elision.go:70-73`). Effective inherited count is `2` when both `0` — show `"2"`, not `"2 (default)"` nested in parens. | `2 (inherit)` / `2` (or `4 (inherit)` / `4`) |
| `idle_summarize.trigger_percent` | `nil` | `cc.IdleSummarize.TriggerPercentValue()` (default `10` when global nil, `config_compression_types.go:86-91`; explicit global `0` stays `0%`). | `10% (inherit)` / `10%` |
| `idle_summarize.delay_seconds` | `nil` | `cc.IdleSummarize.DelaySecondsValue()` (default `240` when global nil, `:94-99`), formatted via `idleSummarizeDelayLabel` (`240s`, `off` when explicit `0`). Keep hint = inherited setting value even if model off (Enabled row already shows model off). | `240s (inherit)` / `240s` or `off (inherit)` / `off` |

Dead YAML key note: `ModelCompressionOverride.Strategies.Trigger`
(`strategies.trigger`) is copied into `ov.strategies.Trigger` by
`applyCompressionOverride` (`compression_overlay.go:30-32`) and merged, but
`agenticLayerStrategies` (`agentmanager_lifecycle.go:479-484`) only maps `Soft`
and `Hard` into `agentic.ContextCompressionConfig.Strategies` — nothing reads
`Strategies.Trigger` downstream. Do NOT add a menu row for a dead field; leave a
code comment noting `strategies.trigger` is legacy/unconsumed.

#### R3. Adjacent defects found during review (in scope — same screens/hints)

- **D1 (High) — Teams `(inherit)` options cannot clear in production.**
  `selectMemberMode` and `selectMemberThinking` (`config_teams.go:450,470`) give
  `(inherit)` `Value: ""`. In the real app, `deliverSelectorEmits`
  (`internal/app/commandcontext.go:172-184`) calls
  `onSelected(selected, selected != "")` and stops the loop when `selected == ""`
  — so pressing Enter on `(inherit)` delivers `ok == false` and hits
  `if !ok { m.back(); return }`. Only unit tests calling fake `sr.onSel("", true)`
  could clear it; existing `TestConfigMenu_MemberThinkingEdit`
  (`core/commands/team_test.go:404-436`) only tests setting `"minimal"`, never
  clearing. `config_compression.go:610-613` already documented the non-empty rule
  (`perModelInheritValue`).
- **D2 (High) — Per-model pickers offer values that fail or mean the opposite, then fail silently.**
  - Threshold picker (`openPerModelCompressionField:723` →
    `percentItemsWithInherit` → `ceilingPercentItems(true)` `:305-319`) offers
    `"0"` labelled `"0% (disabled)"` and `5%..100%`. But `setPerModelLevel`
    (`core/commands/config_cli_setters.go:519-537`) rejects `<10` and `>95` (so
    `5%` and `100%` always fail), and treats `0` as INHERIT (`*dst = 0`; skipped by
    `applyCompressionOverride` `!= 0`) — so `"0% (disabled)"` sets INHERIT, the
    opposite of its label. Meanwhile `-1` (rendered `"disabled"` by
    `perModelPctLabel`, accepted for soft only in setter) is not offered in the
    menu. Config-load validation `validateCompressionLevel`
    (`config/config_validate.go:527-534`) uses a third rule (`0`, `-1`, or
    `5..100` in 5% steps for all three layers). Global `applySet` soft/hard uses
    `setIntRange(..., 0, 100)` (`config_cli_setters.go:56,58`) plus
    `candidate.Validate()`.
  - Soft strategy picker (`layerStrategyItems(true, true)` `:719,868-882`) offers
    all 6 strategies with `_ = soft` dead parameter (`:873`), but
    `setPerModelLayerStrategy` (`config_cli_setters.go:476-487`) rejects
    `selective`/`summarize`/`hybrid` for `strategies.soft` with a stale
    `"soft layer strategy must be zero-LLM"` error — contradicting the global
    all-methods rule (`setLayerStrategy` `:330-341`, `validateLayerStrategies`
    `config/config_validate.go:459-469`, `config_compression.go:88-89` comment,
    and `config_compression_deadrow_test.go:200` asserting
    `Strategies.Soft = summarize (no zero-LLM degradation)`).
  - Silent failure + unconditional navigation: `applyConfigSet`
    (`core/commands/config_cli.go:235-237`) handles `setConfigField` errors via
    `writeFmt` (output dropped from chat for internal commands — comment at
    `:284-288`) and returns `nil` (return contract pinned by
    `TestApplyConfigSet_PerModelRejectsInvalid`,
    `config_compression_test.go:366-392` — do NOT change `applyConfigSet`'s
    returned error contract). Unlike `refuseInvalidCandidate` (`:289-`), it
    does not flash on `setConfigField` error. `m.applySet` discards result
    (`config_tail.go:13`), and both `selectPerModelValue`
    (`config_compression.go:747-748`) and `promptPerModelInput` (`:759-760`) call
    `m.back()` unconditionally. User picks `5%` or `summarize` (soft) → bounced
    back to editor, override unchanged, no visible error.
- **D3 (Medium) — Teams role-specific inheritance is non-trivial and currently mislabelled (`(none)` / `"model/role default"`).** Verified runtime sources:
  - Main member Mode unset: keeps session current major mode
    (`applyMainModeLocked`, `core/team/manager.go:457-470`). Menu already computes
    `m.ctx.CurrentMode().Major` with `cfg.ActiveMajor()` fallback in `showRoot`
    (`core/commands/config.go:172-175`) — reuse that pattern.
  - Pool (non-main) member Mode unset: `MemberConfig`
    (`internal/app/team_adapters.go:239-243`) leaves `AllowedTools` nil, and
    `AgentPool.baseToolsForRole` (`multiagent/agent_pool.go:455-463`) treats
    `len(allowed) == 0` as unrestricted → all pool base tools (no mode tool
    filter). Hint: `"all pool tools (inherit)"` full / `"all pool tools"` compact
    (NOT a mode name).
  - Pool member ThinkingLevel unset: `MemberConfig` uses
    `cfg.TeamMemberThinking(def, rm)` (`team_adapters.go:237`,
    `config/teams.go:540-560`): `m.ThinkingLevel` → (if first reviewer,
    `def.Reviewers()[0]`) `thinking_levels.companion` if non-empty →
    `models[mem.Model].thinking_level` (`modelThinkingLevel`). When still ` ""`
    (`ReasoningEffort` empty), pool `inheritPerModelPolicy` calls
    `p.ReasoningEffortFor(modelID)` = `cfg.ThinkingLevelForModel(modelID)`
    (`subsystems_wiring.go:112-114` → `models[].thinking_level` else
    `thinking_levels.default`), then `inheritGoaExecution` falls back to
    `p.Config.GetReasoningEffort()` = `cfg.GetThinkingLevel("main_agent")`
    (`main_agent` → `thinking_levels.default` → `"medium"`,
    `multiagent/agent_pool.go:512-527`, `config/config_methods.go:15-24,85-90`).
  - Main member ThinkingLevel unset: `applyMainMemberLocked`
    (`core/team/manager.go:446-453`) skips `SetThinkingLevel` and relies on
    `SwitchModel` (`internal/app/team_adapters.go:56-60`: `SetModel` +
    `BuildStreamOptions`) — model's configured thinking level when set,
    otherwise current session thinking level. Use
    `cfg.ThinkingLevelForModel(mem.Model)` when non-empty, else live session
    thinking (`m.ctx.GetThinkingLevel()` when `m.ctx.AgentManager != nil`,
    `core/context.go:801-806`, else `cfg.GetThinkingLevel("main_agent")`).
  - `Model` unset is invalid for BOTH main (`SwitchModel` returns
    `model "" not found in models list`, `team_adapters.go:42-44`) and pool
    (`member %q has no model`, `:224-226`). Do NOT label Model as inherited.
- **D4 (Medium) — Image jail live value can differ from config.**
  `imageGenJail` (`internal/app/imagegen_wiring.go:100-116`) intentionally reads
  live `(*tools.BashTool).Jail` because SOLO autonomy mode flips bash jail at
  runtime without rewriting `cfg.Tools.Bash.Jail`; fallback is
  `liveConfig().Tools.Bash.Jail`. `imageGenJailDesc` (`config_imagegen.go:528`)
  and Sandbox `Bash jail` row/toggle (`config_sandbox.go:45,70`) read only
  `cfg.Tools.Bash.Jail`, so after a SOLO flip both can be stale/inverted. Both
  `core.ToolRegistry` (`core/context.go:41-46`) and `s.toolRegistry` have
  `Get(string) (agentic.Tool, bool)` — one narrow-interface helper in `tools`
  serves both without adapters (DIP).

Explicit non-goals (pre-existing cascade/validation policy questions — record,
do not silently change here):
- `validateThresholdOrder` (`config/config_validate.go:536-540`) checks ordering
  only among non-zero fields stated in the same struct (`o.Thresholds` is not
  merged with global before ordering check). Changing cross-layer validation
  policy is a separate decision.
- `clearPerModelCompression` (`config_compression.go:766-782`) deletes only the
  home-layer key via `DeleteHomeField`; a `per_model` entry in project/local
  config can reappear on reload. Separate cascade-clear semantics.

### Fix plan (SOLID)

Suggested micro-goal decomposition (fresh-context goals per guideline; todos
inside each goal): G1 `tui.CompactDescription` → G2 shared effective compression
resolver in `config` + `core` consumer refactor → G3 shared validation/preview
primitives → G4 per-model editor/picker labels & options (after Item 2 navigation
move) → G5 live bash jail hint + Sandbox row → G6 teams hints + non-empty clear.

1. **`tui`: optional `CompactDescription` on `SelectorItem` (OCP, width logic stays in `tui`).**
   - `tui/selector.go`: add documented `CompactDescription string` field to
     `SelectorItem` next to `Description` (comment: optional shorter form used
     when `Description` exceeds the row's description budget).
   - `sortSelectorItems` (`:144-152`): sanitize `CompactDescription` with
     `sanitizeSelectorText` alongside `Description` (`NewSelector`, `SetItems`,
     `UpdateItems` all call `sortSelectorItems`, verified `:129,202,234`). Leave
     `selectorItemMatches` / `SearchLabel` semantics unchanged.
   - `layoutItemRow` → `layoutItemRow(c selectorColors, label, desc, compact string, width int) string`:
     - keep `if desc == "" || lw+selectorDescGap+selectorDescMinWidth > width` →
       label-only return unchanged;
     - `avail := width - lw - selectorDescGap`;
     - if `visibleWidth(desc) <= avail` → draw `desc` right-aligned (unchanged);
     - if `compact != ""` → draw `truncateToWidth(compact, avail, ellipsisGlyph)`
       right-aligned (whole compact text when it fits — no `…`; value-first
       prefix when even compact is too long);
     - else → draw `truncateToWidth(desc, avail, ellipsisGlyph)` right-aligned
       (existing behavior).
   - `renderItem` (`:753-762`): pass `compact := item.CompactDescription`, and set
     `compact = ""` in the animation-frame branch so frames never get replaced
     by compact text.
   - Update the single existing direct test caller at `tui/selector_test.go:877`
     to pass `""` for `compact` (keep its assertion unchanged).
   - Keep `layoutItemRow` small (~5 branches, gocognit <10, gocyclo <8).

2. **`config`: single effective-compression resolver shared by runtime and menus (SRP, DRY).**
   - New file `config/compression_effective.go` (pure — no `core` or `agentic`
     imports; reuse string strategy constants already in `config`).
   - `EffectiveCompression` struct with resolved fields:
     `Enabled bool`, `EnabledViaCeilingOptIn bool` (`Enabled && !cc.EnabledValue()`
     when `ov.Enabled == nil` and `overrideStatesThreshold(o)`),
     `MaxTokens int`, `SoftPercent int`, `HardPercent int` (proactive layer value,
     `0`/negative = off), `SoftStrategy string` (default `micro`),
     `HardStrategy string` (exact `buildCompressionConfig` fold:
     `(o.Strategies.Hard | cc.Strategies.Hard)` else `(o.Strategy | cc.Strategy)`
     else `summarize` — trace: `ov.strategies.Hard` = `o.Strategies.Hard` or
     `cc.Strategies.Hard`; if empty, `ov.strategy` = `o.Strategy` or `cc.Strategy`;
     if still empty, SDK `summarize`),
     `TriggerPercent int` (merged `thresholds.trigger_percent`),
     `LegacyThresholdPercent int` (`o.ThresholdPercent` if non-zero else
     `cc.ThresholdPercent`), `CacheGate string` (`"on"`/`"off"`, `""`→`"on"`),
     `PreserveRecentTurns int` (effective count with `0`→`2` fold, matching SDK
     elision and existing global row label), `IdleTriggerPercent int`,
     `IdleDelaySeconds int`.
   - Method on `*config.Config` so `Execution.TokenCritical` is in scope if
     needed: `EffectiveCompressionForModel(modelID string) EffectiveCompression`
     (`modelID == ""` = global view; reuse `CompressionEnabledForModel(modelID)`).
   - Refactor `core/agentmanager_lifecycle.go` so `buildCompressionConfig` /
     `overlayCompressionForModel` derive merged fields from this one resolver
     instead of re-folding in parallel (`compressionOverlay` may be populated
     from the resolver to preserve existing overlay test seams). Existing tests
     in `core/agentmanager_compression_test.go` and
     `core/agentmanager_lifecycle_test.go` must keep asserting the real path
     with equal or stronger assertions — never delete/weaken them.
   - Shared short value formatters used by BOTH global and per-model rows
     (`on`/`off` for cache gate & enabled — keep `on (forced)`/`off (forced)`
     for explicit per-model enabled; `N%` or `off` for soft/hard percent hints;
     `auto` or decimal for max tokens; `2` etc. for preserve turns). Point global
     `Hard ceiling method` (`compressionItems:57`) at `eff.HardStrategy` (plain
     strategy or keep `(default)` only when `cc.Strategies.Hard == "" && cc.Strategy == ""`)
     so global display matches what per-model rows inherit.

3. **`config` / `core/commands`: one validation + non-committing preview path (SRP — fixes D2).**
   - In `config_cli_setters.go`: extract pure
     `validatePerModelFieldValue(field, value string) error` (no mutation), called
     first by `applyPerModelField` (setter still validates for CLI callers).
     - `setPerModelLevel`: `value == ""` or `v == 0` → `*dst = 0` (inherit);
       `allowDisable && v == -1` → allowed (soft only, unchanged); otherwise
       require `5..100` in 5% increments (replaces stale `10..95`, matching
       `validateCompressionLevel` and `ceilingPercentItems`). Update stale
       comment. Do NOT touch idle pointer setters (`0` stays explicit for idle).
     - `setPerModelLayerStrategy`: use the same allowed-strategy set as global
       `setLayerStrategy` (all 6 on all layers); remove stale zero-LLM rejection
       and stale comment.
   - Extract non-committing preview from `applyConfigSet`
     (`core/commands/config_cli.go:226-262`), e.g.
     `previewConfigSet(cfg *config.Config, key, value string) (*config.Config, error)`
     (nil error = candidate valid and would commit; non-nil error = setter or
     `candidate.Validate()` rejection, plus stall-pair `refused` case treated as
     not applied with reason). `applyConfigSet` reuses it and KEEPS its signature
     and `nil`-on-soft-rejection return contract (pinned by
     `TestApplyConfigSet_PerModelRejectsInvalid`), and also flashes
     `setConfigField` rejections via `ctx.Flash` like `refuseInvalidCandidate`.

4. **`core/commands`: shared inherit hint helper + non-empty clear sentinel (SRP).**
   - New small file `core/commands/config_inherit.go`:
     - `const inheritClearValue = "__inherit__"` (make `perModelInheritValue` an
       alias constant or update references — grep confirmed no `_test.go`
       references `perModelInheritValue`).
     - `inheritHintText(value, note string) (desc, compact string)` → when
       `note == ""`: `(value + " (inherit)", value)`; else
       `(value + " (inherit, " + note + ")", value)`.
     - `valueHintRow(overridden bool, overrideText, inheritedValue, note string) (desc, compact string)`
       → overridden: `(overrideText, "")`; else `inheritHintText(inheritedValue, note)`.

5. **`core/commands`: per-model field table drives rows, pickers, prompts (OCP — fixes D2 menu side).**
   - Extract per-model section out of `config_compression.go` (896 lines, mixes
     global and per-model) into `core/commands/config_compression_permodel.go`
     (keep symbols referenced by existing tests available: `settingCompressionPerModel`,
     `settingCompressionPerModelEdit`, `openPerModelCompressionField`,
     `perModelCompressionLabel`, `perModelPctLabel`, `perModelEnabledLabel`,
     `perModelIntInheritLabel` — either keep signatures or update test callers).
   - Define ordered `perModelFieldSpec` slice `{key, label string, kind perModelFieldKind}`
     replacing the parallel `items` literal (`:676-690`) and menu `switch field`
     (`:713-734`) so a new field cannot appear in one and not the other. One
     `perModelEditorItem(spec, ov, eff)` builds `SelectorItem{Value: spec.key, Label: spec.label, Description: desc, CompactDescription: compact}`:
     - `valueHintRow` decides override vs inherit per R2 table. Unset `enabled`
       passes `note = "ceiling opt-in"` when `eff.EnabledViaCeilingOptIn`.
     - Labels: `strategy` → `"Legacy strategy (hard)"` (or `"Strategy (hard fallback)"`),
       `thresholds.trigger_percent` → `"Trigger % (legacy)"`; keep `Value` keys
       (`"strategy"`, `"thresholds.trigger_percent"`) unchanged. Keep
       `"__clear__"` row (`Label: "— clear all overrides —"`) last, behaviour unchanged.
     - `thresholds.trigger_percent` row when `ov.ThresholdPercent != 0` (YAML-only
       alias): treat as override (`fmt.Sprintf("%d%% (legacy)", ov.ThresholdPercent)`)
       instead of `"inherit"`.
   - `selectPerModelValue(title, key string, items []tui.SelectorItem, current string)`
     gains `current` parameter: pass `inheritClearValue` when field is unset so
     `"inherit (clear)"` renders `✓` (or its explicit `Value` such as `"true"`/
     `"false"`/`"on"`/`"off"`/numeric string when set — or `""` when no item matches).
     Map `v == inheritClearValue` → `""` before applying (unchanged logic).
   - `"inherit (clear)"` items: keep `Value: inheritClearValue`,
     `Label: "inherit (clear)"`, `PreserveOrder: true`; `Description` =
     `"inherit: <value>"` (e.g. `"inherit: 60%"`, `"inherit: on"`, `"inherit: 10%"`,
     `"inherit: 240s"`, `"inherit: off"` for idle delay `0`, `"inherit: off"` for
     soft/hard percent `0`) and `CompactDescription` = same short string (or
     `"inherit: <value>"` shortened note). Use one helper
     `prependPerModelInheritItem(items []tui.SelectorItem, inheritDesc string) []tui.SelectorItem`.
   - Percent options: refactor `ceilingPercentItems` into one ladder builder
     parameterized by zero-row inclusion so global keeps `0% (disabled)` + `5..100`
     and per-model gets `inherit (clear)` + `5..100` ONLY (never `"0"` labelled
     disabled). All rows `PreserveOrder: true`, unpadded `Value` (`"5"`…`"100"`).
     Update/remove `percentItemsWithInherit` accordingly.
   - Strategy options: drop dead `soft` parameter from `layerStrategyItems`
     (update call sites/tests; `_ = soft` removed), share one strategy list with
     `compressionStrategyItems` plus the `prependPerModelInheritItem` helper.
   - Prompts (`max_tokens`, `preserve_recent_turns`): title uses resolved `eff`
     value — e.g. `"Max tokens for <id> (empty = inherit auto):"` when
     `eff.MaxTokens <= 0` else `(empty = inherit <N>):`, and
     `"Preserve recent turns for <id> (empty = inherit <eff.PreserveRecentTurns>):"`.
     Keep `ShowInput(prompt, "", ...)` prefill `""` so empty submit clears to inherit.
   - No silent failure / no bounce on invalid input: in `selectPerModelValue` and
     `promptPerModelInput` callbacks, call `previewConfigSet(m.ctx.Config, key, v)`
     FIRST. On error: `m.flash(err.Error())` and `return` WITHOUT `m.back()` (stay
     in picker/input). On success: `m.applySet(key, v)` then `m.back()`.

6. **`core/commands`: model-picker summaries (`settingCompressionPerModel`).**
   - Single helper `countModelOverrideFields(ov) int` counting non-zero/non-nil
     override fields (count each scalar/threshold/strategy/cache/max/preserve/
     legacy threshold field and each `Enabled`/`IdleSummarize` pointer set;
     document exact unit in test).
   - Unset model: `Description` = `"inherits global (" + shortGlobalSummary + ")"`
     (e.g. `hard 95%, soft micro`), `CompactDescription` = `"inherits global"`.
     Overridden model: `Description` = `fmt.Sprintf("%d override(s): %s", n, summaryOfUpTo3Fields)`
     (`+N more` suffix when >3), `CompactDescription` = `fmt.Sprintf("%d override(s)", n)`.
   - Keep `(no models configured)` placeholder behaviour (`m.back()` on select/Esc)
     and verify picker Escape returns to `Compression:` (after Item 2).

7. **`tools` + `core/commands` + `internal/app`: live bash jail value in imagegen and Sandbox hints (DIP, DRY — fixes D4).**
   - Add `tools.BashJailEnabled(reg interface{ Get(string) (agentic.Tool, bool) }) (bool, bool)`
     next to `BashTool` (verify `tools` does not import `core` — it doesn't; narrow
     interface satisfied by both `core.ToolRegistry` and `subsystems.toolRegistry`).
   - Use it in `internal/app/imagegen_wiring.go:imageGenJail` (replace manual
     lookup, preserving `liveConfig().Tools.Bash.Jail` fallback when `!ok`).
   - `imageGenJailDesc(ctx)` (`config_imagegen.go:528`) keeps its signature and
     still contains `"inherit"` when unset: return `"on (inherit: bash jail)"` /
     `"off (inherit: bash jail)"` using `tools.BashJailEnabled(ctx.ToolRegistry)`
     with fallback `ctx.Config.Tools.Bash.Jail` (`ctx.Config == nil` → `"unknown"`
     unchanged; explicit `"on"`/`"off"` branches unchanged). At the jail row's
     `SelectorItem` construction site, set `CompactDescription` to `"on"`/`"off"`
     when jail is inherit (leave `imageGenJailDesc` returning full string so
     `TestImageGenJailIsTriState` keeps passing).
   - `core/commands/config_sandbox.go`: `bash_jail` row (`:45`) and toggle base
     (`:70` `newVal := ...`) use the same live helper (fallback `cfg.Tools.Bash.Jail`),
     then `m.applySet("tools.bash.jail", boolToString(newVal))` and
     `applyBashJailToggle` as today so SOLO flips never invert the toggle.

8. **`core/commands/config_teams.go` + `config/teams.go`: role-correct hints and working clear (fixes D1, D3).**
   - `config/teams.go`: add pure
     `TeamMemberEffectiveThinking(def TeamDefinition, rm ResolvedMember) string`
     for pool members = `TeamMemberThinking(def, rm)` if non-empty, else
     `ThinkingLevelForModel(rm.Member.Model)` if non-empty, else
     `string(c.GetThinkingLevel("main_agent"))` (never empty).
   - `core/commands/config_teams.go`:
     - Resolve `rm` via `def.ResolvedMembers()` matched on `rm.Name == member`
       (needed for first-reviewer logic) and `isMain := rm.Member.Role == config.TeamRoleMain`
       (or `member` is main — use `rm.Member.Role` consistent with
       `applyPoolMembersLocked` `core/team/manager.go:432`).
     - Mode inherited value: main → `string(sessionMajor)` where `sessionMajor` =
       `m.ctx.CurrentMode().Major` (fallback `internal.MajorMode(cfg.ActiveMajor())`
       if empty, matching `showRoot`), note `"session mode"`; pool → value
       `"all pool tools"`, note `"no mode filter"`. Main full hint can be
       `<mode> (inherit, session mode)` or `<mode> (inherit)` with note used only
       when helpful — standardize on `<mode> (inherit)` compact `<mode>` for main
       and `all pool tools (inherit)` / `all pool tools` for pool.
     - Thinking inherited value: main → `cfg.ThinkingLevelForModel(mem.Model)` if
       non-empty else (`m.ctx.GetThinkingLevel()` when `m.ctx.AgentManager != nil`
       else `string(cfg.GetThinkingLevel("main_agent"))`); pool →
       `cfg.TeamMemberEffectiveThinking(def, rm)`. Format `<level> (inherit)` /
       `<level>`.
     - `openMemberDetail` (`:396-398`): Mode and Thinking rows use `valueHintRow`
       (`CompactDescription` populated when inherited); Model row shows `mem.Model`
       or `"required (not set)"` when empty (no `orNone` `("(none)")` on Mode/Thinking/Model).
       Remove `orNone` if now unused.
     - `selectMemberMode` / `selectMemberThinking`: first item
       `{Value: inheritClearValue, Label: "(inherit)", Description: inheritPickerDesc, CompactDescription: "inherit: " + value}`
       where `inheritPickerDesc` = `"inherit: <value>"` (optionally `+ " (" + source + ")"`
       e.g. `"inherit: code (session mode)"`, `"inherit: all pool tools (no mode filter)"`).
       Pass `current` = `inheritClearValue` when `mem.Mode`/`mem.ThinkingLevel` is
       `""` so `✓` marks `(inherit)`. In callback: `if !ok { m.back(); return }`,
       `if v == inheritClearValue { v = "" }`, then existing save.

### Test approach (RED first; tests must exercise the real failure path)

Never weaken or delete assertions to get green. Tests that pinned the vague
hint (`"inherit"`, `"inherits global"`) are updated to assert the specific
inherited value and provenance. Where fake callbacks masked production
behaviour (`sr.onSel("", true)`), add a real-selector/filmstrip test.

1. **`tui` unit tests (`tui/selector_test.go`, table-driven, <1ms each):**
   - `TestLayoutItemRow_CompactDescriptionFitLadder`: cover (a) full fits → full
     `Description`, no `…`; (b) full too long, compact fits → exact compact text
     right-aligned, NO `…`; (c) neither fits → value-first prefix of compact +
     `…` and `visibleWidth(line) == width`; (d) `compact == ""` → legacy
     truncation unchanged; (e) `avail < selectorDescMinWidth` → description
     omitted even when `compact` set; (f) `Selector.Render(width > 120)` clamps box at 120.
   - `TestSelector_CompactDescriptionSanitizedAndAnimationSafe`: `\n`/`\t` in
     `CompactDescription` sanitized via `NewSelector`/`SetItems`/`UpdateItems`;
     selected animated item renders its frame, never `CompactDescription`.

2. **`config` + `core` resolver tests:**
   - `config/compression_effective_test.go`: table-driven matrix over global
     `Enabled` on/off, per-model `Enabled` nil/true/false, ceiling opt-in via each
     threshold key (incl. legacy `threshold_percent`), `strategy` vs
     `strategies.hard` vs per-model `strategy` precedence, `cache_gate`
     `""`/`on`/`off`, `preserve_recent_turns` `0` vs `N`, idle `nil` vs explicit
     `0` pointers, `TokenCritical` fallback.
   - `core` parity test (`core/agentmanager_effective_parity_test.go` or extend
     `agentmanager_compression_test.go`): combinatorial sweep (hundreds of cases,
     <50ms) asserting `buildCompressionConfig` outputs (`MaxTokens`, `Thresholds`
     via `resolveAgenticThresholds`, `Strategies.Soft/Hard`, `DisableCacheGate`,
     `PreserveRecentTurns`, `IdleSummarize` incl. disabled-model zeroing) match
     the pre-refactor runtime semantics, and `cfg.EffectiveCompressionForModel`
     agrees with them for all inherited/unset fields.

3. **`core/commands` unit tests:**
   - Update `TestConfigMenu_PerModelFlow` (`config_compression_test.go:515-560`):
     unset `strategy` row `Description` is e.g. `summarize (inherit)` (or global
     strategy value) with `CompactDescription` equal to that strategy — NOT bare
     `"inherit"`. After setting `hybrid` row is `"hybrid"`; add clear step via the
     picker's `inherit (clear)` value asserting row returns to `<global> (inherit)`.
     Update `TestConfigMenu_CompressionShowsPerModelEntry` (`:415-429`) per Item 2.
   - Add `TestPerModelEditor_InheritedHintsMatchResolver`: table of global configs
     + partial overrides; every unset row's `Description` contains the resolver's
     value and `(inherit)` and `CompactDescription` equals the value; set rows
     never say `(inherit)`. Include global-off + ceiling opt-in (`note` case) and
     YAML `ov.ThresholdPercent` case.
   - Add `TestPerModelPickerOptionsAllApplyCleanly`: iterate EVERY item of EVERY
     per-model field picker built by `openPerModelCompressionField` and invoke
     the real callback path with `(item.Value, true)` (all item values are now
     non-empty!) — assert no rejection flash, override field updated (or cleared
     for inherit item), and navigation popped back once. Fails RED today on
     `5%`, `100%` and on `summarize`/`selective`/`hybrid` in Soft strategy.
   - Update `TestCeilingPercentItemsValuesUnpadded`
     (`config_compression_ceiling_test.go:85-112`): keep all global assertions on
     `ceilingPercentItems(false)`; assert per-model items separately (inherit
     first + `5..100`, unpadded, `PreserveOrder`, no `"0"` labelled disabled).
   - Keep `TestApplyConfigSet_PerModelRejectsInvalid` (`63`, `99`, bogus) passing
     unchanged; ADD boundary tests asserting `5` and `100` succeed for per-model
     `thresholds.soft_percent`/`trigger_percent`/`hard_percent` and
     `strategies.soft = "summarize"` succeeds via `applyConfigSet` (matching
     `config_compression_deadrow_test.go:200`).
   - Add `TestPerModelInvalidInputStaysInPickerAndFlashes`: free-text prompt
     (`max_tokens` `"abc"`/`"-5"`, `preserve_recent_turns` `"101"`) and cross-field
     order rejection (e.g. per-model soft > per-model hard when both set) → flash
     fired with error, `m.back` NOT called (still on same selector/input), `cfg`
     unchanged. Also assert `SelectOption` receives `current == inheritClearValue`
     when the field is unset so `"inherit (clear)"` has `✓`.
   - Imagegen & Sandbox (`config_imagegen_menu_test.go` extend
     `TestImageGenJailIsTriState` at `:413` — it already checks
     `strings.Contains(got, "inherit")`): with fake `ctx.ToolRegistry` holding a
     `*tools.BashTool{Jail: true}` (and `false`) OPPOSITE to `cfg.Tools.Bash.Jail`,
     assert `imageGenJailDesc` shows live `on`/`off` + `inherit`, jail row
     `CompactDescription` is `on`/`off`, and Sandbox row/toggle base use live
     state. Nil registry / missing bash tool → falls back to config.
   - Teams (`core/commands/team_test.go` near
     `TestConfigMenu_MemberThinkingEdit:404`): table of main vs pool (worker,
     first reviewer with/without `thinking_levels.companion`) × mode/thinking
     set vs unset; assert pool mode hint is `all pool tools`, main mode hint shows
     session major, thinking hint matches runtime chain (`TeamMemberEffectiveThinking`
     for pool, model/session for main), empty Model says `required (not set)`.
     Assert `(inherit)` item `Value != ""` and callback with `(inheritClearValue, true)`
     clears `mem.Mode` / `mem.ThinkingLevel` to `""` and persists via `saveMember`.

4. **Filmstrip / real-selector integration tests (`internal/app/`, ANSI-free
   `AgentFrame().Dump()` and `film.Render()` — `tui-test` skill rules):**
   - `TestConfigCompressionPerModelInheritHints_Filmstrip`: seed non-trivial
     globals (`soft_percent: 60`, `hard_percent: 95`, distinct `strategy` vs
     `strategies.hard` to catch fallback mistakes, `max_tokens: 65536`) and model
     `qwen` with only `cache_gate: "off"` overridden. Navigate through real UI
     (after Item 2: `Settings:` → `Compression` → `Per-model overrides`, NO
     `Advanced` step) → `qwen`. On `Compression overrides for qwen:` assert
     short rows show `<value> (inherit)` (e.g. `60% (inherit)` or `on (inherit)`)
     and the explicit `cache_gate` row does NOT contain `inherit`. Assert
     `pick("inherit (clear)")` after setting a field clears override in memory
     AND persisted home config (`reloadCompressionFilmstripConfig`) and updates
     row hint back to inherited value. Capture `film.Capture(...)` at each step
     and `t.Log("\nfilmstrip:\n" + film.Render())`.
   - Repeat hint visibility at terminal widths `80`, `100`, `120`, `140`
     (`newUIScenario(t, w, 40)`): at 120/140 full `<value> (inherit)` appears on
     short rows; at 80 all frame lines fit width and key values (`60%`, `micro`/
     strategy, `auto`/max tokens) remain visible (compact form allowed on long
     labels).
   - `TestTeamMemberInheritClear_Filmstrip` (RED today for D1): companion with
     `Mode: "code"`, `ThinkingLevel: "minimal"`; open member detail and pick
     `(inherit)` through REAL `ShowSelector` + `deliverSelectorEmits` wiring (copy
     `setupCompressionSelectors` harness from
     `internal/app/config_compression_filmstrip_test.go:30-67` — drives real
     `sc.engine.ShowSelector` + `SendKey` and pumps `req.cb(v, ok && v != "")`
     (`:56`), matching `deliverSelectorEmits` production semantics; do NOT call
     `cb(v, true)` directly). Assert `mem.Mode == ""` / `mem.ThinkingLevel == ""` and member
     detail now shows inherited value + `(inherit)`. Fails RED today because
     `Value: ""` yields `ok=false`.

### Validation steps

Baseline verified green on 2026-12-22 before logging:
`go test -timeout 60s -count=1 ./core/commands/ -run 'Compression|ImageGenJail'` (`ok 0.454s`) and
`go test -timeout 120s -count=1 ./internal/app/ -run 'ConfigCompression'` (`ok 0.820s`).

1. RED capture: run new/updated tests before implementing and confirm failures
   are the targeted behavioral bugs (bare `inherit` hints, `5%`/`summarize` soft
   rejections, `0% (disabled)` setting inherit, teams `(inherit)` not clearing,
   stale live bash jail) rather than unrelated breakage. Use minimal type
   scaffolding where needed so RED failures are assertions, not syntax errors.
2. Focused unit runs (run each command separately, always with `-timeout`):
   - `go test -timeout 30s -count=1 ./tui/ -run 'Selector|LayoutItemRow'`
   - `go test -timeout 30s -count=1 ./config/ -run 'Compression|Effective|TeamMember'`
   - `go test -timeout 60s -count=1 ./core/ -run 'Compression|Overlay'`
   - `go test -timeout 60s -count=1 ./core/commands/ -run 'Compression|PerModel|ImageGenJail|Sandbox|Member|Team'`
   - `go test -timeout 60s -count=1 ./multiagent/ -run 'Pool|Thinking'`
3. Filmstrip runs (guideline #5 — read printed filmstrip / `AgentFrame().Dump()`,
   never assert ANSI bytes):
   - `go test -timeout 120s -count=1 -v ./internal/app/ -run 'ConfigCompression|TeamMemberInherit|TeamFooterBadge'`
   - Inspect `film.Render()` / frame dumps in output: `<value> (inherit)` on wide
     terminals, clean compact values without truncation-mangled labels at 80 cols,
     `inherit (clear)` descriptions carrying global values + `✓` when active,
     teams `(inherit)` returning to detail with override cleared, and updated
     per-model rows refreshing without jumping.
4. Interactive terminal smoke (optional on top of filmstrip; never against a live
   LLM): build `goa` binary, run in scratch dir under `tmux` with throwaway `HOME`
   (`80x30` and `140x40`), `/config` → `Compression` → per-model editor, verify
   panes via `tmux capture-pane -p`, then kill tmux session/processes and verify
   with `ps` that none remain (report pids/ports stopped in session summary per
   project rules).
5. Quality gates — run EACH tool separately (guideline #6, never chained):
   - `go vet ./...`
   - `staticcheck ./...`
   - `gocognit -over 15 .` (TUI budget ≤ 18; fix all new warnings; list any
     pre-existing unrelated warnings explicitly)
   - `gocyclo -over 12 .` (fix all new functions > 12; list pre-existing unrelated)
   - `go test -count=1 -race -cover ./...` (wrap with `timeout` if needed on slow
     hosts)
   - Coverage on touched packages: `config` ≥ 85–90%, `core/commands` maintain or
     improve package coverage (`go test -coverprofile`).
6. Close & commit:
   - Move closed items with final plan and validation results to
     `docs/archive/<slug>.<date>.md` (include SPDX HTML header matching existing
     archive files), leaving `bugs.md` with guidelines only once all items close.
   - Commit with a clear descriptive message per fix. Per project Key Conventions,
     tracked `internal/agentic/provider/models/api.json` churn belongs in history
     and must never be left dirty or excluded (it was already modified in the
     working tree before this review — include per that rule).
