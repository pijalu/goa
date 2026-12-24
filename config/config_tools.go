// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package config

import (
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/tools"
)

type EditConfig struct {
	tools.FileToolConfig `yaml:",inline"`
	// AllowFuzzOnEdits enables fuzzy matching for edit search/replace.
	// When true, the tool tries exact match first, then trailing whitespace
	// normalization, then full fuzzy whitespace + auto-reindent.
	// When false, only exact match (after CRLF normalization) is used.
	AllowFuzzOnEdits bool `yaml:"allow_fuzz_on_edits"`
}

// WriteConfig controls write tool behavior.
// Note: write does NOT support fuzzy filename matching — writing to the wrong
// path would cause irreversible data loss. The struct exists for future
// write-specific configuration options.
type WriteConfig struct{}

// PythonConfig controls the embedded gpython interpreter tool.
type PythonConfig struct {
	TimeoutSeconds int `yaml:"timeout_seconds"`
	// Jail confines the embedded interpreter's `os` file API to the project
	// directory and below, matching the bash tool's jail. When false, file
	// operations resolve against the project directory but absolute paths
	// outside it are permitted.
	Jail bool `yaml:"jail"`
}

// ToolMetaConfig controls the core `tool` proxy primitive (operation
// search|exec). The proxy keeps the provider's function-name vocabulary fixed:
// the tool a model wants is named in an argument, so a runtime registration
// (MCP server, plugin, /tools toggle) never changes the wire tool array.
type ToolMetaConfig struct {
	// MaxChainDepth caps nested proxy hops: tool(exec) → inner tool → (nested
	// dispatch, e.g. run_code) → tool(exec) → … Zero selects the built-in
	// default (agentic.DefaultToolDepth). A cap is required because the
	// per-call self-name refusal only blocks direct recursion.
	MaxChainDepth int `yaml:"max_chain_depth"`
}

// RunCodeConfig controls the run_code code-mode dispatch tool (gap TL7).
type RunCodeConfig struct {
	TimeoutSeconds int `yaml:"timeout_seconds"`
	// Jail confines the run_code program's own `os` file API to the project
	// directory and below, matching the python/bash jail. The worker is
	// jailed by default (nil = true); set false explicitly to allow the
	// program's own file operations outside the project. Sub-calls always
	// respect their own tools' jail configuration regardless of this flag.
	Jail *bool `yaml:"jail"`
	// MaxProgramBytes caps the submitted program length. Zero defaults to the
	// tool's built-in cap (200KB).
	MaxProgramBytes int `yaml:"max_program_bytes"`
	// MaxLogResultBytes caps the inline sub-call result bytes stored in the
	// durable dispatch log; oversized results spill to the dispatch spill dir.
	// Zero defaults to the tool's built-in cap (64KB).
	MaxLogResultBytes int `yaml:"max_log_result_bytes"`
}

// BashConfig controls bash tool behavior.
type BashConfig struct {
	BlockedCommands []string `yaml:"blocked_commands"`
	AllowedCommands []string `yaml:"allowed_commands"`
	EnvMaskPatterns []string `yaml:"env_mask_patterns"`
	// CompressOutput controls tool output compression for the bash tool.
	// nil = auto-detect based on provider (local=on, remote=off).
	// Explicit true/false overrides auto-detect.
	CompressOutput *bool `yaml:"compress_output,omitempty"`
	Jail           bool  `yaml:"jail"`
	// MaxOutputBytes caps the byte size of command output returned to the
	// agent. The tail of the output is kept. Zero defaults to 50KB.
	MaxOutputBytes int `yaml:"max_output_bytes"`
	// MaxCaptureBytes aborts commands whose combined stdout/stderr exceeds this
	// limit. Zero defaults to 10 MiB.
	MaxCaptureBytes int `yaml:"max_capture_bytes"`
	// MaxComplexityScore caps the AST complexity score at which a shell command
	// is considered too complex for reliable static analysis. Zero defaults to
	// the analyzer's conservative threshold (50).
	MaxComplexityScore int `yaml:"max_complexity_score"`
	// Shell selects which shell executes bash-tool commands (B48). "bash" (the
	// default) always runs bash regardless of the account's login shell;
	// "user" runs $SHELL (falling back to bash when unset) and the tool
	// description names the resolved shell so the model emits matching syntax.
	Shell string `yaml:"shell"`
	// EnableComplexityAnalysis enables the AST-based complexity analyzer.
	// When enabled, the LLM is told to keep bash scripts simple and avoid
	// dynamic command construction. Disabled by default.
	EnableComplexityAnalysis bool `yaml:"enable_complexity_analysis"`
	// WarnFileEdits prepends a non-blocking hint to the output of shell commands
	// that modify project files (redirects, sed -i, interpreter inline writes),
	// steering the model to the edit tool. Never blocks. nil = enabled
	// (default); set false to silence the hint. Toggleable in /config.
	WarnFileEdits *bool `yaml:"warn_file_edits,omitempty"`
}

// SSHConfig controls SSH bash tool behavior.
type SSHConfig struct {
	Hosts []SSHHostConfig `yaml:"hosts"`
}

// SSHHostConfig configures a single SSH host.
type SSHHostConfig struct {
	ID      string `yaml:"id"`
	Host    string `yaml:"host"`
	Port    int    `yaml:"port"`
	User    string `yaml:"user"`
	KeyFile string `yaml:"key_file"`
	// PasswordEnv names the environment variable that holds the password. The
	// value is read when the session connects, kept in memory for the lifetime of
	// the process, and never written to config, logs, tool output or the model's
	// context.
	PasswordEnv string `yaml:"password_env,omitempty"`
	// PasswordCommand prints the password on stdout, for a keychain lookup. Used
	// only when PasswordEnv is empty.
	PasswordCommand string `yaml:"password_command,omitempty"`
	// KnownHosts overrides the known_hosts file used for verification.
	KnownHosts string `yaml:"known_hosts,omitempty"`
	// HostKeyPolicy is "strict" (default), "accept-new" (trust an unknown key
	// once, still reject a changed one) or "insecure" (no verification).
	HostKeyPolicy string `yaml:"host_key_policy,omitempty"`
	// Init is the login recipe run once per connection: a sequence of
	// expect/send steps that drives whatever interactive gate the host imposes
	// before it yields a usable shell. A skill can ship this recipe.
	Init []SSHInitStep `yaml:"init,omitempty"`
	// Term overrides the TERM requested for the remote pty.
	Term string `yaml:"term,omitempty"`
	// AgentAuth disables ssh-agent authentication when set to false (default on).
	AgentAuth *bool `yaml:"agent_auth,omitempty"`
	// InitTimeoutSeconds bounds one init step's expect wait (default 30).
	InitTimeoutSeconds int `yaml:"init_timeout_seconds,omitempty"`
}

// SSHInitStep is one expect/send pair of a host's login recipe. Send may
// reference ${password}, ${user}, ${host} and ${port}; the password is
// substituted in memory at connect time.
type SSHInitStep struct {
	Expect         string `yaml:"expect"`
	Send           string `yaml:"send"`
	TimeoutSeconds int    `yaml:"timeout_seconds,omitempty"`
	// Optional keeps a step from failing the connect when its Expect never
	// appears.
	Optional bool `yaml:"optional,omitempty"`
}

// SearchConfig controls search tool behavior.
type SearchConfig struct {
	Threads    int      `yaml:"threads"`
	MaxResults int      `yaml:"max_results"`
	Exclude    []string `yaml:"exclude"`
}

// ModeLineSegmentConfig configures optional first-row segment overrides.
// Nil left and right lists preserve the standard two-row footer.
type ModeLineSegmentConfig struct {
	Left  []string `yaml:"left,omitempty"`
	Right []string `yaml:"right,omitempty"`
}

// TUIConfig controls the terminal UI appearance and behavior.
type TUIConfig struct {
	Theme          string                `yaml:"theme"`
	Layout         internal.LayoutName   `yaml:"layout"`
	ShowTimestamps bool                  `yaml:"show_timestamps"`
	Transparency   TransparencyConfig    `yaml:"transparency"`
	ModeLine       ModeLineSegmentConfig `yaml:"modeline,omitempty"`
	Spinner        string                `yaml:"spinner"`
	// SpinnerLocation selects where the busy spinner renders: "chat" (default,
	// in-chat activity line) or "statusbar" (suppress the chat line; the animated
	// frame shows only next to the model in the footer).
	SpinnerLocation string `yaml:"spinner_location,omitempty"`
	// AnimatedTitle animates the terminal window title with the spinner while
	// the agent is working. Default false (2026-07-21: keep the static
	// hexagon title during activities); set to true to opt in.
	AnimatedTitle *bool             `yaml:"animated_title,omitempty"`
	Tools         ToolDisplayConfig `yaml:"tools"`
	History       HistoryConfig     `yaml:"history"`
	FontStyles    FontStylesConfig  `yaml:"font_styles"`
	// MaxScrollbackLines caps the transcript lines kept in the chat viewport
	// (and canvas) for rendering. nil inherits DefaultMaxScrollbackLines;
	// explicit 0 disables the cap (unlimited, the historical behavior).
	MaxScrollbackLines *int `yaml:"max_scrollback_lines,omitempty"`
}

// DefaultMaxScrollbackLines is the default transcript line budget, sized to
// match Ghostty's default 50 MiB scrollback budget (~50 MB / ~1 KiB of cell,
// style-reference, and row metadata per terminal line ≈ 50,000 lines).
const DefaultMaxScrollbackLines = 50000

// EffectiveMaxScrollbackLines returns the transcript line cap (0 = unlimited).
func (c TUIConfig) EffectiveMaxScrollbackLines() int {
	if c.MaxScrollbackLines == nil {
		return DefaultMaxScrollbackLines
	}
	if *c.MaxScrollbackLines < 0 {
		return DefaultMaxScrollbackLines
	}
	return *c.MaxScrollbackLines
}

// AnimatedTitleEnabled reports whether the animated title bar is enabled
// (default false unless explicitly enabled).
func (c TUIConfig) AnimatedTitleEnabled() bool {
	return c.AnimatedTitle != nil && *c.AnimatedTitle
}

// FontStylesConfig toggles SGR font-style support in rendered output
// (markdown, tool help). Italic is opt-out-capable because some terminals
// render it poorly; all styles default to enabled.
type FontStylesConfig struct {
	// Bold enables bold (\e[1m) for **text**. Default true.
	Bold *bool `yaml:"bold,omitempty"`
	// Italic enables italic (\e[3m) for *text* and _text_. Default true.
	Italic *bool `yaml:"italic,omitempty"`
	// Underline enables underline (\e[4m) for links. Default true.
	Underline *bool `yaml:"underline,omitempty"`
	// Strikethrough enables strikethrough (\e[9m) for ~~text~~. Default true.
	Strikethrough *bool `yaml:"strikethrough,omitempty"`
}

// BoldEnabled reports whether bold styling is enabled (default true).
func (f FontStylesConfig) BoldEnabled() bool { return f.Bold == nil || *f.Bold }

// ItalicEnabled reports whether italic styling is enabled (default true).
func (f FontStylesConfig) ItalicEnabled() bool { return f.Italic == nil || *f.Italic }

// UnderlineEnabled reports whether underline styling is enabled (default true).
func (f FontStylesConfig) UnderlineEnabled() bool { return f.Underline == nil || *f.Underline }

// StrikethroughEnabled reports whether strikethrough styling is enabled (default true).
func (f FontStylesConfig) StrikethroughEnabled() bool {
	return f.Strikethrough == nil || *f.Strikethrough
}

// HistoryConfig controls per-session input history loading and search.
type HistoryConfig struct {
	// MaxLoaded is the maximum number of input history entries loaded from
	// all session input history files on startup and session restore.
	// nil or 0 disables history loading entirely. Default is 100.
	MaxLoaded *int `yaml:"max_loaded"`
}

// ToolView is the default display mode for tool blocks in the chat.
type ToolView string

const (
	// ToolViewSummary shows a compact N-line preview of each tool call's
	// input/output (the default).
	ToolViewSummary ToolView = "summary"
	// ToolViewFull shows the complete input/output of every tool call.
	ToolViewFull ToolView = "full"
)

// ToolDisplayConfig controls how tool calls are rendered in the chat.
