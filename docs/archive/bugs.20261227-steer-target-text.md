# Steer target "main" is a useless dropdown

**Observed.** The header renders a "Steering target" select whose only option is
`main`.

**Expected.** No dropdown for a single target — show the target as plain text;
render a select only when real orchestration targets exist.

**Review.** `SteerTargets` is hard-coded to `[{Name:"main"}]` in the empty seed
(`internal/app/chat_tap.go:290`) and the rotation seed (`chat_tap.go:329`); the
projector recomputes them from orchestration ops
(`internal/webui/chat/projector_ops.go:301`). The client always builds a select and
only disables it when there is one option (`chat-ui.js:836-843`, `962-963`).

**Fix plan.** Render the single target as text (no `<select>`); wire real
orchestration targets into the seed.

**Tests.** Goja: single-target state renders no select but shows the target text;
multi-target state renders the select. App test: orchestration targets reach the
seed.

**Validation.** Unit + e2e screenshot.

**Resolution.** `steerTargetsForApp` (`internal/app/chat_tap.go`) derives the
targets from the live orchestration view (`agentView.SteerTargets()`, gated on a
running runtime and an unfinished view): `main` alone without a run, `main` plus
the run's real targets (`all`, orchestrator, agents) while steerable. Both the
empty seed and the rotation seed carry that list, and changes are mirrored live
through the new `steer_targets.changed` op (protocol op #27, projector mirror
`applyOpSteerTargetsChanged`, client reducer case). The header control in
`internal/webui/assets/chat-ui.js` renders a plain text label
(`#gchat-steer-target-text`) for a single target — no `<select>` element at all —
and a `<select id="gchat-steer-target">` (option values = target name, labels =
`role || name`) only when multiple targets exist.

Tests: `internal/app/chat_tap_steer_targets_test.go`,
`internal/webui/chat_client_steer_target_test.go`,
`checkSteerTargetsChangedMirror` in `internal/webui/chat/projector_ops_test.go`,
and the `steer_targets.changed` row of the client reducer table.
