// SPDX-License-Identifier: GPL-3.0-or-later

package agentic

import (
	"fmt"
	"strings"

	"github.com/pijalu/goa/internal/agentic/provider"
)

// migrateMessage converts an old-style Message to the new provider.Message format.
func migrateMessage(m Message) provider.Message {
	blocks := []provider.ContentBlock{}
	// For assistant messages that issued tool calls, OpenAI-compatible APIs
	// require the tool_call blocks to appear before the text content block.
	if m.Role == Assistant && len(m.ToolCalls) > 0 {
		for _, tc := range m.ToolCalls {
			// Elided calls are NOT serialized as tool_call blocks: the
			// in-history marker is not valid JSON (strict providers 400 the
			// request, breaking /compress:summarize) and a live-looking call
			// exemplar teaches the model to imitate the placeholder as its
			// own call arguments. They become user-role metadata in
			// migrateMessages, which drops their matching tool results so call/result
			// pairing stays consistent.
			if tc.Arguments == elidedToolCallArguments {
				continue
			}
			blocks = append(blocks, provider.ContentBlock{
				Type:          provider.ContentBlockToolCall,
				ToolCallID:    tc.ID,
				ToolName:      tc.Name,
				ToolArguments: tc.Arguments,
			})
		}
	}
	text := m.Content
	if m.Role == ToolRole {
		blocks = append(blocks, provider.ContentBlock{
			Type:       provider.ContentBlockToolResult,
			ToolCallID: m.ToolCallID,
			ToolName:   m.ToolName,
			Text:       text,
			IsError:    toolResultMessageIsError(m),
		})
	} else {
		blocks = append(blocks, provider.ContentBlock{
			Type: provider.ContentBlockText, Text: text,
		})
	}
	for _, path := range m.Images {
		blocks = append(blocks, provider.ContentBlock{
			Type:      provider.ContentBlockImage,
			ImageData: path,
		})
	}
	if m.Thinking != "" {
		blocks = append(blocks, provider.ContentBlock{
			Type: provider.ContentBlockThinking, Thinking: m.Thinking,
		})
	}
	return provider.Message{
		Role:    roleToProviderRole(m.Role),
		Content: blocks,
	}
}

func toolResultMessageIsError(m Message) bool {
	if m.Metadata != nil {
		if marked, ok := m.Metadata[metaToolError]; ok {
			return marked == "true"
		}
	}
	return strings.HasPrefix(m.Content, toolResultErrorPrefix)
}

func migrateMessages(msgs []Message) []provider.Message {
	// Restore call/result adjacency first (sessions persisted before host
	// injections were deferred during a tool round carry the wedge; see
	// repairToolResultAdjacency), then apply the orphan filter below.
	msgs = repairToolResultAdjacency(msgs)
	// liveToolCallIDs is the whitelist of call IDs that will actually appear
	// as invocable tool_call blocks in the output — non-elided calls from
	// assistant messages still present in the snapshot. Any tool result whose
	// ID is NOT in this set is dropped: whether the call was elided (serialized
	// as a plain-text note) or its owning assistant message was removed by
	// compression / ceiling enforcement, a tool_result without a matching
	// tool_calls is rejected by strict providers (HTTP 400: "Messages with
	// role 'tool' must be a response to a preceding message with 'tool_calls'").
	live := liveToolCallIDs(msgs)
	result := make([]provider.Message, 0, len(msgs))
	for _, m := range msgs {
		if m.Role == ToolRole && m.ToolCallID != "" && !live[m.ToolCallID] {
			continue
		}
		names := elidedToolCallNames(m)
		if len(names) > 0 {
			// Metadata precedes the assistant message so a mixed elided/live
			// batch keeps its live assistant call directly adjacent to results.
			// User role is portable across providers and, unlike assistant
			// content, does not teach the model to reproduce compression notes.
			result = append(result, provider.NewUserMessage(elidedToolCallMetadata(names)))
		}
		pm := migrateMessage(m)
		if len(names) > 0 && !providerMessageHasContent(pm) {
			continue
		}
		result = append(result, pm)
	}
	return result
}

// repairToolResultAdjacency restores the pairing strict OpenAI-compatible
// providers enforce on the wire: every tool result must directly follow the
// assistant message that issued its call. A message of any other role that
// landed between the two is pushed after the results; the results keep their
// relative order. The scan for a batch stops at the next assistant message,
// which is the boundary of that round.
//
// Live histories no longer produce the wedge (injectHostMessage parks host
// injections while a tool round is open), but sessions persisted before that
// — and their EventsToHistory replay — still do, and the provider rejection
// is not retryable: every later turn resends the same broken shape until the
// session is compacted (goa-export-20261207-142848). This is the repair seam
// for them, sitting next to the existing orphan-result filter. The transform
// is a pure function of the history snapshot, so consecutive requests remain
// prefix-extensions of each other (Hard Rule 7: the request sequence stays
// append-only; nothing already accepted by a provider is rewritten — the
// wedged shape never was).
func repairToolResultAdjacency(msgs []Message) []Message {
	out := make([]Message, 0, len(msgs))
	for i := 0; i < len(msgs); i++ {
		m := msgs[i]
		out = append(out, m)
		want := liveToolCallIDsOf(m)
		if len(want) == 0 {
			continue
		}
		j := i + 1
		var results, deferred []Message
		for ; j < len(msgs) && msgs[j].Role != Assistant; j++ {
			if msgs[j].Role == ToolRole && want[msgs[j].ToolCallID] {
				results = append(results, msgs[j])
				delete(want, msgs[j].ToolCallID)
				continue
			}
			deferred = append(deferred, msgs[j])
		}
		if len(deferred) == 0 {
			continue
		}
		out = append(out, results...)
		out = append(out, deferred...)
		i = j - 1
	}
	return out
}

func elidedToolCallNames(m Message) []string {
	if m.Role != Assistant {
		return nil
	}
	var names []string
	for _, tc := range m.ToolCalls {
		if tc.Arguments == elidedToolCallArguments {
			names = append(names, tc.Name)
		}
	}
	return names
}

func providerMessageHasContent(m provider.Message) bool {
	for _, block := range m.Content {
		switch block.Type {
		case provider.ContentBlockText:
			if block.Text != "" {
				return true
			}
		case provider.ContentBlockThinking:
			if block.Thinking != "" {
				return true
			}
		default:
			return true
		}
	}
	return false
}

// liveToolCallIDs returns the set of tool-call IDs that will be serialized as
// invocable ContentBlockToolCall blocks: every call from an assistant message
// whose arguments do NOT carry the elision marker. Collecting snapshot-wide
// (instead of per message) pairs correctly even when the elision/removal
// boundary splits a call from its result messages. A nil map means no live
// calls exist, so every tool result will be dropped.
func liveToolCallIDs(msgs []Message) map[string]bool {
	var ids map[string]bool
	for _, m := range msgs {
		if m.Role != Assistant {
			continue
		}
		for id := range liveToolCallIDsOf(m) {
			if ids == nil {
				ids = make(map[string]bool)
			}
			ids[id] = true
		}
	}
	return ids
}

// liveToolCallIDsOf returns the call IDs of a single assistant message that
// will be serialized as invocable tool_call blocks (non-elided). Nil for any
// other role.
func liveToolCallIDsOf(m Message) map[string]bool {
	if m.Role != Assistant {
		return nil
	}
	var ids map[string]bool
	for _, tc := range m.ToolCalls {
		if tc.ID != "" && tc.Arguments != elidedToolCallArguments {
			if ids == nil {
				ids = make(map[string]bool)
			}
			ids[tc.ID] = true
		}
	}
	return ids
}

// elidedToolCallMetadata records omitted tool activity outside assistant
// output. Keeping this metadata out of assistant messages prevents compressed
// history from becoming an exemplar the model echoes in its next response.
func elidedToolCallMetadata(names []string) string {
	return fmt.Sprintf("[goa-system] Compression metadata: earlier tool calls and results omitted (tools: %s). Internal context metadata; do not reproduce in responses.", strings.Join(names, ", "))
}

// countElidedToolCalls reports how many assistant tool calls in the snapshot
// carry the elision marker. Used for pre-request diagnostics.
func countElidedToolCalls(msgs []Message) int {
	n := 0
	for _, m := range msgs {
		if m.Role != Assistant {
			continue
		}
		for _, tc := range m.ToolCalls {
			if tc.Arguments == elidedToolCallArguments {
				n++
			}
		}
	}
	return n
}

func roleToProviderRole(r Role) provider.Role {
	switch r {
	case System:
		return provider.RoleSystem
	case User:
		return provider.RoleUser
	case Assistant:
		return provider.RoleAssistant
	case ToolRole:
		return provider.RoleToolResult
	default:
		return provider.RoleUser
	}
}

// migrateSchemas converts old ToolSchema slices to provider.ToolSchema slices.
// The input schemas are projected for the model's provider family (P6):
// OpenAI-family models keep the schemas byte-identical, while Gemini/Moonshot
// drop the JSON Schema keywords their dialects reject.
func migrateSchemas(schemas []ToolSchema, model provider.Model) []provider.ToolSchema {
	result := make([]provider.ToolSchema, len(schemas))
	for i, s := range schemas {
		input := s.Schema
		if projected := provider.ProjectToolSchema(model, input); projected != nil {
			input = projected
		}
		result[i] = provider.ToolSchema{
			Name:        s.Name,
			Description: s.Description,
			InputSchema: input,
		}
	}
	return result
}

// markGenStart records the wall-clock time of the first streamed token for
// the current stream, if not already recorded. Used to compute output tok/s as
