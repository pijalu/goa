# Session list shows the system id instead of a preview

**Observed.** Sidebar rows show `1798371…` (the session file stem) with the first
message as tiny muted meta.

**Expected.** The row shows the conversation preview; hover shows a longer preview
with details (context, turns, models, date).

**Review.** `renderSessionList` labels the row with `s.name`
(`chat-ui.js:1154-1156`) and prints `first_message` only as muted meta (`1162`).
`SessionEntryMeta` (`internal/webui/chat/model.go:222-230`) carries `first_message`,
`event_count`, `token_total`, `date_ms` but no model list.

**Fix plan.** Use a trimmed `first_message` as the row label (fallback to the name
when empty) and set `title` to multi-line details (name, preview, date, events,
tokens, models); add `models []string` to `SessionEntryMeta` and populate it in
`sessionsForApp`.

**Tests.** App test: session meta carries models; goja: the row label is the
preview and `title` carries the details; e2e: assert label text and title.

**Validation.** Unit + e2e.

**Resolution.** `core.SessionInfo` gained `Models []string` (`json:"models,omitempty"`):
`sessionScan.absorbModel` folds every `model_selected` persistence marker
(`core/session_model.go`) into the listing in first-use order, deduplicated, and
`sessionInfoFromScan` maps the scan into `ListSessions` and `SessionMeta` alike
(the marker-less legacy files report no models). `chat.SessionEntryMeta` carries
`models[]` and `sessionEntryMetaFromInfo` copies it out of the store's slice; the
`sessions.changed` emit gate moved from `slices.Equal` (which no longer compiles
on a struct holding a slice) to `slices.EqualFunc(…, sessionMetaEqual)`, a
field-by-field comparator that treats a model-list change as a change.
`chat-ui.js` `renderSessionList` now labels the row button with
`sessionRowPreview` (whitespace-collapsed `first_message` cut at 80 chars,
falling back to the session stem) instead of the stem, sets `title` from
`sessionRowTitle` (name, 400-char preview, `Date: YYYY-MM-DD HH:MM:SS`,
`Events: N · Tokens: M`, `Models: a, b`), moves the accessible name onto the
preview, drops the duplicated muted `.gchat-session-meta` line, and matches
models in the sidebar filter.

Tests: `core/sessionstore_models_test.go`
(`TestSessionListingCarriesModelsFromMarkers`),
`internal/app/chat_serialize_session_meta_test.go`
(`TestSessionEntryMetaCarriesModelsAndPreview`,
`TestSessionMetaEqualComparesModels`),
`internal/webui/chat_client_session_row_test.go`
(`TestSessionRowsShowPreviewWithDetailedTooltip`), and the row-label/tooltip
assertion added to `TestSessionPreviewNewLoadEpochRotation` in
`e2e/chatplane/session_test.go`. `docs/WEBUI.md` §8.4 documents the row and
tooltip contract.
