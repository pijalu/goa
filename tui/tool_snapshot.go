// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"strconv"
	"strings"
	"time"
)

// ToolSnapshot is a typed, value-only snapshot of a tool execution widget
// for non-terminal serializers (native chat). Reading it never renders
// terminal frames or depends on renderLoop having run.
type ToolSnapshot struct {
	ToolCallID  string
	Name        string
	ArgsText    string
	Status      string
	Output      string
	FullOutput  string
	StartedAt   time.Time
	DurationMS  int64
	IsError     bool
	Preview     string
	ExitCode    int
	HasExitCode bool
}

// EntrySnapshot pairs a defensive copy of a conversation entry's MessageData
// with non-rendered descriptors for special/raw view components. RawKind is
// "clarify" (RawSummary = ClarifyCardSnapshot) or "tool" (RawSummary =
// ToolSnapshot) for known special components and "" otherwise.
type EntrySnapshot struct {
	Data       MessageData
	View       Component
	RawKind    string
	RawSummary any
}

// SetToolCallID records the provider tool call ID associated with this widget.
func (tc *ToolExecutionComponent) SetToolCallID(id string) {
	if tc != nil {
		tc.toolCallID = id
	}
}

// ToolCallID returns the recorded provider tool call ID ("" when unset).
func (tc *ToolExecutionComponent) ToolCallID() string {
	if tc == nil {
		return ""
	}
	return tc.toolCallID
}

// SetExitCode records an explicit process exit code on the widget.
func (tc *ToolExecutionComponent) SetExitCode(code int) {
	if tc != nil {
		tc.exitCode = code
		tc.hasExitCode = true
	}
}

// Snapshot returns a value copy of the tool widget's semantic fields.
func (tc *ToolExecutionComponent) Snapshot() ToolSnapshot {
	if tc == nil {
		return ToolSnapshot{}
	}
	return ToolSnapshot{
		ToolCallID:  tc.toolCallID,
		Name:        tc.toolName,
		ArgsText:    tc.toolArgs,
		Status:      tc.status.String(),
		Output:      tc.output,
		FullOutput:  tc.fullOutput,
		StartedAt:   tc.startTime,
		DurationMS:  toolSnapshotDurationMS(tc.duration, tc.status, tc.startTime),
		IsError:     tc.status == ToolError,
		Preview:     tc.resultSummaryLine(),
		ExitCode:    tc.exitCode,
		HasExitCode: tc.hasExitCode,
	}
}

func toolSnapshotDurationMS(d string, status ToolStatus, start time.Time) int64 {
	if trimmed := strings.TrimSpace(d); trimmed != "" {
		if dur, err := time.ParseDuration(trimmed); err == nil {
			return dur.Milliseconds()
		}
	}
	if status == ToolRunning && !start.IsZero() {
		return time.Since(start).Milliseconds()
	}
	return 0
}

// ToolSnapshotForEntry returns the ToolSnapshot for entry when its View is a
// *ToolExecutionComponent. Entry Meta keys "tool_call_id" and "exit_code"
// override the widget's own values when non-empty / parseable.
func (cv *ChatViewport) ToolSnapshotForEntry(entry *MessageEntry) (ToolSnapshot, bool) {
	if entry == nil || entry.View == nil {
		return ToolSnapshot{}, false
	}
	tc, ok := entry.View.(*ToolExecutionComponent)
	if !ok || tc == nil {
		return ToolSnapshot{}, false
	}
	snap := tc.Snapshot()
	applyToolSnapshotMeta(&snap, entry.Data.Meta)
	return snap, true
}

func applyToolSnapshotMeta(snap *ToolSnapshot, meta map[string]string) {
	if len(meta) == 0 {
		return
	}
	if id := meta["tool_call_id"]; id != "" {
		snap.ToolCallID = id
	}
	if raw := meta["exit_code"]; raw != "" {
		if code, err := strconv.Atoi(raw); err == nil {
			snap.ExitCode = code
			snap.HasExitCode = true
		}
	}
}

// EntriesSnapshot returns a point-in-time slice of all conversation entries
// with defensive-copied MessageData.Meta maps and special-component tags.
// Runs on the commandLoop (single-owner model read); needs no renderLoop.
func (cv *ChatViewport) EntriesSnapshot() []EntrySnapshot {
	out := make([]EntrySnapshot, 0, cv.Len())
	for i := range cv.entries {
		e := &cv.entries[i]
		es := EntrySnapshot{
			Data: MessageData{ID: e.Data.ID, Type: e.Data.Type, Text: e.Data.Text, Meta: snapshotStringMap(e.Data.Meta)},
			View: e.View,
		}
		es.RawKind, es.RawSummary = entryRawSnapshot(e)
		out = append(out, es)
	}
	return out
}

func entryRawSnapshot(e *MessageEntry) (string, any) {
	switch v := e.View.(type) {
	case *ClarifyCard:
		return "clarify", v.Snapshot()
	case *ToolExecutionComponent:
		snap := v.Snapshot()
		applyToolSnapshotMeta(&snap, e.Data.Meta)
		return "tool", snap
	}
	return "", nil
}

func snapshotStringMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
