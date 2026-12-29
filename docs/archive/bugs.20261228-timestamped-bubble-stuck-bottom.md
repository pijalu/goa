# Timestamped bubble (e.g. `08:24`) gets stuck at the bottom while new content arrives above it

**Observed.** A bubble showing its creation time (for example `08:24`) stays
stuck at the bottom of the conversation while subsequent assistant/tool content
arrives before (above) it instead of after it. Earlier assistant bubbles that
carry timestamps also get moved below newer tool and thinking cards when a
later assistant message becomes the primary response.

**Expected.** Optimistic/local prompt bubbles reconcile with their canonical
server `user` message (replacing it in canonical position), and transient
ordering never pushes an earlier bubble below content created after it.

**Review.** `reconcileStream` (`chat-ui.js`) built `desired` from all canonical
`st.items` via `presentationItems` and then appended EVERY `st.optimisticItems`
at the very end — always after all canonical messages. `fillOptimisticContent`
renders `appendMessageTime(head, opt)`, which reads `item.created_at_ms`, so the
unpruned optimistic user bubble displays its timestamp (`08:24`) pinned below
newer content.

`pruneOptimisticAgainstItems` (`chat.js`) only removed an optimistic item when
a canonical item carried the same `client_request_id`. On the server,
`ChatItem.ClientRequestID` is filled only from message meta
`goa_client_request_id` (`chat_serialize.go`), which `dispatchNewTurnOnLoop`
sets only for a brand-new-turn dispatch (`internal/app/chat_actions.go`).
Steered prompts (`steerFallbackNewTurnOnLoop` calls `AddUserMessageMeta(text,
nil)` and `SteerNow` uses meta without `goa_client_request_id`), follow-ups and
prompts from paths that do not stamp that meta produce canonical `user` items
with no `client_request_id`. Their optimistic bubbles were never pruned and
stayed pinned at the bottom of `<ol>` with `08:24` while all response items
rendered above them.

Separately, `presentationItems` (`chat-ui.js`) placed the chosen primary
response first in a turn group, then tools, then thinking items, then all
other non-primary `assistant` items at the end of the group (and when no
primary response existed yet, tools before thinking and assistant items).
When a later assistant message wins `primary`, the earlier timestamped
assistant bubble is moved below every newer tool and thinking card.

**Fix plan.**
- Make optimistic pruning converge even without `client_request_id` on the
  canonical item:
  - Ensure optimistic items created for `prompt.submit` carry `created_at_ms`
    at send time (`G._clock.now()`, preserved across retries): `submitComposer`
    already sets `created_at_ms` on `opts.optimistic`, and `sendAction` also
    stamps `created_at_ms = entry.sentAt` (`G._clock.now()`) when missing or
    invalid.
  - In `pruneOptimisticAgainstItems` (called on `chat.snapshot`,
    `message.upsert`, and non-clearing `history.reset`), use 1-to-1 multiset
    matching: first pass matches remaining optimistic items by
    `client_request_id`; second pass matches remaining optimistic items with
    non-blank trimmed `o.text` against unconsumed canonical `kind === "user"`
    items whose trimmed `markdown` (fallback `text`) equals trimmed `o.text`
    and whose `created_at_ms` is unknown or `>= o.created_at_ms - 15000` (15s
    clock-skew tolerance; unknown when either stamp is not a positive finite
    number). Consume each canonical item index at most once per pass.
  - Keep existing `handleAck` `delivered_as` behavior: `ok` acks with
    `delivered_as !== "new_turn"` (`steer`, `followup_queued`) prune immediately
    because the steering/follow-up queue strips take over; `ok` acks with
    `new_turn` keep the optimistic bubble until canonical arrival; failed acks
    keep failed-optimistic retry/queue-after-turn/dismiss UI intact.
- Order still-pending and failed optimistic items by `created_at_ms` among
  desired view records rather than appending them after every canonical item:
  canonical records keep their `presentationItems` order with effective
  timestamp from `created_at_ms` (unknown-timestamp records inherit the nearest
  preceding known canonical timestamp, or precede all stamped items at the
  head), and remaining optimistics (sorted ascending by `created_at_ms`,
  stable on original order, missing timestamps last) insert after the last
  desired record with `sortTs <= opt.created_at_ms` (or at the end for missing
  `created_at_ms`). Keyed `opt_<crid>` `<li>` nodes are reused and moved via
  `insertBefore`.
- In `presentationItems`, stop relocating non-primary assistant items below
  tools/thinking: emit featured primary response (when present) first with
  `activity: false`, then emit all remaining group items in canonical relative
  order with `activity: true`. Update presentation unit tests that pinned the
  old tools-first / non-primary-assistant-at-bottom order.
- Discovered during validation (logged in `bugs.md` and fixed in its own
  separate commit): `e2e/chatplane/session_test.go` `setBusyMode` still queried
  `#gchat-busy-mode`, removed by commit `f7f8b44d`, so
  `TestSteeringFollowupQueueAfterTurnAndCancel` threw before any stream
  assertion. Updated plan: fix that e2e helper in a dedicated follow-up commit
  to exercise current steering/follow-up controls, then re-run the test to
  green.

**Tests.**
- New `internal/webui/chat_client_optimistic_order_test.go` (goja DOM harness,
  red-verified on pre-fix code before implementation):
  `TestOptimisticPromptWithoutServerCorrelationIsPruned` (subtests
  `TextMatchWithoutServerCorrelation` — `created_at_ms` at send clock, `ok`
  `new_turn` ack retains optimistic until canonical arrives, canonical `user`
  with padded `markdown` and no `client_request_id` prunes optimistic leaving
  `cu1` before `ca1` once; `ClockSkewAndUserKindGuards` — 60s-older canonical
  user does not prune, assistant same-text never prunes, 10s skew within 15s
  prunes, missing canonical timestamp prunes, empty text never cross-cancels;
  `IdenticalPromptsConsumeCanonicalOneToOne` — two identical optimistic
  prompts, snapshot with one canonical user consumes exactly one optimistic
  leaving one `<li class="gchat-opt">`, second upsert consumes the second;
  `RequestIDPriorityAcrossSnapshotAndReset` — crid pass consumes canonical
  before text pass, then non-clearing `history.reset` prunes by text) and
  `TestOptimisticBubbleOrdersByCreatedTimeUntilCanonicalArrival` (two
  optimistic bubbles with different `created_at_ms` placed chronologically
  before later assistant/tool canonical items, `<time>` `datetime` matches
  `created_at_ms`, newer assistant arrival lands below optimistics with `<li>`
  node reuse, failed `turn_busy` ack keeps chronological position and error
  UI, equal-timestamp tiebreak after canonical item).
- Updated `internal/webui/chat_client_presentation_test.go` where it pinned the
  replaced non-primary/tool-first ordering: `TestPresentationItemsTable`,
  `TestPresentationStreamOrderAndNodeReuse`,
  `TestPresentationLatePrimaryMovesOnceAndReusesNodes`,
  `TestPresentationScrollKeepsOlderReadingPut`,
  `TestPresentationScrollStaysAtTailForFollowers`. Added
  `TestPresentationKeepsNonPrimaryAssistantCanonicalOrder` (red-verified:
  pre-fix gave `u,a-late,tl,th,a-early` instead of `u,a-late,a-early,tl,th`),
  covering featured primary first + non-primary canonical order in
  `presentationItems` and DOM, canonical `state.items` untouched, and
  no-primary canonical activity order.

**Validation.**
- `go test -count=1 -timeout 180s ./internal/webui` -> `ok
  github.com/pijalu/goa/internal/webui 9.461s`.
- `go vet ./...` -> exit 0.
- `GOOS=linux GOARCH=amd64 go vet ./...` -> exit 0.
- `GOOS=windows GOARCH=amd64 go vet ./...` -> exit 0.
- `go vet -tags e2e ./e2e/chatplane` -> exit 0.
- `staticcheck ./...` -> exit 0, zero warnings.
- `gocognit -over 15 .` -> zero entries.
- `gocyclo -over 12 .` -> only the seven pre-existing baseline entries from
  Global execution contract rule 5 (`TestProjectorSpinnerChangedOp` 17,
  `TestUixLoopStrikeWithBufferedCallsExecutesThem` 14,
  `TestRunServerStopSelectsByAddrAmongSeveral` 13,
  `TestServerStateAddRemoveRoundtrip` 13,
  `TestAttachPTYDetachExitsPromptlyAndKeepsServer` 13,
  `(*App).pushPluginSegments` 13, `(*Agent).classifyPrematureStop` 13).
- Real headless Chromium runs (`-tags e2e`, mock LLM + `agent-browser` headless,
  `W5_CHATPLANE_ROOT=/tmp/goa-e2e-stream`, each command run separately):
  - `go test -tags e2e -count=1 -timeout 280s ./e2e/chatplane -run 'TestWebUIFix3ResponseFirstPresentationOrder|TestWebUIFix2MessageTimestamps'`
    -> `ok github.com/pijalu/goa/e2e/chatplane 21.847s`.
  - `go test -tags e2e -count=1 -timeout 280s ./e2e/chatplane -run 'TestWebUIFix4ReasoningVisibilityAndDisclosureMemory|TestWebUIFix6HostilePayloadsStayLiteralInBrowser'`
    -> `ok github.com/pijalu/goa/e2e/chatplane 22.320s`.
  - `go test -tags e2e -count=1 -timeout 280s ./e2e/chatplane -run 'TestStreamingMarkdownXSSClipboardWrapAndShortcuts|TestSteeringFollowupQueueAfterTurnAndCancel'`
    -> `TestStreamingMarkdownXSSClipboardWrapAndShortcuts` passed;
    `TestSteeringFollowupQueueAfterTurnAndCancel` failed in 0.13s on
    pre-existing `document.getElementById('gchat-busy-mode')` being null
    (`TypeError: Cannot set properties of null` in `setBusyMode`,
    `session_test.go:227`), before any stream presentation assertion.
    `TestMain` cleanup report: `browser_cleanup_ok=true`,
    `mock_stopped_ok=true port_free=true`, `final_ps_leaked_processes=0`.
    Root cause traced to commit `f7f8b44d` removing `#gchat-busy-mode` while
    `session_test.go` `setBusyMode` still referenced it (unit test
    `TestComposerOmitsObsoleteCommandButton` explicitly requires the dropdown
    to stay absent). Logged in `bugs.md` and scheduled in its own separate
    commit in this goal.

**Resolution.** `chat.js` `pruneOptimisticAgainstItems` now performs two-pass
1-to-1 multiset reconciliation (Pass 1 unconsumed `client_request_id` match,
Pass 2 trimmed text match restricted to unconsumed `kind === "user"` canonical
items with `created_at_ms >= o.created_at_ms - 15000` or missing timestamps,
each canonical item consumed at most once per pass) shared by snapshot,
`message.upsert`, and `history.reset`, and `sendAction` guarantees
`created_at_ms` on optimistic items from `entry.sentAt` (`G._clock.now()`)
without overwriting retry-preserved timestamps. `chat-ui.js` `presentationItems`
now features only the primary response first (`activity: false`) and emits all
non-primary group items in canonical relative order (`activity: true`).
`reconcileStream` now builds `desired` via `buildStreamDesiredRecords` so
still-pending and failed optimistic items are placed chronologically by
`created_at_ms` among canonical view records (stable tiebreak after canonical
items at equal timestamps; unknown canonical timestamps inherit the preceding
known timestamp) instead of appended after all canonical items, reusing keyed
`opt_<crid>` `<li>` nodes via the existing `insertBefore` pass. `docs/WEBUI.md`
updated for non-primary relative ordering and optimistic convergence/placement.

Tests:
- `internal/webui/chat_client_optimistic_order_test.go`:
  `TestOptimisticPromptWithoutServerCorrelationIsPruned` (added, with subtests
  `TextMatchWithoutServerCorrelation`,
  `ClockSkewAndUserKindGuards`,
  `IdenticalPromptsConsumeCanonicalOneToOne`,
  `RequestIDPriorityAcrossSnapshotAndReset`),
  `TestOptimisticBubbleOrdersByCreatedTimeUntilCanonicalArrival` (added).
- `internal/webui/chat_client_presentation_test.go`:
  `TestPresentationKeepsNonPrimaryAssistantCanonicalOrder` (added),
  `TestPresentationItemsTable` (updated),
  `TestPresentationStreamOrderAndNodeReuse` (updated),
  `TestPresentationLatePrimaryMovesOnceAndReusesNodes` (updated),
  `TestPresentationScrollKeepsOlderReadingPut` (updated),
  `TestPresentationScrollStaysAtTailForFollowers` (updated).
