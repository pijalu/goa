// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/pijalu/goa/internal"
)

func (c *Config) Validate() error {
	var ve internal.ValidationError
	c.validateMode(&ve)
	c.validateWorktree(&ve)
	c.validateActiveProvider(&ve)
	c.validateTimeout(&ve)
	c.validateLoopThresholds(&ve)
	c.validateAgenticProviders(&ve)
	c.validateAgenticModels(&ve)
	c.validateContextCompression(&ve)
	c.validateSkillMode(&ve)
	c.validateOrchestrator(&ve)
	appendTeamValidation(&ve, ValidateTeamsSection(c))
	c.validateGoals(&ve)
	c.validatePlan(&ve)
	c.validateMCP(&ve)
	c.validateTools(&ve)
	c.validateToolingBindings(&ve)
	c.validateImageGeneration(&ve)
	c.validateTimeContext(&ve)
	c.validateServer(&ve)
	if ve.HasErrors() {
		return &ve
	}
	return nil
}

// validateTimeContext rejects invalid temporal-context settings at load: a
// malformed refresh interval or an unsupported IANA zone would otherwise fail
// later, silently at injection time.
func (c *Config) validateTimeContext(ve *internal.ValidationError) {
	tc := c.TimeContext
	if !tc.Enabled {
		return
	}
	if tc.RefreshInterval != "" {
		if _, err := time.ParseDuration(tc.RefreshInterval); err != nil {
			ve.Add(fmt.Sprintf("time_context.refresh_interval: must be a duration (e.g. 60s, 5m), got %q", tc.RefreshInterval))
		}
	}
	if tc.TimeZone != "" {
		if _, err := time.LoadLocation(tc.TimeZone); err != nil {
			ve.Add(fmt.Sprintf("time_context.time_zone: unsupported IANA zone %q", tc.TimeZone))
		}
	}
}

// validateTools rejects invalid tool-policy values at load: a negative
// max_inline_bytes would otherwise spill every result.
func (c *Config) validateTools(ve *internal.ValidationError) {
	if c.Tools.MaxInlineBytes < 0 {
		ve.Add(fmt.Sprintf("tools.max_inline_bytes: must be a non-negative integer (got %d)", c.Tools.MaxInlineBytes))
	}
}

// normalizeServerUI canonicalizes a server UI name (trimmed, lowercase).
func normalizeServerUI(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

func validServerUI(s string) bool {
	switch normalizeServerUI(s) {
	case "", "blocks", "chat", "cells":
		return true
	default:
		return false
	}
}

// validateServer rejects unknown server.ui values so an invalid setting is
// surfaced for repair instead of silently coerced to another UI.
func (c *Config) validateServer(ve *internal.ValidationError) {
	if !validServerUI(c.Server.UI) {
		ve.Add(fmt.Sprintf("server.ui: must be one of 'blocks', 'chat', or 'cells' (got %q)", c.Server.UI))
	}
}

func (c *Config) validateMode(ve *internal.ValidationError) {
	switch c.Execution.Mode {
	case internal.ExecutionYolo, internal.ExecutionSolo, internal.ExecutionConfirm, internal.ExecutionReview, "":
		return
	default:
		ve.Add(fmt.Sprintf("execution.mode: must be one of 'yolo', 'solo', 'confirm', or 'review' (got %q)", c.Execution.Mode))
	}
}

func (c *Config) validateWorktree(ve *internal.ValidationError) {
	switch c.Execution.WorktreeMode {
	case internal.WorktreeAlways, internal.WorktreeMultiAgent, "":
		return
	default:
		ve.Add(fmt.Sprintf("execution.worktree_mode: must be 'always' or 'multi_agent' (got %q)", c.Execution.WorktreeMode))
	}
}

// validateMCP validates every configured MCP server entry.
func (c *Config) validateMCP(ve *internal.ValidationError) {
	for name, srv := range c.MCP {
		validateMCPServer(ve, name, srv)
	}
}

// validateMCPServer validates one MCP server definition.
func validateMCPServer(ve *internal.ValidationError, name string, srv MCPServerConfig) {
	prefix := "mcp." + name
	switch srv.Type {
	case MCPTypeLocal:
		if len(srv.Command) == 0 || srv.Command[0] == "" {
			ve.Add(prefix + ": local server requires a non-empty command")
		}
	case MCPTypeRemote:
		validateMCPServerURL(ve, prefix, srv.URL)
	default:
		ve.Add(fmt.Sprintf("%s: type must be %q or %q (got %q)", prefix, MCPTypeLocal, MCPTypeRemote, srv.Type))
	}
	validateMCPServerTimeout(ve, prefix, srv.Timeout)
}

// validateMCPServerURL ensures a remote MCP server has a valid absolute URL.
func validateMCPServerURL(ve *internal.ValidationError, prefix, rawURL string) {
	if rawURL == "" {
		ve.Add(prefix + ": remote server requires a url")
		return
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		ve.Add(fmt.Sprintf("%s: invalid url %q", prefix, rawURL))
	}
}

// validateMCPServerTimeout ensures an MCP server timeout parses as a duration.
func validateMCPServerTimeout(ve *internal.ValidationError, prefix, timeout string) {
	if timeout == "" {
		return
	}
	if _, err := time.ParseDuration(timeout); err != nil {
		ve.Add(fmt.Sprintf("%s: invalid timeout %q: %v", prefix, timeout, err))
	}
}

func (c *Config) validateActiveProvider(ve *internal.ValidationError) {
	if c.ActiveProvider == "" {
		return
	}
	// Skip provider validation if no providers are configured yet
	if len(c.Providers) == 0 {
		return
	}
	for _, p := range c.Providers {
		if p.ID == c.ActiveProvider {
			return
		}
	}
	ve.Add(fmt.Sprintf("active_provider: provider %q not found in providers list", c.ActiveProvider))
}

// durationUnitsHint is appended to duration parse errors: the config FILE
// format requires time units, but the /config UI speaks plain seconds
// ("60"), so a hand-edit copying the UI's style produces a value goa cannot
// parse (bugs.md 2026-09-26: "if units are required — show them"). The hint
// names the expected shape instead of leaving the user with only
// time.ParseDuration's "missing unit" wording.
const durationUnitsHint = " (the config file requires a unit — use \"60s\", \"90s\", \"2m\")"

// durationShapeHint builds the guidance appended to a duration parse error.
// A bare integer — exactly what the plain-seconds /config UI invites — gets
// the corrected value spelled out; anything else gets the generic examples.
func durationShapeHint(value string) string {
	if bareDurationPattern.MatchString(value) {
		return fmt.Sprintf(" (the config file requires a unit — did you mean %q?)", value+"s")
	}
	return durationUnitsHint
}

func (c *Config) validateTimeout(ve *internal.ValidationError) {
	if c.Execution.ActivityTimeout != "" {
		if _, err := time.ParseDuration(c.Execution.ActivityTimeout); err != nil {
			ve.Add(fmt.Sprintf("execution.activity_timeout: cannot parse %q as duration: %v%s", c.Execution.ActivityTimeout, err, durationShapeHint(c.Execution.ActivityTimeout)))
		}
	}
	if c.Execution.ActivityWarnAfter != "" {
		if _, err := time.ParseDuration(c.Execution.ActivityWarnAfter); err != nil {
			ve.Add(fmt.Sprintf("execution.activity_warn_after: cannot parse %q as duration: %v%s", c.Execution.ActivityWarnAfter, err, durationShapeHint(c.Execution.ActivityWarnAfter)))
		}
	}
	// The stall warning must land INSIDE the retry window, but that relationship
	// is deliberately NOT a fatal cross-field rule here: the two keys cascade
	// independently, so a home/config pin of activity_timeout: 30s combined with
	// the shipped activity_warn_after: 30s is a legitimate (and common) state —
	// rejecting it would refuse to start on an existing install. The invariant is
	// enforced where the values are consumed instead: the agent derives two
	// thirds of the window whenever the configured lead is unset, at, or beyond
	// it (see agentic.Agent.effectiveStallWarnAfter), so the warning still
	// precedes the retry it announces.
	for _, p := range c.Providers {
		if p.IdleTimeout == "" {
			continue
		}
		if _, err := time.ParseDuration(p.IdleTimeout); err != nil {
			ve.Add(fmt.Sprintf("providers.%s.idle_timeout: cannot parse %q as duration: %v", p.ID, p.IdleTimeout, err))
		}
	}
}

func (c *Config) validateLoopThresholds(ve *internal.ValidationError) {
	c.validateLoopWarningOrder(ve)
	c.validateToolRepeatThresholds(ve)
	c.validateStreamLoopThresholds(ve)
	c.validateRunawayLoopThreshold(ve)
}

// validateLoopWarningOrder checks warning < interrupt when both are set.
func (c *Config) validateLoopWarningOrder(ve *internal.ValidationError) {
	if c.Execution.LoopWarning <= 0 || c.Execution.LoopInterrupt <= 0 {
		return
	}
	if c.Execution.LoopWarning >= c.Execution.LoopInterrupt {
		ve.Add(fmt.Sprintf("execution.loop_warning (%d) must be less than loop_interrupt (%d)",
			c.Execution.LoopWarning, c.Execution.LoopInterrupt))
	}
}

// validateToolRepeatThresholds checks consecutive must not exceed total.
func (c *Config) validateToolRepeatThresholds(ve *internal.ValidationError) {
	if c.Execution.MaxToolRepeatConsecutive > 0 && c.Execution.MaxToolRepeatTotal > 0 &&
		c.Execution.MaxToolRepeatConsecutive > c.Execution.MaxToolRepeatTotal {
		ve.Add(fmt.Sprintf("execution.max_tool_repeat_consecutive (%d) must not exceed execution.max_tool_repeat_total (%d)",
			c.Execution.MaxToolRepeatConsecutive, c.Execution.MaxToolRepeatTotal))
	}
}

// validateStreamLoopThresholds checks the stream-loop detector knobs.
func (c *Config) validateStreamLoopThresholds(ve *internal.ValidationError) {
	// Stream-loop repeat threshold must be a sane repeat count when set
	// (0 means "use the default"); a single occurrence can never be a loop.
	if c.Execution.StreamLoopMaxRepeats != 0 && c.Execution.StreamLoopMaxRepeats < 2 {
		ve.Add(fmt.Sprintf("execution.stream_loop_max_repeats (%d) must be 0 (default) or >= 2",
			c.Execution.StreamLoopMaxRepeats))
	}
	// Stream-loop minimum period must stay at or above the detector's
	// absolute scan floor (8 chars): below it periods are never scanned, so
	// a smaller configured floor would silently do nothing.
	if c.Execution.StreamLoopMinPeriod != 0 && c.Execution.StreamLoopMinPeriod < 8 {
		ve.Add(fmt.Sprintf("execution.stream_loop_min_period (%d) must be 0 (default 50) or >= 8",
			c.Execution.StreamLoopMinPeriod))
	}
}

// validateRunawayLoopThreshold checks the runaway-loop repeat limit: zero
// means "use the default"; when set it must tolerate at least one repeat
// (negative values are never meaningful).
func (c *Config) validateRunawayLoopThreshold(ve *internal.ValidationError) {
	if c.Execution.RunawayLoopMaxRepeats < 0 {
		ve.Add(fmt.Sprintf("execution.runaway_loop_max_repeats (%d) must be 0 (default 2) or >= 1",
			c.Execution.RunawayLoopMaxRepeats))
	}
	// Loop auto-resume cap: 0 = default; a negative cap is never meaningful.
	if c.Execution.LoopAutoResumeMax < 0 {
		ve.Add(fmt.Sprintf("execution.loop_auto_resume_max (%d) must be 0 (default 3) or >= 1",
			c.Execution.LoopAutoResumeMax))
	}
}

func (c *Config) validateAgenticProviders(ve *internal.ValidationError) {
	for _, p := range c.Providers {
		c.validateProviderIdentity(ve, p)
		c.validateProviderTransport(ve, p)
		c.validateProviderCache(ve, p)
		c.validateProviderRetryDelay(ve, p)
		c.validateProviderRetryPolicy(ve, p)
	}
}

func (c *Config) validateProviderIdentity(ve *internal.ValidationError, p ProviderConfig) {
	if !IsValidAgenticProvider(p.Provider) {
		ve.Add(fmt.Sprintf("providers.%s.provider: unknown agentic provider %q", p.ID, p.Provider))
	}
	if !IsValidAgenticAPI(p.API) {
		ve.Add(fmt.Sprintf("providers.%s.api: unknown agentic API %q", p.ID, p.API))
	}
}

func (c *Config) validateProviderTransport(ve *internal.ValidationError, p ProviderConfig) {
	if p.Transport == "" || p.Transport == AgenticTransportSSE || p.Transport == AgenticTransportWebSocket {
		return
	}
	ve.Add(fmt.Sprintf("providers.%s.transport: must be %q or %q", p.ID, AgenticTransportSSE, AgenticTransportWebSocket))
}

func (c *Config) validateProviderCache(ve *internal.ValidationError, p ProviderConfig) {
	if p.CacheRetention == "" || p.CacheRetention == AgenticCacheRetentionNone ||
		p.CacheRetention == AgenticCacheRetentionShort || p.CacheRetention == AgenticCacheRetentionLong {
		return
	}
	ve.Add(fmt.Sprintf("providers.%s.cache_retention: must be one of none/short/long", p.ID))
}

func (c *Config) validateProviderRetryDelay(ve *internal.ValidationError, p ProviderConfig) {
	if p.MaxRetryDelay == "" {
		return
	}
	if _, err := time.ParseDuration(p.MaxRetryDelay); err != nil {
		ve.Add(fmt.Sprintf("providers.%s.max_retry_delay: cannot parse %q as duration: %v%s", p.ID, p.MaxRetryDelay, err, durationShapeHint(p.MaxRetryDelay)))
	}
}

// durationShapeError collects every duration-typed value in c whose shape the
// loader rejects — the same checks Validate runs for durations (stall pair,
// provider idle timeouts, provider retry-delay caps). The writer guard uses
// it so a config file goa writes can never carry a value the next load would
// refuse (bugs.md 2026-09-26, bare stall values).
func durationShapeError(c *Config) error {
	var ve internal.ValidationError
	c.validateTimeout(&ve)
	for _, p := range c.Providers {
		c.validateProviderRetryDelay(&ve, p)
	}
	if ve.HasErrors() {
		return &ve
	}
	return nil
}

// validateProviderRetryPolicy validates the optional per-provider retry_policy
// block: mode must be normal|always, max_retries non-negative, backoff values
// positive with initial ≤ max and jitter in [0,1], codes non-empty and
// duplicate-free.
func (c *Config) validateProviderRetryPolicy(ve *internal.ValidationError, p ProviderConfig) {
	rp := p.RetryPolicy
	if rp == nil {
		return
	}
	prefix := fmt.Sprintf("providers.%s.retry_policy", p.ID)
	validateRetryPolicyMode(ve, prefix, rp.Mode)
	if rp.MaxRetries < 0 {
		ve.Add(fmt.Sprintf("%s.max_retries: must be >= 0, got %d", prefix, rp.MaxRetries))
	}
	validateRetryPolicyBackoff(ve, prefix, rp.Backoff)
	validateRetryPolicyCodes(ve, prefix, rp.Codes)
}

// validateRetryPolicyMode validates the mode field.
func validateRetryPolicyMode(ve *internal.ValidationError, prefix, mode string) {
	if mode != "" && mode != "normal" && mode != "always" {
		ve.Add(fmt.Sprintf("%s.mode: must be %q or %q, got %q", prefix, "normal", "always", mode))
	}
}

// validateRetryPolicyBackoff validates the backoff schedule fields.
func validateRetryPolicyBackoff(ve *internal.ValidationError, prefix string, b RetryBackoffConfig) {
	if b.InitialMS < 0 {
		ve.Add(fmt.Sprintf("%s.backoff.initial_ms: must be >= 0, got %d", prefix, b.InitialMS))
	}
	if b.MaxMS < 0 {
		ve.Add(fmt.Sprintf("%s.backoff.max_ms: must be >= 0, got %d", prefix, b.MaxMS))
	}
	if b.InitialMS > 0 && b.MaxMS > 0 && b.InitialMS > b.MaxMS {
		ve.Add(fmt.Sprintf("%s.backoff.initial_ms: must be <= max_ms (%d > %d)", prefix, b.InitialMS, b.MaxMS))
	}
	if b.Jitter < 0 || b.Jitter > 1 {
		ve.Add(fmt.Sprintf("%s.backoff.jitter: must be between 0 and 1, got %v", prefix, b.Jitter))
	}
}

// validateRetryPolicyCodes validates the eligible failure-code list.
func validateRetryPolicyCodes(ve *internal.ValidationError, prefix string, codes []string) {
	if len(codes) == 0 {
		return
	}
	seen := make(map[string]struct{}, len(codes))
	for _, code := range codes {
		if code == "" {
			ve.Add(fmt.Sprintf("%s.codes: must contain only non-empty strings", prefix))
			continue
		}
		if _, dup := seen[code]; dup {
			ve.Add(fmt.Sprintf("%s.codes: duplicate code %q", prefix, code))
		}
		seen[code] = struct{}{}
	}
}

func (c *Config) validateAgenticModels(ve *internal.ValidationError) {
	for _, m := range c.Models {
		if !IsValidAgenticAPI(m.API) {
			ve.Add(fmt.Sprintf("models.%s.api: unknown agentic API %q", m.ID, m.API))
		}
		if !IsValidAgenticProvider(m.Provider) {
			ve.Add(fmt.Sprintf("models.%s.provider_name: unknown agentic provider %q", m.ID, m.Provider))
		}
		if m.ThinkingLevel != "" && !isValidThinkingLevel(m.ThinkingLevel) {
			ve.Add(fmt.Sprintf("models.%s.thinking_level: unknown thinking level %q", m.ID, m.ThinkingLevel))
		}
	}
}

func (c *Config) validateContextCompression(ve *internal.ValidationError) {
	cc := c.ContextCompression
	validateIdleSummarize(ve, "context_compression.idle_summarize", cc.IdleSummarize)
	// Idle-summarize values affect runtime behavior even when another model's
	// compression policy is disabled. Validate every override before the legacy
	// global-disable early return so invalid per-model values cannot evade it.
	for id, o := range cc.PerModel {
		validateIdleSummarize(ve, fmt.Sprintf("context_compression.per_model.%s.idle_summarize", id), o.IdleSummarize)
	}
	if !cc.EnabledValue() {
		return
	}
	if !validCompressionStrategy(cc.Strategy) {
		ve.Add(fmt.Sprintf("context_compression.strategy: unknown strategy %q", cc.Strategy))
	}
	if !validCompressionStrategy(cc.OnErrorStrategy) {
		ve.Add(fmt.Sprintf("context_compression.on_error_strategy: unknown strategy %q", cc.OnErrorStrategy))
	}
	validateLayerStrategies(ve, "context_compression.strategies", cc.Strategies)
	validateCacheGate(ve, "context_compression.cache_gate", cc.CacheGate)
	if cc.ThresholdPercent < 0 || cc.ThresholdPercent > 100 {
		ve.Add(fmt.Sprintf("context_compression.threshold_percent: must be 0-100 (got %d)", cc.ThresholdPercent))
	}
	validateCompressionThresholds(ve, "context_compression.thresholds", cc.Thresholds)
	validateToolResultPruning(ve, "context_compression.tool_result_pruning", cc.ToolResultPruning)
	validateFreshWindow(ve, "context_compression.fresh_window", cc.FreshWindow)
	for id, o := range cc.PerModel {
		c.validateCompressionOverride(ve, id, o)
	}
}

func validateIdleSummarize(ve *internal.ValidationError, path string, s IdleSummarizeSettings) {
	if s.TriggerPercent != nil && (*s.TriggerPercent < 0 || *s.TriggerPercent > 100) {
		ve.Add(fmt.Sprintf("%s.trigger_percent: must be 0-100 (got %d)", path, *s.TriggerPercent))
	}
	if s.DelaySeconds == nil {
		return
	}
	if *s.DelaySeconds < 0 {
		ve.Add(fmt.Sprintf("%s.delay_seconds: must be >= 0 (got %d)", path, *s.DelaySeconds))
		return
	}
	const maxDelaySeconds = int64(time.Duration(1<<63-1) / time.Second)
	if int64(*s.DelaySeconds) > maxDelaySeconds {
		ve.Add(fmt.Sprintf("%s.delay_seconds: duration overflows time.Duration (got %d)", path, *s.DelaySeconds))
	}
}

// validateToolResultPruning checks the tool-result pruner budgets (CX1):
// negative values are rejected, and head + marker + tail must fit within the
// threshold so every pruned result lands within budget and the pass stays
// idempotent (dsh compaction-tool-result-pruner config rule). The marker is
// 39 runes ("\n\n[... tool result middle pruned ...]\n\n"); the constant
// mirrors agentic.PruneMarker to keep config free of an SDK import.
func validateToolResultPruning(ve *internal.ValidationError, path string, s ToolResultPruningSettings) {
	const markerChars = 39
	if s.ThresholdChars < 0 || s.HeadChars < 0 || s.TailChars < 0 {
		ve.Add(fmt.Sprintf("%s: values must be non-negative (got threshold=%d head=%d tail=%d)",
			path, s.ThresholdChars, s.HeadChars, s.TailChars))
		return
	}
	threshold := s.ThresholdChars
	if threshold == 0 {
		threshold = 8192
	}
	if s.HeadChars+markerChars+s.TailChars > threshold {
		ve.Add(fmt.Sprintf("%s: head_chars + marker + tail_chars (%d) must be at most threshold_chars (%d)",
			path, s.HeadChars+markerChars+s.TailChars, threshold))
	}
}

// validateLayerStrategies checks the per-layer strategy names; any strategy
// is allowed on any layer (the soft layer defaults to micro).
func validateLayerStrategies(ve *internal.ValidationError, path string, s CompressionLayerStrategiesConfig) {
	if !validCompressionStrategy(s.Soft) {
		ve.Add(fmt.Sprintf("%s.soft: unknown strategy %q", path, s.Soft))
	}
	if !validCompressionStrategy(s.Trigger) {
		ve.Add(fmt.Sprintf("%s.trigger: unknown strategy %q", path, s.Trigger))
	}
	if !validCompressionStrategy(s.Hard) {
		ve.Add(fmt.Sprintf("%s.hard: unknown strategy %q", path, s.Hard))
	}
}

// validateCacheGate checks the cache-gate toggle ("on"|"off"|inherit).
func validateCacheGate(ve *internal.ValidationError, path, v string) {
	if v != "" && v != "on" && v != "off" {
		ve.Add(fmt.Sprintf("%s: must be \"on\" or \"off\" (got %q)", path, v))
	}
}

// validCompressionStrategy reports whether s is empty (inherit) or a known
// compression strategy.
func validCompressionStrategy(s string) bool {
	switch s {
	case "", AgenticCompressionToolElision, AgenticCompressionSelective, AgenticCompressionSummarize, AgenticCompressionHybrid, AgenticCompressionMicro, AgenticCompressionFreshWindow:
		return true
	}
	return false
}

// validateFreshWindow checks the fresh_window strategy settings (Codex Phase
// 2b.3): the preservation tail must be non-negative (0 = inherit).
func validateFreshWindow(ve *internal.ValidationError, path string, s FreshWindowSettings) {
	if s.PreserveRecentTurns < 0 {
		ve.Add(fmt.Sprintf("%s.preserve_recent_turns: must be >= 0 (got %d)", path, s.PreserveRecentTurns))
	}
}

// validateCompressionOverride validates one per-model override entry.
func (c *Config) validateCompressionOverride(ve *internal.ValidationError, id string, o ModelCompressionOverride) {
	prefix := fmt.Sprintf("context_compression.per_model.%s", id)
	if c.GetModelByID(id) == nil {
		ve.Add(fmt.Sprintf("%s: no model with id %q is configured", prefix, id))
	}
	if o.ThresholdPercent < 0 || o.ThresholdPercent > 100 {
		ve.Add(fmt.Sprintf("%s.threshold_percent: must be 0-100 (got %d)", prefix, o.ThresholdPercent))
	}
	validateCompressionThresholds(ve, prefix+".thresholds", o.Thresholds)
	validateLayerStrategies(ve, prefix+".strategies", o.Strategies)
	validateCacheGate(ve, prefix+".cache_gate", o.CacheGate)
	if !validCompressionStrategy(o.Strategy) {
		ve.Add(fmt.Sprintf("%s.strategy: unknown strategy %q", prefix, o.Strategy))
	}
}

// validateCompressionThresholds checks levels (5-100 in 5% increments, 0 to
// disable the layer, -1 accepted as a legacy disable spelling) and ordering
// (soft ≤ trigger ≤ hard) for a thresholds block.
func validateCompressionThresholds(ve *internal.ValidationError, path string, t CompressionThresholdsConfig) {
	validateCompressionLevel(ve, path+".soft_percent", t.SoftPercent)
	validateCompressionLevel(ve, path+".trigger_percent", t.TriggerPercent)
	validateCompressionLevel(ve, path+".hard_percent", t.HardPercent)
	validateThresholdOrder(ve, path, "soft_percent", t.SoftPercent, "trigger_percent", t.TriggerPercent)
	validateThresholdOrder(ve, path, "trigger_percent", t.TriggerPercent, "hard_percent", t.HardPercent)
	validateThresholdOrder(ve, path, "soft_percent", t.SoftPercent, "hard_percent", t.HardPercent)
}

// validateCompressionLevel checks one compression level: 0 disables the
// layer, -1 is a legacy disable spelling, otherwise 5-100 in 5% increments.
func validateCompressionLevel(ve *internal.ValidationError, path string, v int) {
	if v == 0 || v == -1 {
		return
	}
	if v < 5 || v > 100 || v%5 != 0 {
		ve.Add(fmt.Sprintf("%s: must be 5-100 in 5%% increments, 0 to disable (got %d)", path, v))
	}
}

func validateThresholdOrder(ve *internal.ValidationError, path, loName string, lo int, hiName string, hi int) {
	if lo > 0 && hi > 0 && lo > hi {
		ve.Add(fmt.Sprintf("%s: %s (%d) must be ≤ %s (%d)", path, loName, lo, hiName, hi))
	}
}

func (c *Config) validateSkillMode(ve *internal.ValidationError) {
	if c.Skills.ExecutionMode == "" {
		return
	}
	if c.Skills.ExecutionMode != AgenticSkillModeSubAgent && c.Skills.ExecutionMode != AgenticSkillModeInline {
		ve.Add(fmt.Sprintf("skills.execution_mode: must be %q or %q", AgenticSkillModeSubAgent, AgenticSkillModeInline))
	}
}

// Orchestrator topology values accepted by the per-run selector.
const (
	OrchestratorTopologyHub      = "hub"
	OrchestratorTopologyFanout   = "fanout"
	OrchestratorTopologyPipeline = "pipeline"
)

func (c *Config) validateOrchestrator(ve *internal.ValidationError) {
	oc := c.Orchestrator
	validateTopology(ve, "orchestrator.defaults.topology", oc.Defaults.Topology)
	knownModels := modelIDs(c.Models)
	skipModelCheck := len(knownModels) == 0
	validateRoles(ve, "orchestrator.roles", oc.Roles, knownModels, skipModelCheck)
	validateOrchestratorTemplates(ve, oc, knownModels, skipModelCheck)
	validatePool(ve, oc.Pool)
	if oc.Retention.Days < 0 {
		ve.Add(fmt.Sprintf("orchestrator.retention.days: must be >= 0 (got %d)", oc.Retention.Days))
	}
	if s := oc.Defaults.IdleSummarizeSeconds; s != nil && *s < 0 {
		ve.Add(fmt.Sprintf("orchestrator.defaults.idle_summarize_seconds: must be >= 0 (got %d; 0 disables)", *s))
	}
}

func validateTopology(ve *internal.ValidationError, path, topology string) {
	switch topology {
	case "", OrchestratorTopologyHub, OrchestratorTopologyFanout, OrchestratorTopologyPipeline:
	default:
		ve.Add(fmt.Sprintf("%s: must be %q, %q, or %q (got %q)",
			path, OrchestratorTopologyHub, OrchestratorTopologyFanout, OrchestratorTopologyPipeline, topology))
	}
}

func validateOrchestratorTemplates(ve *internal.ValidationError, oc OrchestratorConfig, known map[string]struct{}, skipModelCheck bool) {
	if oc.DefaultTemplate != "" {
		if _, ok := EffectiveOrchestratorTemplates(oc)[oc.DefaultTemplate]; !ok {
			ve.Add(fmt.Sprintf("orchestrator.default_template: template %q not found", oc.DefaultTemplate))
		}
	}
	if oc.Defaults.EntryRole != "" {
		if err := ValidateOrchestratorRoleName(oc.Defaults.EntryRole); err != nil {
			ve.Add(fmt.Sprintf("orchestrator.defaults.entry_role: %v", err))
		}
	}
	ids := make([]string, 0, len(oc.Templates))
	for id := range oc.Templates {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		prefix := "orchestrator.templates." + id
		if err := ValidateOrchestratorTemplateID(id); err != nil {
			ve.Add(fmt.Sprintf("%s: %v", prefix, err))
		}
		validateOrchestratorTemplate(ve, prefix, oc.Templates[id], known, skipModelCheck)
	}
}

func validateOrchestratorTemplate(ve *internal.ValidationError, prefix string, tmpl OrchestratorTemplate, known map[string]struct{}, skipModelCheck bool) {
	if tmpl.Topology == "" {
		ve.Add(fmt.Sprintf("%s.topology: must be %q, %q, or %q", prefix,
			OrchestratorTopologyHub, OrchestratorTopologyFanout, OrchestratorTopologyPipeline))
	} else {
		validateTopology(ve, prefix+".topology", tmpl.Topology)
	}
	if len(tmpl.Roles) == 0 {
		ve.Add(fmt.Sprintf("%s.roles: must contain at least one role", prefix))
	}
	if tmpl.EntryRole != "" {
		want := CanonicalOrchestratorRoleName(tmpl.EntryRole)
		found := false
		for name := range tmpl.Roles {
			if CanonicalOrchestratorRoleName(name) == want {
				found = true
				break
			}
		}
		if !found {
			ve.Add(fmt.Sprintf("%s.entry_role: role %q not found in template roles", prefix, tmpl.EntryRole))
		}
	}
	validateRoles(ve, prefix+".roles", tmpl.Roles, known, skipModelCheck)
}

func modelIDs(models []ModelConfig) map[string]struct{} {
	ids := make(map[string]struct{}, len(models))
	for _, model := range models {
		ids[model.ID] = struct{}{}
	}
	return ids
}

// isValidThinkingLevel reports whether level is one of the accepted
// thinking-level values for models[].thinking_level and
// orchestrator.roles.<role>.thinking_level (empty is "unset", checked by the
// caller). It mirrors the models[] vocabulary; "max" is a provider-native
// level mapped through thinking_level_native_map, not a Goa-level value.
func isValidThinkingLevel(level string) bool {
	switch level {
	case AgenticThinkingOff, AgenticThinkingMinimal, AgenticThinkingLow,
		AgenticThinkingMedium, AgenticThinkingHigh, AgenticThinkingXHigh:
		return true
	}
	return false
}

// validateThinkingLevelValue returns a validation error for an unknown
// thinking level, or nil for a valid or unset one. Shared by every config
// surface that accepts a thinking level so the vocabulary cannot drift.
func validateThinkingLevelValue(level string) error {
	if level == "" || isValidThinkingLevel(level) {
		return nil
	}
	return fmt.Errorf("unknown thinking level %q", level)
}

func validateRoles(ve *internal.ValidationError, prefix string, roles map[string]OrchestratorRole, known map[string]struct{}, skipModelCheck bool) {
	if dup, ok := DuplicateOrchestratorRoleName(roles); ok {
		ve.Add(fmt.Sprintf("%s: duplicate role name %q (role names are case-insensitive)", prefix, dup))
	}
	for _, name := range sortedRoleNames(roles) {
		validateRole(ve, prefix+"."+name, roles[name], known, skipModelCheck)
	}
}

func sortedRoleNames(roles map[string]OrchestratorRole) []string {
	names := make([]string, 0, len(roles))
	for name := range roles {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func validateRole(ve *internal.ValidationError, rolePath string, role OrchestratorRole, known map[string]struct{}, skipModelCheck bool) {
	if role.Model == "" {
		ve.Add(fmt.Sprintf("%s.model: must be set", rolePath))
		return
	}
	if !skipModelCheck && role.Model != ModelMain {
		if _, ok := known[role.Model]; !ok {
			ve.Add(fmt.Sprintf("%s.model: model %q not found in models list", rolePath, role.Model))
		}
	}
	if role.ContextWindow < 0 {
		ve.Add(fmt.Sprintf("%s.context_window: must be >= 0 (got %d)", rolePath, role.ContextWindow))
	}
	if role.MaxTokens < 0 {
		ve.Add(fmt.Sprintf("%s.max_tokens: must be >= 0 (got %d)", rolePath, role.MaxTokens))
	}
	if err := validateThinkingLevelValue(role.ThinkingLevel); err != nil {
		ve.Add(fmt.Sprintf("%s.thinking_level: %v", rolePath, err))
	}
}

func validatePool(ve *internal.ValidationError, pool OrchestratorPoolConfig) {
	if pool.MaxTotalAgents < 0 {
		ve.Add(fmt.Sprintf("orchestrator.pool.max_total_agents: must be >= 0 (got %d)", pool.MaxTotalAgents))
	}
	for model, count := range pool.MaxAgentsPerModel {
		if count < 1 {
			ve.Add(fmt.Sprintf("orchestrator.pool.max_agents_per_model.%s: must be >= 1 (got %d)", model, count))
		}
	}
}

func (c *Config) validateGoals(ve *internal.ValidationError) {
	gr := c.Goals.Retention
	if gr.Days < 0 {
		ve.Add(fmt.Sprintf("goals.retention.days: must be >= 0 (got %d)", gr.Days))
	}
	switch strings.ToLower(strings.TrimSpace(c.Goals.DoneGate)) {
	case "", "verify", "evidence", "off":
	default:
		ve.Add(fmt.Sprintf("goals.done_gate: must be verify, evidence, or off (got %q)", c.Goals.DoneGate))
	}
	if n := c.Goals.MaxVerifyFailures; n < -1 {
		ve.Add(fmt.Sprintf("goals.max_verify_failures: must be >= -1 (got %d)", n))
	}
	if n := c.Goals.StallTurns; n < -1 {
		ve.Add(fmt.Sprintf("goals.stall_turns: must be >= -1 (got %d)", n))
	}
	if n := c.Goals.DefaultTurnBudget; n < -1 {
		ve.Add(fmt.Sprintf("goals.default_turn_budget: must be >= -1 (got %d)", n))
	}
	judge := strings.ToLower(strings.TrimSpace(c.Goals.Judge))
	if judge != "" && judge != "off" && judge != "same" && !strings.HasPrefix(judge, "model:") {
		ve.Add(fmt.Sprintf("goals.judge: must be off, same, or model:<id> (got %q)", c.Goals.Judge))
	}
}

func (c *Config) validatePlan(ve *internal.ValidationError) {
	pr := c.Plan.Retention
	if pr.Days < 0 {
		ve.Add(fmt.Sprintf("plan.retention.days: must be >= 0 (got %d)", pr.Days))
	}
}
