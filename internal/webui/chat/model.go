package chat

import (
	"encoding/base64"
	"errors"
	"regexp"
	"strings"
)

const (
	historyPageDefaultLimit = 100
	historyPageMaxLimit     = 200
	historyTailLimit        = 100
	toolInlineOutputBytes   = 32 << 10 // 32 KiB inline Tool.Output cap
	toolOutputChunkBytes    = 64 << 10 // 64 KiB default tool output page

	MaxInteractionTextBytes = 64 << 10 // 64 KiB interaction.respond text cap
	MaxUploadBytes          = 16 << 20 // 16 MiB upload cap

	// Exported mirrors for adapters in internal/app and internal/webui.
	HistoryPageDefaultLimit = historyPageDefaultLimit
	HistoryPageMaxLimit     = historyPageMaxLimit
	HistoryTailLimit        = historyTailLimit
	ToolInlineOutputBytes   = toolInlineOutputBytes
	ToolOutputChunkBytes    = toolOutputChunkBytes
	MaxToolOutputChunkBytes = maxToolOutputChunkBytes

	ScopeNameSession = "session"
	ScopeNameClient  = "client"
)

const maxToolOutputChunkBytes = 262144 // 256 KiB max tool output page

var (
	themeVarKeyRe           = regexp.MustCompile(`^--gchat-[a-z0-9-]+$`)
	themeVarValueRe         = regexp.MustCompile(`^#[0-9a-fA-F]{3}([0-9a-fA-F]{3})?$`)
	errInvalidHistoryCursor = errors.New("invalid history cursor")
)

type Scope int

const (
	ScopeSession Scope = iota // visible/answerable by all session drivers
	ScopeClient               // targeted to Target.ClientID (a client_id ci_<32hex>)
)

type Target struct {
	Scope    Scope
	ClientID string // required when Scope == ScopeClient; must match ^ci_[0-9a-f]{32}$
}

type ModelView struct {
	Provider      string `json:"provider"`
	Model         string `json:"model"`
	Label         string `json:"label"`
	ContextWindow int    `json:"context_window"`
	Vision        bool   `json:"vision"`
	// Tools is an advisory model-capability hint. No trustworthy per-model
	// source exists today (provider.ModelDetails carries none, and the
	// generated catalog only filters on tool support without exposing it), so
	// it stays nil = UNKNOWN and must never be rendered as "unsupported". The
	// authoritative tool catalogue is Snapshot.Tools.
	Tools *bool `json:"tools,omitempty"`
}

type ModelOption struct {
	Provider      string `json:"provider"`
	Model         string `json:"model"`
	Label         string `json:"label"`
	ContextWindow int    `json:"context_window"`
	Vision        bool   `json:"vision"`
	// Tools is advisory and unknown (see ModelView.Tools).
	Tools *bool `json:"tools,omitempty"`
}

// MajorOption mirrors one mode-registry persona for the chat UI: the TUI
// status bar renders the session major (coder, planner, coding-posture, …)
// and the WebUI persona select must offer the same set with the same labels.
type MajorOption struct {
	Major           string `json:"major"`                      // raw ModeState.Major (e.g. "coding-posture")
	Name            string `json:"name"`                       // human label from the mode spec
	Description     string `json:"description,omitempty"`      // one-line summary from the mode spec
	DefaultAutonomy string `json:"default_autonomy,omitempty"` // yolo/solo/confirm/review
}

// ToolOption is one row of the authoritative configurable-tool catalogue that
// every chat surface renders (snapshot + tools.changed op). It is a read model:
// enabling or disabling a tool is a tool.set action, never a field write.
//
// Enabled is the configured switch. Available is whether the live registry
// currently offers the tool. GateReason explains an enabled-but-gated tool that
// a restart cannot fix (generate_image without an image-capable provider).
// RestartRequired marks an enabled tool the live runtime cannot build and no
// gate explains. Every text field is bounded server-side before it reaches the
// wire (NormalizeToolOptions).
type ToolOption struct {
	Name            string `json:"name"`
	Label           string `json:"label"`
	Description     string `json:"description"`
	Enabled         bool   `json:"enabled"`
	Available       bool   `json:"available"`
	GateReason      string `json:"gate_reason,omitempty"`
	RestartRequired bool   `json:"restart_required"`
}

type UsageStats struct {
	InputTokens     int `json:"input_tokens,omitempty"`
	OutputTokens    int `json:"output_tokens,omitempty"`
	CacheReadTokens int `json:"cache_read_tokens,omitempty"`
}

type AttachmentRef struct {
	AttachmentID string `json:"attachment_id"` // 32 lowercase hex chars
	URL          string `json:"url"`           // "/chat/attachments/<id>?s=<urlenc sessionID>"
	Name         string `json:"name"`          // sanitized display basename (<= 120 runes)
	MIME         string `json:"mime"`          // image/png|image/jpeg|image/gif|image/webp (sniffed)
	SizeBytes    int64  `json:"size_bytes"`
}

type Citation struct {
	Index   int    `json:"index"`
	Title   string `json:"title"`
	URL     string `json:"url"`               // http: or https: only (serializer drops others)
	Snippet string `json:"snippet,omitempty"` // plain text, <= 512 runes
}

type DiffLine struct {
	Kind string `json:"kind"` // add | del | ctx | meta
	Text string `json:"text"` // one line WITHOUT trailing newline, ANSI-stripped
}

type ToolItem struct {
	ToolCallID       string     `json:"tool_call_id"`
	Name             string     `json:"name"`
	Status           string     `json:"status"` // pending | running | ok | error | denied | cancelled (6 closed values)
	Args             string     `json:"args"`   // pretty JSON when parseable, ANSI-stripped
	Output           string     `json:"output"` // ANSI-stripped; inline prefix when truncated
	Summary          string     `json:"summary,omitempty"`
	TurnID           string     `json:"turn_id,omitempty"`
	StartedAtMS      int64      `json:"started_at_ms,omitempty"`
	DurationMS       int64      `json:"duration_ms,omitempty"`
	Diff             []DiffLine `json:"diff,omitempty"`
	Citations        []Citation `json:"citations,omitempty"`
	OutputTruncated  bool       `json:"output_truncated,omitempty"`
	OutputTotalBytes int        `json:"output_total_bytes,omitempty"`
}

type ChatItem struct {
	ID              string             `json:"id"`   // decimal MessageData.ID string, unique within epoch
	Kind            string             `json:"kind"` // user | assistant | thinking | tool | goal | orchestration | agent | compaction | clarify | system | command | notice (12 closed values)
	TurnID          string             `json:"turn_id,omitempty"`
	Markdown        string             `json:"markdown,omitempty"`      // user/assistant/command/system body source
	Thinking        string             `json:"thinking,omitempty"`      // assistant thinking trace, or full body when Kind == "thinking"
	Tool            *ToolItem          `json:"tool,omitempty"`          // non-nil iff Kind == "tool"
	Goal            *GoalCard          `json:"goal,omitempty"`          // non-nil iff Kind == "goal"
	Orchestration   *OrchestrationCard `json:"orchestration,omitempty"` // non-nil iff Kind == "orchestration"
	Agent           *AgentInfo         `json:"agent,omitempty"`         // non-nil iff Kind == "agent"
	Attachments     []AttachmentRef    `json:"attachments,omitempty"`
	Citations       []Citation         `json:"citations,omitempty"`
	Links           []string           `json:"links,omitempty"`             // https:// URLs on login notice / link cards
	Meta            map[string]string  `json:"meta,omitempty"`              // bounded known string flags only
	ClientRequestID string             `json:"client_request_id,omitempty"` // prompt.submit idempotency correlation
	CreatedAtMS     int64              `json:"created_at_ms"`
	Streaming       bool               `json:"streaming,omitempty"`
	Provider        string             `json:"provider,omitempty"`
	Model           string             `json:"model,omitempty"`
	Usage           *UsageStats        `json:"usage,omitempty"`
	ErrorText       string             `json:"error_text,omitempty"`
}

type GoalTodoItem struct {
	Title string `json:"title"`
	Done  bool   `json:"done"`
}

type GoalBudget struct {
	TurnsUsed  int   `json:"turns_used,omitempty"`
	TurnsMax   int   `json:"turns_max,omitempty"`
	TokensUsed int   `json:"tokens_used,omitempty"`
	TokensMax  int   `json:"tokens_max,omitempty"`
	WallMS     int64 `json:"wall_ms,omitempty"`
	MaxWallMS  int64 `json:"max_wall_ms,omitempty"`
}

type GoalCard struct {
	GoalID       string         `json:"goal_id"`
	ShortID      string         `json:"short_id,omitempty"`
	Title        string         `json:"title"`
	Objective    string         `json:"objective,omitempty"`
	Status       string         `json:"status"` // active | queued | paused | blocked | complete | budget_limited | cancelled
	Todos        []GoalTodoItem `json:"todos,omitempty"`
	Budget       GoalBudget     `json:"budget"`
	VerifyCmd    string         `json:"verify_command,omitempty"`
	VerifyStatus string         `json:"verify_status,omitempty"`
	VerifyOutput string         `json:"verify_output,omitempty"`
	QueueSummary string         `json:"queue_summary,omitempty"`
	UpdatedAtMS  int64          `json:"updated_at_ms"`
}

type OrchestrationAgentRow struct {
	AgentID    string `json:"agent_id"`
	Name       string `json:"name"`
	Role       string `json:"role,omitempty"`
	Status     string `json:"status"` // queued | running | ok | error | cancelled
	Task       string `json:"task,omitempty"`
	LastOutput string `json:"last_output,omitempty"` // <= 4 KiB plain text tail
}

type OrchestrationCard struct {
	RunID        string                  `json:"run_id"`
	Kind         string                  `json:"kind"` // delegate | team | swarm
	Title        string                  `json:"title"`
	Status       string                  `json:"status"` // running | ok | error | cancelled
	Agents       []OrchestrationAgentRow `json:"agents"`
	Steerable    bool                    `json:"steerable,omitempty"`
	StartedAtMS  int64                   `json:"started_at_ms"`
	FinishedAtMS int64                   `json:"finished_at_ms,omitempty"`
}

type AgentInfo struct {
	Name   string `json:"name"`
	Role   string `json:"role,omitempty"`
	Status string `json:"status"` // main | running | idle | cancelled
}

type SteeringItem struct {
	Index  int    `json:"index"` // Source "steering": raw sq.pending index of non-notice entry (§8.6); Source "followup": index in followups slice
	Text   string `json:"text"`
	Source string `json:"source,omitempty"` // "steering" | "followup"
}

type SessionEntryMeta struct {
	Name         string `json:"name"` // == core.SessionInfo.Name (file stem without .jsonl)
	DateMS       int64  `json:"date_ms"`
	EventCount   int    `json:"event_count"`
	TokenTotal   int    `json:"token_total"`
	FirstMessage string `json:"first_message,omitempty"`
	// Models lists the model IDs the session ran on, in first-use order.
	Models       []string `json:"models,omitempty"`
	HasModelTurn bool     `json:"has_model_turn"`
	Active       bool     `json:"active"`
}

type BranchNode struct {
	ID          string `json:"id"` // session-tree node ID
	ParentID    string `json:"parent_id,omitempty"`
	SessionID   string `json:"session_id"`
	Label       string `json:"label"`
	CreatedAtMS int64  `json:"created_at_ms,omitempty"`
	Active      bool   `json:"active"`
}

type StatusView struct {
	Busy              bool   `json:"busy"`
	Stopping          bool   `json:"stopping"`
	CommandBusy       bool   `json:"command_busy"`
	CommandBusyLabel  string `json:"command_busy_label,omitempty"`
	ReadOnly          bool   `json:"read_only"`
	ReadOnlyReason    string `json:"read_only_reason,omitempty"`
	ThinkingLevel     string `json:"thinking_level"`
	SessionID         string `json:"session_id"`
	ContextTokens     int    `json:"context_tokens"`
	ContextMaxTokens  int    `json:"context_max_tokens"`
	ContextAutoMax    bool   `json:"context_auto_max"`
	TotalInputTokens  int    `json:"total_input_tokens"`
	TotalOutputTokens int    `json:"total_output_tokens"`
	CacheReadTokens   int    `json:"cache_read_tokens"`
	Compactions       int    `json:"compactions"`
	InputHistory      int    `json:"input_history"` // number of prompt-history entries available for Up-arrow recall
	Notice            string `json:"notice,omitempty"`

	// Usage stats mirroring the TUI footer line
	// (↑in ↓out N tok/s CH:avg▸last TC:n p%/max c:m-n). The WebUI status
	// block renders the same figures with webui styling.
	SpeedTokPerSec float64 `json:"speed_tok_per_sec"`
	ToolCalls      int     `json:"tool_calls"`
	CacheHitAvg    float64 `json:"cache_hit_avg"`       // session-wide token-weighted cache-hit % (0 when !cache_hit_seen)
	CacheHitLast   float64 `json:"cache_hit_last"`      // most recent completion's cache-hit %
	CacheHitSeen   bool    `json:"cache_hit_seen"`      // at least one cache-active round observed
	MicroCompacts  int     `json:"micro_compacts"`      // micro-compaction rounds
	CostUSD        float64 `json:"cost_usd,omitempty"`  // session cost when priced
	ShowCost       bool    `json:"show_cost,omitempty"` // pricing known for the active model
	Major          string  `json:"major"`               // session persona (ModeState.Major: coder, coding-posture, …)
	AutonomyLevel  string  `json:"autonomy_level"`      // yolo/solo/confirm/review (TUI wording)
}

type StatusPatch struct {
	Busy              *bool   `json:"busy,omitempty"`
	Stopping          *bool   `json:"stopping,omitempty"`
	CommandBusy       *bool   `json:"command_busy,omitempty"`
	CommandBusyLabel  *string `json:"command_busy_label,omitempty"`
	ReadOnly          *bool   `json:"read_only,omitempty"`
	ReadOnlyReason    *string `json:"read_only_reason,omitempty"`
	ThinkingLevel     *string `json:"thinking_level,omitempty"`
	SessionID         *string `json:"session_id,omitempty"`
	ContextTokens     *int    `json:"context_tokens,omitempty"`
	ContextMaxTokens  *int    `json:"context_max_tokens,omitempty"`
	ContextAutoMax    *bool   `json:"context_auto_max,omitempty"`
	TotalInputTokens  *int    `json:"total_input_tokens,omitempty"`
	TotalOutputTokens *int    `json:"total_output_tokens,omitempty"`
	CacheReadTokens   *int    `json:"cache_read_tokens,omitempty"`
	Compactions       *int    `json:"compactions,omitempty"`
	InputHistory      *int    `json:"input_history,omitempty"`
	Notice            *string `json:"notice,omitempty"`

	SpeedTokPerSec *float64 `json:"speed_tok_per_sec,omitempty"`
	ToolCalls      *int     `json:"tool_calls,omitempty"`
	CacheHitAvg    *float64 `json:"cache_hit_avg,omitempty"`
	CacheHitLast   *float64 `json:"cache_hit_last,omitempty"`
	CacheHitSeen   *bool    `json:"cache_hit_seen,omitempty"`
	MicroCompacts  *int     `json:"micro_compacts,omitempty"`
	CostUSD        *float64 `json:"cost_usd,omitempty"`
	ShowCost       *bool    `json:"show_cost,omitempty"`
	Major          *string  `json:"major,omitempty"`
	AutonomyLevel  *string  `json:"autonomy_level,omitempty"`
}

type ThemePayload struct {
	Mode      string            `json:"mode"`       // "dark" | "light" | "system" (server preference; client pref may override)
	ThemeName string            `json:"theme_name"` // e.g. "goa-dark"
	Vars      map[string]string `json:"vars"`       // "--gchat-*" keys -> #rgb or #rrggbb values only
}

type UIModalData struct {
	ModalID string `json:"modal_id"` // stable server modal ID (hash of kind+title+content, 16 hex)
	Kind    string `json:"kind"`     // info | output | help | diff
	Title   string `json:"title"`
	Content string `json:"content"`          // <= 256 KiB
	Format  string `json:"format,omitempty"` // markdown | plain | pre (default plain)
}

type PluginSegmentView struct {
	ID       string `json:"id"`
	Text     string `json:"text"`
	Priority int    `json:"priority"`
}

type Snapshot struct {
	SessionID           string              `json:"session_id"`
	Epoch               string              `json:"epoch"`
	Seq                 uint64              `json:"seq"`                     // equals Envelope.seq (cutSeq)
	Items               []ChatItem          `json:"items"`                   // newest historyTailLimit (100) in chronological order
	OldestCursor        string              `json:"oldest_cursor,omitempty"` // opaque cursor encoding exclusive boundary before items[0] (encodes items[0].ID); "" when no older items exist
	Status              StatusView          `json:"status"`
	Model               ModelView           `json:"model"`
	AvailableModels     []ModelOption       `json:"available_models"`
	Tools               []ToolOption        `json:"tools"` // authoritative configurable-tool catalogue, non-nil
	ThinkingLevels      []string            `json:"thinking_levels"`
	Mode                string              `json:"mode"`           // normal | plan | auto | orchestrator (active Goa mode label)
	Autonomy            string              `json:"autonomy"`       // manual | supervised | autonomous (mapped from session mode flags)
	Major               string              `json:"major"`          // session persona (ModeState.Major, TUI status-bar wording)
	AutonomyLevel       string              `json:"autonomy_level"` // yolo/solo/confirm/review (TUI wording)
	Majors              []MajorOption       `json:"majors"`         // mode-registry personas for the persona select; non-nil
	ActiveGoal          *GoalCard           `json:"active_goal,omitempty"`
	Steering            []SteeringItem      `json:"steering"`
	Followups           []SteeringItem      `json:"followups"`
	SteerTargets        []AgentInfo         `json:"steer_targets"`        // ["main"] plus active orchestration targets; non-nil
	PendingInteractions []InteractionView   `json:"pending_interactions"` // non-nil; authoritative broker view mirror
	Sessions            []SessionEntryMeta  `json:"sessions"`             // newest 200 from ListSessions, non-nil
	Branches            []BranchNode        `json:"branches"`             // flat session-tree nodes (client builds tree by parent_id), non-nil
	Theme               ThemePayload        `json:"theme"`
	PluginHotkeys       []string            `json:"plugin_hotkeys"` // InvokePluginHotkey-accepted key names, non-nil
	PluginSegments      []PluginSegmentView `json:"plugin_segments"`
	RecentModals        []UIModalData       `json:"recent_modals,omitempty"` // last <= 5 ShowOutputModal payloads for reload continuity
	Spinner             *SpinnerView        `json:"spinner,omitempty"`       // TUI status spinner mirror (issue 12); nil = never emitted
}

type SpinnerView struct {
	// Active mirrors the TUI StatusMsg spinner state: true while the TUI
	// status line is animating (busy), false when idle.
	Active bool `json:"active"`
	// Interval is the frame tick in milliseconds (spinner.Definition.IntervalMS).
	Interval int `json:"interval"`
	// Frames are the animation frames straight from internal/spinner — the
	// webui never invents its own frames.
	Frames []string `json:"frames,omitempty"`
}

// Normalize caps a SpinnerView to the wire contract: bounded frame count and
// frame width, interval clamped into 16..1000ms. Frames from the server's
// spinner registry are already bounded; this guards the client against a
// degenerate op payload.
func (v *SpinnerView) Normalize() *SpinnerView {
	if v == nil {
		return nil
	}
	out := &SpinnerView{Active: v.Active, Interval: v.Interval}
	if out.Interval < 16 {
		out.Interval = 16
	}
	if out.Interval > 1000 {
		out.Interval = 1000
	}
	for i, f := range v.Frames {
		if i >= 64 {
			break
		}
		if len(f) > 48 {
			f = f[:48]
		}
		out.Frames = append(out.Frames, f)
	}
	if !out.Active || len(out.Frames) == 0 {
		out.Frames = nil
		if !out.Active {
			out.Interval = 0
		}
	}
	return out
}

type OptionItem struct {
	Value              string `json:"value"`
	Label              string `json:"label"`
	Description        string `json:"description,omitempty"`
	CompactDescription string `json:"compact_description,omitempty"`
	SearchLabel        string `json:"search_label,omitempty"`
	PreserveOrder      bool   `json:"preserve_order,omitempty"`
	Editable           bool   `json:"editable,omitempty"`
	CloseOnSelect      bool   `json:"close_on_select,omitempty"`
	NonDeletable       bool   `json:"non_deletable,omitempty"`
	Disabled           bool   `json:"disabled,omitempty"`
	Checked            bool   `json:"checked,omitempty"` // sticky toggle display state if derived
	CanDelete          bool   `json:"can_delete,omitempty"`
	CanEdit            bool   `json:"can_edit,omitempty"`
}

type InteractionView struct {
	RequestID        string       `json:"request_id"`
	Version          int64        `json:"version"`
	Kind             string       `json:"kind"`              // selector|prompt|confirm|confirm_multi|clarify|composer_prompt|pager|pty (pager/pty: Phase 2a view-only, only cancel allowed)
	Variant          string       `json:"variant,omitempty"` // tool_approval|sandbox_escalation|goal_mutation|plugin|gate
	Title            string       `json:"title"`
	Body             string       `json:"body,omitempty"`
	BodyFormat       string       `json:"body_format,omitempty"` // markdown|plain|pre
	Options          []OptionItem `json:"options,omitempty"`
	Toggles          []OptionItem `json:"toggles,omitempty"`
	Actions          []OptionItem `json:"actions,omitempty"`
	Current          string       `json:"current,omitempty"`
	InitialText      string       `json:"initial_text,omitempty"`
	Multiline        bool         `json:"multiline,omitempty"`
	Sensitive        bool         `json:"sensitive,omitempty"`
	Sticky           bool         `json:"sticky,omitempty"`
	AllowFreeText    bool         `json:"allow_free_text,omitempty"`
	AllowCancel      bool         `json:"allow_cancel"`
	CanAdd           bool         `json:"can_add,omitempty"`
	CanReorder       bool         `json:"can_reorder,omitempty"`
	Loading          bool         `json:"loading,omitempty"`
	Step             int          `json:"step,omitempty"`
	Total            int          `json:"total,omitempty"`
	Required         bool         `json:"required,omitempty"`
	Scope            string       `json:"scope"` // session|client
	OriginClientID   string       `json:"origin_client_id,omitempty"`
	QueueNote        string       `json:"queue_note,omitempty"`
	PluginID         string       `json:"plugin_id,omitempty"`
	DeadlineUnixMS   int64        `json:"deadline_unix_ms,omitempty"`
	ServerTimeUnixMS int64        `json:"server_time_unix_ms"`
	ToolCallID       string       `json:"tool_call_id,omitempty"`
}

type HistoryPageRequest struct {
	BeforeCursor string `json:"before_cursor,omitempty"`
	Limit        int    `json:"limit,omitempty"`
}

type HistoryPageResult struct {
	Items        []ChatItem `json:"items"`
	OldestCursor string     `json:"oldest_cursor,omitempty"`
	HasMore      bool       `json:"has_more"`
	Epoch        string     `json:"epoch"`
}

type CompletionRequest struct {
	Text        string `json:"text"`
	CursorUTF16 int    `json:"cursor_utf16"`
	ClientSeq   int64  `json:"client_seq"`
	Generation  int64  `json:"generation,omitempty"`
}

type CompletionItem struct {
	Value       string `json:"value"`
	Display     string `json:"display"`
	Description string `json:"description,omitempty"`
	Category    string `json:"category"` // most_used | command | modifier | history | file | other
}

type CompletionResponse struct {
	Items       []CompletionItem `json:"items"`        // non-nil; <= 100 items
	ReplaceFrom int              `json:"replace_from"` // UTF-16 code units
	ReplaceTo   int              `json:"replace_to"`   // UTF-16 code units (= cursor_utf16)
	Trigger     string           `json:"trigger"`      // slash | at | arg | none
	KeepOpen    bool             `json:"keep_open"`
	InsertText  string           `json:"insert_text,omitempty"` // optional full-span override; server omits in v1 so client inserts selected item.value
	Generation  int64            `json:"generation"`
	ClientSeq   int64            `json:"client_seq"`
}

type ToolOutputChunk struct {
	ItemID     string `json:"item_id"`
	Epoch      string `json:"epoch"`
	Offset     int    `json:"offset"`
	TotalBytes int    `json:"total_bytes"`
	Text       string `json:"text"`
	NextOffset int    `json:"next_offset"`
	EOF        bool   `json:"eof"`
}

type PagerPageResult struct {
	ID          string   `json:"id"`
	Offset      int      `json:"offset"`
	Limit       int      `json:"limit"`
	TotalLines  int      `json:"total_lines"`
	Lines       []string `json:"lines"` // non-nil ([] when empty)
	EOF         bool     `json:"eof"`
	ExpiresAtMS int64    `json:"expires_at_ms"`
}

type FilePreviewResult struct {
	Path          string `json:"path"`           // slash-normalized path relative to canonical workspace root
	Name          string `json:"name"`           // filepath.Base of file
	Language      string `json:"language"`       // lowercase ext without dot matching ^[a-z0-9_+-]{1,20}$ else ""
	RequestedLine int    `json:"requested_line"` // sanitized requested line (>=1)
	Line          int    `json:"line"`           // clamped anchor line in [1, max(TotalLines,1)]
	StartLine     int    `json:"start_line"`     // max(1, Line-50)
	EndLine       int    `json:"end_line"`       // min(TotalLines, Line+50)
	TotalLines    int    `json:"total_lines"`    // exact line count when not byte-capped, else line count within read byte cap
	Content       string `json:"content"`        // lines StartLine..EndLine joined by "\n" (no trailing newline added)
	Truncated     bool   `json:"truncated"`      // true when file exceeded maxFilePreviewBytes byte cap
	Epoch         string `json:"epoch"`
}

type SessionPreviewRequest struct {
	Name  string `json:"name"`
	Limit int    `json:"limit,omitempty"` // 0 -> 50; <0 -> validation_error 400; >200 clamp 200
}

type SessionPreviewResult struct {
	Name          string     `json:"name"`
	Title         string     `json:"title"` // first user message truncated to 120 runes or name
	DateMS        int64      `json:"date_ms"`
	EventCount    int        `json:"event_count"`
	TokenTotal    int        `json:"token_total"`
	Items         []ChatItem `json:"items"` // non-nil; last <= limit renderable message items, synthetic IDs "preview-<i>"
	TotalReturned int        `json:"total_returned"`
	Truncated     bool       `json:"truncated"` // true when older renderable messages existed beyond limit
}

// FilterThemeVars returns only CSS custom properties matching the strict
// --gchat-* key and #hex value allowlist (non-nil map).
func FilterThemeVars(vars map[string]string) map[string]string {
	out := make(map[string]string, len(vars))
	for k, v := range vars {
		if themeVarKeyRe.MatchString(k) && themeVarValueRe.MatchString(v) {
			out[k] = v
		}
	}
	return out
}

// MergeStatusPatch applies non-nil fields of patch onto dst.
func MergeStatusPatch(dst *StatusView, patch StatusPatch) {
	if dst == nil {
		return
	}
	for _, apply := range statusPatchAppliers {
		apply(dst, patch)
	}
}

var statusPatchAppliers = []func(*StatusView, StatusPatch){
	func(d *StatusView, p StatusPatch) {
		if p.Busy != nil {
			d.Busy = *p.Busy
		}
	},
	func(d *StatusView, p StatusPatch) {
		if p.Stopping != nil {
			d.Stopping = *p.Stopping
		}
	},
	func(d *StatusView, p StatusPatch) {
		if p.CommandBusy != nil {
			d.CommandBusy = *p.CommandBusy
		}
	},
	func(d *StatusView, p StatusPatch) {
		if p.CommandBusyLabel != nil {
			d.CommandBusyLabel = *p.CommandBusyLabel
		}
	},
	func(d *StatusView, p StatusPatch) {
		if p.ReadOnly != nil {
			d.ReadOnly = *p.ReadOnly
		}
	},
	func(d *StatusView, p StatusPatch) {
		if p.ReadOnlyReason != nil {
			d.ReadOnlyReason = *p.ReadOnlyReason
		}
	},
	func(d *StatusView, p StatusPatch) {
		if p.ThinkingLevel != nil {
			d.ThinkingLevel = *p.ThinkingLevel
		}
	},
	func(d *StatusView, p StatusPatch) {
		if p.SessionID != nil {
			d.SessionID = *p.SessionID
		}
	},
	func(d *StatusView, p StatusPatch) {
		if p.ContextTokens != nil {
			d.ContextTokens = *p.ContextTokens
		}
	},
	func(d *StatusView, p StatusPatch) {
		if p.ContextMaxTokens != nil {
			d.ContextMaxTokens = *p.ContextMaxTokens
		}
	},
	func(d *StatusView, p StatusPatch) {
		if p.ContextAutoMax != nil {
			d.ContextAutoMax = *p.ContextAutoMax
		}
	},
	func(d *StatusView, p StatusPatch) {
		if p.TotalInputTokens != nil {
			d.TotalInputTokens = *p.TotalInputTokens
		}
	},
	func(d *StatusView, p StatusPatch) {
		if p.TotalOutputTokens != nil {
			d.TotalOutputTokens = *p.TotalOutputTokens
		}
	},
	func(d *StatusView, p StatusPatch) {
		if p.CacheReadTokens != nil {
			d.CacheReadTokens = *p.CacheReadTokens
		}
	},
	func(d *StatusView, p StatusPatch) {
		if p.Compactions != nil {
			d.Compactions = *p.Compactions
		}
	},
	func(d *StatusView, p StatusPatch) {
		if p.InputHistory != nil {
			d.InputHistory = *p.InputHistory
		}
	},
	func(d *StatusView, p StatusPatch) {
		if p.Notice != nil {
			d.Notice = *p.Notice
		}
	},
	func(d *StatusView, p StatusPatch) {
		if p.SpeedTokPerSec != nil {
			d.SpeedTokPerSec = *p.SpeedTokPerSec
		}
	},
	func(d *StatusView, p StatusPatch) {
		if p.ToolCalls != nil {
			d.ToolCalls = *p.ToolCalls
		}
	},
	func(d *StatusView, p StatusPatch) {
		if p.CacheHitAvg != nil {
			d.CacheHitAvg = *p.CacheHitAvg
		}
	},
	func(d *StatusView, p StatusPatch) {
		if p.CacheHitLast != nil {
			d.CacheHitLast = *p.CacheHitLast
		}
	},
	func(d *StatusView, p StatusPatch) {
		if p.CacheHitSeen != nil {
			d.CacheHitSeen = *p.CacheHitSeen
		}
	},
	func(d *StatusView, p StatusPatch) {
		if p.MicroCompacts != nil {
			d.MicroCompacts = *p.MicroCompacts
		}
	},
	func(d *StatusView, p StatusPatch) {
		if p.CostUSD != nil {
			d.CostUSD = *p.CostUSD
		}
	},
	func(d *StatusView, p StatusPatch) {
		if p.ShowCost != nil {
			d.ShowCost = *p.ShowCost
		}
	},
	func(d *StatusView, p StatusPatch) {
		if p.Major != nil {
			d.Major = *p.Major
		}
	},
	func(d *StatusView, p StatusPatch) {
		if p.AutonomyLevel != nil {
			d.AutonomyLevel = *p.AutonomyLevel
		}
	},
}

func encodeHistoryCursor(itemID string) string {
	return base64.RawURLEncoding.EncodeToString([]byte("v1:" + itemID))
}

func decodeHistoryCursor(cursor string) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return "", errInvalidHistoryCursor
	}
	s := string(raw)
	if !strings.HasPrefix(s, "v1:") || len(s) <= len("v1:") {
		return "", errInvalidHistoryCursor
	}
	return s[len("v1:"):], nil
}
