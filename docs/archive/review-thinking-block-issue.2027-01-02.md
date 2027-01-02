# Review thinking block issue (split blocks + deepseek quote-only reasoning)

Observed: thinking blocks could be split/incomplete — thinking block, tool call (ongoing), thinking block that obviously belongs to the previous thinking block (MouseControl export goa-export-20270101-205343). Follow-up (deepseek only, frigolite export goa-export-20270102-183712, deepseek-v4-1-flash): spurious empty `▾ thinking... ▏" "` blocks between tool calls — the model emits reasoning_content deltas that are only quote/space characters on rounds where it has nothing to think before a tool call (junk segments at export lines 25422/30571/30581).

Resolution:
- Split half (already fixed before this entry closed): `endStreamIfDifferent` treats thinking/content deltas as non-boundaries, and delta tool calls do not close the reasoning block (see stream_interleave_test.go and the handleToolCall comment citing export goa-export-20261231-174109).
- Junk half (this fix): a thinking block renders only once its accumulated segment text carries a substantive rune (unicode letter or number). Pre-substantive deltas accumulate silently in the streamState part (`substantive` + `rendered` flags, `substantive(kind)` / `takeRenderPending(kind)` helpers); a segment that never becomes substantive is dropped by the segment reset; the replay path shares the rule. Raw session JSONL events stay untouched — render-level filter only.

Fix commit: thinking-junk suppression commit (stats.go streamState helpers, stats_stream.go handleThinkingContent, thinking_substantive_render_test.go).

Tests: `thinking_substantive_render_test.go` (junk-only round renders zero blocks, whitespace-only zero, junk-then-substantive one block with full prefix, junk inside an open block does not split, replay suppression, substantive regression guard) and `TestFilmstrip_QuoteOnlyThinkingNeverPaints` (real terminal frame paints no thinking block across tool boundaries).

Validation: `go test -count=1 -race ./internal/app/` passed; five quality gates run separately, all exit 0.
