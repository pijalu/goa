// SPDX-License-Identifier: GPL-3.0-or-later

package config

// ConfigKeySpec describes one settable key pattern and a working example.
type ConfigKeySpec struct {
	Pattern      string `json:"pattern"`
	ExampleKey   string `json:"example_key"`
	ExampleValue string `json:"example_value"`
	Summary      string `json:"summary"`
}

// SettableKeySpecs returns a copy of the settable key catalog shared by
// /config:schema, key completion, and `goa config schema`.
func SettableKeySpecs() []ConfigKeySpec {
	groups := [][]ConfigKeySpec{
		orchestratorKeySpecs(),
		teamKeySpecs(),
		toolBindingKeySpecs(),
		imageGenKeySpecs(),
		compressionKeySpecs(),
		generalKeySpecs(),
	}
	total := 0
	for _, g := range groups {
		total += len(g)
	}
	out := make([]ConfigKeySpec, 0, total)
	for _, g := range groups {
		out = append(out, g...)
	}
	return out
}

func orchestratorKeySpecs() []ConfigKeySpec {
	return []ConfigKeySpec{
		{"orchestrator.roles.*", "orchestrator.roles.tester", `{"model":"m-two","provider":"p-two","thinking_level":"high"}`, "Whole orchestrator role binding (JSON/YAML object)"},
		{"orchestrator.roles.*.model", "orchestrator.roles.coder.model", "m-one", "Model ID (from models[].id) bound to the role"},
		{"orchestrator.roles.*.provider", "orchestrator.roles.coder.provider", "p-one", "Provider ID override for the role"},
		{"orchestrator.roles.*.thinking_level", "orchestrator.roles.coder.thinking_level", "high", "Thinking level override (off|minimal|low|medium|high|xhigh)"},
		{"orchestrator.roles.*.allowed_tools", "orchestrator.roles.coder.allowed_tools", "bash, read", "Comma list or JSON array of allowed tool names"},
		{"orchestrator.roles.*.context_window", "orchestrator.roles.coder.context_window", "128000", "Context window tokens for role workers (0 = model default)"},
		{"orchestrator.roles.*.max_tokens", "orchestrator.roles.coder.max_tokens", "8192", "Compression threshold tokens for role workers (0 = default)"},
		{"orchestrator.roles.*.prompt", "orchestrator.roles.coder.prompt", "Review changes and run tests", "Role-specific instructions appended to role prompt"},
		{"orchestrator.templates.*", "orchestrator.templates.example", `{"topology":"hub","entry_role":"lead","roles":{"lead":{"model":"m-one","provider":"p-one"}}}`, "Whole orchestrator template (JSON/YAML object with topology and roles)"},
		{"orchestrator.templates.*.topology", "orchestrator.templates.duo.topology", "fanout", "Template topology (hub|fanout|pipeline)"},
		{"orchestrator.templates.*.entry_role", "orchestrator.templates.duo.entry_role", "b", "Template entry role name (must exist in template roles)"},
		{"orchestrator.templates.*.roles.*", "orchestrator.templates.duo.roles.c", `{"model":"m-one","provider":"p-one"}`, "Whole role binding inside a template"},
		{"orchestrator.templates.*.roles.*.model", "orchestrator.templates.duo.roles.a.model", "m-two", "Model ID for a template role"},
		{"orchestrator.templates.*.roles.*.provider", "orchestrator.templates.duo.roles.a.provider", "p-two", "Provider ID for a template role"},
		{"orchestrator.templates.*.roles.*.thinking_level", "orchestrator.templates.duo.roles.a.thinking_level", "medium", "Thinking level for a template role"},
		{"orchestrator.templates.*.roles.*.allowed_tools", "orchestrator.templates.duo.roles.a.allowed_tools", "bash, grep", "Allowed tools for a template role"},
		{"orchestrator.templates.*.roles.*.prompt", "orchestrator.templates.duo.roles.a.prompt", "Implement the change", "Prompt instructions for a template role"},
		{"orchestrator.default_template", "orchestrator.default_template", "default", "Default template ID used for new orchestrations"},
		{"orchestrator.pool.max_total_agents", "orchestrator.pool.max_total_agents", "8", "Maximum concurrent pool agents (0 = unlimited)"},
		{"orchestrator.pool.max_agents_per_model.*", "orchestrator.pool.max_agents_per_model.m-one", "2", "Per-model agent cap (model ID key, >= 1)"},
		{"orchestrator.defaults.topology", "orchestrator.defaults.topology", "pipeline", "Default topology (hub|fanout|pipeline)"},
		{"orchestrator.defaults.entry_role", "orchestrator.defaults.entry_role", "coder", "Default entry role name"},
		{"orchestrator.defaults.run_timeout", "orchestrator.defaults.run_timeout", "30m", "Per-run wall-clock timeout duration (e.g. 30m)"},
		{"orchestrator.defaults.activity_timeout", "orchestrator.defaults.activity_timeout", "3m", "Per-run stream activity timeout duration"},
		{"orchestrator.defaults.idle_summarize_seconds", "orchestrator.defaults.idle_summarize_seconds", "120", "Idle summarize delay seconds (0 disables; null clears override)"},
		{"orchestrator.retention.enabled", "orchestrator.retention.enabled", "false", "Enable orchestration run retention pruning"},
		{"orchestrator.retention.days", "orchestrator.retention.days", "14", "Retention days for orchestration runs (>= 0)"},
	}
}

func teamKeySpecs() []ConfigKeySpec {
	return []ConfigKeySpec{
		{"teams.active", "teams.active", "qa-pair", "Active team name from teams.definitions (empty deactivates; saved to project local layer)"},
		{"teams.definitions.*", "teams.definitions.newteam", `{"description":"Example team","main":{"model":"m-one","role":"main"},"companion":{"model":"m-two","role":"reviewer"},"review":"agent"}`, "Whole team definition (JSON/YAML object)"},
		{"teams.definitions.*.description", "teams.definitions.qa-pair.description", "Pair programming team", "Team description"},
		{"teams.definitions.*.review", "teams.definitions.qa-pair.review", "framework", "Review policy (off|agent|framework|gated)"},
		{"teams.definitions.*.delegation", "teams.definitions.qa-pair.delegation", "off", "Delegation policy (agent|off)"},
		{"teams.definitions.*.main.model", "teams.definitions.qa-pair.main.model", "m-two", "Main member model ID (shorthand main)"},
		{"teams.definitions.*.main.provider", "teams.definitions.qa-pair.main.provider", "p-two", "Main member provider ID"},
		{"teams.definitions.*.main.thinking_level", "teams.definitions.qa-pair.main.thinking_level", "medium", "Main member thinking level"},
		{"teams.definitions.*.main.role", "teams.definitions.qa-pair.main.role", "main", "Main member role tag"},
		{"teams.definitions.*.companion.model", "teams.definitions.qa-pair.companion.model", "m-two", "Companion member model ID (shorthand companion)"},
		{"teams.definitions.*.companion.provider", "teams.definitions.qa-pair.companion.provider", "p-two", "Companion member provider ID"},
		{"teams.definitions.*.companion.thinking_level", "teams.definitions.qa-pair.companion.thinking_level", "low", "Companion member thinking level"},
		{"teams.definitions.*.companion.role", "teams.definitions.qa-pair.companion.role", "reviewer", "Companion member role tag"},
		{"teams.definitions.*.members.*.model", "teams.definitions.crew.members.dev.model", "m-one", "Named team member model ID"},
		{"teams.definitions.*.members.*.provider", "teams.definitions.crew.members.dev.provider", "p-one", "Named team member provider ID"},
		{"teams.definitions.*.members.*.role", "teams.definitions.crew.members.dev.role", "worker", "Named team member role tag (main|reviewer|worker)"},
		{"teams.definitions.*.members.*.thinking_level", "teams.definitions.crew.members.dev.thinking_level", "high", "Named team member thinking level"},
		{"teams.definitions.*.members.*.mode", "teams.definitions.crew.members.dev.mode", "coder", "Named team member behavioral mode"},
		{"teams.definitions.*.review_gates.triggers", "teams.definitions.qa-pair.review_gates.triggers", "turn_end, goal_complete", "Review trigger list (comma list or JSON array)"},
		{"teams.definitions.*.review_gates.quorum", "teams.definitions.qa-pair.review_gates.quorum", "any", "Review quorum (all|any)"},
		{"teams.definitions.*.defaults.autonomy", "teams.definitions.qa-pair.defaults.autonomy", "confirm", "Team session autonomy default"},
		{"teams.definitions.*.defaults.turn_budget", "teams.definitions.qa-pair.defaults.turn_budget", "30", "Team turn budget default (>= 0)"},
		{"teams.definitions.*.workflow", "teams.definitions.qa-pair.workflow", `[{"member":"main","prompt":"Plan"},{"member":"companion","prompt":"Review"}]`, "Ordered team workflow stages (JSON/YAML array)"},
	}
}

func toolBindingKeySpecs() []ConfigKeySpec {
	specs := []ConfigKeySpec{
		{"tools.enabled.*", "tools.enabled.agent", "true", "Enable or disable a configurable tool by name (stored at its canonical flag)"},
		{"tools.enabled.ask_user_question", "tools.enabled.ask_user_question", "false", "Enable/disable ask_user_question (persisted inverted on clarify_disabled)"},
		{"tools.enabled.agent_swarm", "tools.enabled.agent_swarm", "true", "Enable/disable agent_swarm tool"},
		{"tools.enabled.delegate_to", "tools.enabled.delegate_to", "true", "Enable/disable delegate_to tool"},
		{"tools.enabled.goal", "tools.enabled.goal", "true", "Enable/disable goal tool"},
		{"tools.enabled.lsp", "tools.enabled.lsp", "true", "Enable/disable lsp tool"},
		{"tools.enabled.request_review", "tools.enabled.request_review", "true", "Enable/disable request_review tool"},
		{"tools.enabled.smartsearch", "tools.enabled.smartsearch", "true", "Enable/disable smartsearch (restart required)"},
		{"tools.smartsearch.enabled", "tools.smartsearch.enabled", "true", "Smartsearch BM25 search switch (restart required)"},
		{"tools.max_inline_bytes", "tools.max_inline_bytes", "0", "Max inline tool result bytes before spill (0 = disabled)"},
		{"tools.strip_ansi", "tools.strip_ansi", "true", "Strip ANSI escapes from tool output"},
		{"tools.bash.enable_complexity_analysis", "tools.bash.enable_complexity_analysis", "true", "Enable bash complexity analysis"},
		{"tools.bash.warn_file_edits", "tools.bash.warn_file_edits", "true", "Warn on file edits via bash"},
		{"tools.bash.jail", "tools.bash.jail", "true", "Enable bash command jail"},
		{"tools.bash.max_complexity_score", "tools.bash.max_complexity_score", "50", "Bash complexity score threshold"},
		{"tools.terminal.sandbox.enabled", "tools.terminal.sandbox.enabled", "true", "Enable terminal sandbox"},
		{"multi_agent.enabled", "multi_agent.enabled", "true", "Enable multi-agent workflow mode"},
		{"multi_agent.pattern", "multi_agent.pattern", "pair", "Multi-agent pattern name"},
		{"multi_agent.max_companion_cycles", "multi_agent.max_companion_cycles", "3", "Maximum companion review cycles"},
		{"multi_agent.companion_model", "multi_agent.companion_model", "m-two", "Companion model ID"},
		{"multi_agent.companion_provider", "multi_agent.companion_provider", "p-two", "Companion provider ID"},
		{"multi_agent.planner_model", "multi_agent.planner_model", "m-two", "Planner model ID"},
		{"multi_agent.planner_provider", "multi_agent.planner_provider", "p-two", "Planner provider ID"},
		{"multi_agent.coder_model", "multi_agent.coder_model", "m-two", "Coder model ID"},
		{"multi_agent.coder_provider", "multi_agent.coder_provider", "p-two", "Coder provider ID"},
		{"multi_agent.explore_model", "multi_agent.explore_model", "m-two", "Explore model ID"},
		{"multi_agent.explore_provider", "multi_agent.explore_provider", "p-two", "Explore provider ID"},
		{"multi_agent.message_timeout", "multi_agent.message_timeout", "60s", "Inter-agent message timeout duration"},
		{"multi_agent.show_inter_agent_messages", "multi_agent.show_inter_agent_messages", "true", "Show inter-agent messages in transcript"},
	}
	specs = append(specs, toolBindingToolSpecs("agent", "coder")...)
	specs = append(specs, toolBindingToolSpecs("agent_swarm", "explore")...)
	specs = append(specs, toolBindingToolSpecs("delegate_to", "companion")...)
	return specs
}

func toolBindingToolSpecs(tool, role string) []ConfigKeySpec {
	base := "tools." + tool
	exRole := base + ".roles." + role
	rolesDesc := "Role name (coder|explore|plan; companion/planner/team members for delegate_to)"
	return []ConfigKeySpec{
		{base + ".provider", base + ".provider", "p-one", "Default provider ID for " + tool + " tool (" + rolesDesc + ")"},
		{base + ".model", base + ".model", "m-one", "Default model ID for " + tool + " tool"},
		{base + ".thinking_level", base + ".thinking_level", "high", "Default thinking level for " + tool + " tool"},
		{base + ".roles.*.model", exRole + ".model", "m-two", "Per-role model binding for " + tool},
		{base + ".roles.*.provider", exRole + ".provider", "p-two", "Per-role provider binding for " + tool},
		{base + ".roles.*.thinking_level", exRole + ".thinking_level", "medium", "Per-role thinking level binding for " + tool},
	}
}

func imageGenKeySpecs() []ConfigKeySpec {
	return []ConfigKeySpec{
		{"tools.image_generation.enabled", "tools.image_generation.enabled", "true", "Master switch for generate_image"},
		{"tools.image_generation.auto_detect", "tools.image_generation.auto_detect", "true", "Discover image models from configured providers"},
		{"tools.image_generation.models", "tools.image_generation.models", "p-one/m-one, p-two/m-two", "Comma list of provider/model refs (entry 0 = default)"},
		{"tools.image_generation.disabled_models", "tools.image_generation.disabled_models", "p-two", "Comma list of model refs or providers to exclude"},
		{"tools.image_generation.output_dir", "tools.image_generation.output_dir", "generated-images", "Output directory for generated images"},
		{"tools.image_generation.save_root", "tools.image_generation.save_root", "project", "Save root policy (project|session)"},
		{"tools.image_generation.overwrite", "tools.image_generation.overwrite", "ask", "Collision policy (ask|always|never)"},
		{"tools.image_generation.default_aspect", "tools.image_generation.default_aspect", "16:9", "Default aspect ratio (e.g. 1:1, 16:9, 9:16)"},
		{"tools.image_generation.default_resolution", "tools.image_generation.default_resolution", "1K", "Default image resolution (1K|2K|4K)"},
		{"tools.image_generation.max_outputs", "tools.image_generation.max_outputs", "1", "Images per call (1-4)"},
		{"tools.image_generation.max_input_images", "tools.image_generation.max_input_images", "2", "Max reference input images per call"},
		{"tools.image_generation.max_input_bytes", "tools.image_generation.max_input_bytes", "20971520", "Max bytes per input image"},
		{"tools.image_generation.timeout_seconds", "tools.image_generation.timeout_seconds", "180", "Provider call timeout seconds"},
		{"tools.image_generation.download_timeout_seconds", "tools.image_generation.download_timeout_seconds", "30", "Input image download timeout seconds"},
		{"tools.image_generation.jail", "tools.image_generation.jail", "inherit", "Image path jail (inherit|true|false)"},
		{"tools.image_generation.image_cost_usd", "tools.image_generation.image_cost_usd", "0.05", "Per-image price in USD (0 = unknown)"},
	}
}

func compressionKeySpecs() []ConfigKeySpec {
	return []ConfigKeySpec{
		{"context_compression.enabled", "context_compression.enabled", "true", "Enable context compression"},
		{"context_compression.strategy", "context_compression.strategy", "summarize", "Primary compression strategy"},
		{"context_compression.threshold_percent", "context_compression.threshold_percent", "70", "Legacy threshold percent (0-100)"},
		{"context_compression.thresholds.soft_percent", "context_compression.thresholds.soft_percent", "20", "Soft compression fill percent (5-100 step 5, 0 disables)"},
		{"context_compression.thresholds.trigger_percent", "context_compression.thresholds.trigger_percent", "60", "Trigger compression fill percent (5-100 step 5, 0 disables)"},
		{"context_compression.thresholds.hard_percent", "context_compression.thresholds.hard_percent", "95", "Hard compression ceiling percent (5-100 step 5)"},
		{"context_compression.strategies.soft", "context_compression.strategies.soft", "tool_elision", "Soft layer strategy"},
		{"context_compression.strategies.trigger", "context_compression.strategies.trigger", "selective", "Trigger layer strategy"},
		{"context_compression.strategies.hard", "context_compression.strategies.hard", "summarize", "Hard layer strategy"},
		{"context_compression.cache_gate", "context_compression.cache_gate", "on", "Cache gate policy (on|off)"},
		{"context_compression.max_tokens", "context_compression.max_tokens", "0", "Explicit context window tokens (0 = auto)"},
		{"context_compression.on_context_error", "context_compression.on_context_error", "true", "React to provider context-length errors with compression"},
		{"context_compression.on_error_strategy", "context_compression.on_error_strategy", "summarize", "Compression strategy on context error"},
		{"context_compression.preserve_recent_turns", "context_compression.preserve_recent_turns", "3", "Recent turns preserved across compression"},
		{"context_compression.idle_summarize.trigger_percent", "context_compression.idle_summarize.trigger_percent", "15", "Idle summarize minimum fill percent"},
		{"context_compression.idle_summarize.delay_seconds", "context_compression.idle_summarize.delay_seconds", "120", "Idle summarize delay seconds (0 disables)"},
		{"context_compression.micro_compaction.enabled", "context_compression.micro_compaction.enabled", "true", "Enable micro compaction"},
		{"context_compression.micro_compaction.keep_recent_messages", "context_compression.micro_compaction.keep_recent_messages", "20", "Recent messages kept by micro compaction"},
		{"context_compression.micro_compaction.min_content_tokens", "context_compression.micro_compaction.min_content_tokens", "200", "Minimum content tokens for micro compaction"},
		{"context_compression.micro_compaction.min_context_ratio", "context_compression.micro_compaction.min_context_ratio", "0.5", "Minimum context ratio for micro compaction"},
		{"context_compression.micro_compaction.cache_miss_threshold", "context_compression.micro_compaction.cache_miss_threshold", "1h", "Cache miss duration threshold (duration string)"},
		{"context_compression.micro_compaction.truncated_marker", "context_compression.micro_compaction.truncated_marker", "[cleared]", "Marker text for truncated tool results"},
		{"context_compression.fresh_window.enabled", "context_compression.fresh_window.enabled", "true", "Enable fresh window compaction"},
		{"context_compression.fresh_window.preserve_recent_turns", "context_compression.fresh_window.preserve_recent_turns", "3", "Recent turns kept across fresh window"},
		{"context_compression.per_model.*.strategy", "context_compression.per_model.m-one.strategy", "hybrid", "Per-model compression strategy (model ID key)"},
		{"context_compression.per_model.*.max_tokens", "context_compression.per_model.m-one.max_tokens", "24576", "Per-model context tokens override"},
		{"context_compression.per_model.*.thresholds.trigger_percent", "context_compression.per_model.m-one.thresholds.trigger_percent", "60", "Per-model trigger fill percent"},
		{"context_compression.per_model.*.thresholds.hard_percent", "context_compression.per_model.m-one.thresholds.hard_percent", "90", "Per-model hard ceiling percent"},
		{"context_compression.per_model.*.idle_summarize.delay_seconds", "context_compression.per_model.m-one.idle_summarize.delay_seconds", "90", "Per-model idle summarize delay seconds"},
	}
}

func generalKeySpecs() []ConfigKeySpec {
	return []ConfigKeySpec{
		{"active_model", "active_model", "m-two", "Active model ID"},
		{"active_provider", "active_provider", "p-two", "Active provider ID"},
		{"thinking_level", "thinking_level", "high", "Alias for thinking_levels.main_agent"},
		{"thinking_levels.default", "thinking_levels.default", "medium", "Default thinking level"},
		{"thinking_levels.main_agent", "thinking_levels.main_agent", "high", "Main agent thinking level"},
		{"thinking_levels.companion", "thinking_levels.companion", "low", "Companion thinking level"},
		{"thinking_levels.planner", "thinking_levels.planner", "medium", "Planner thinking level"},
		{"thinking_levels.coder", "thinking_levels.coder", "high", "Coder thinking level"},
		{"thinking_levels.explore", "thinking_levels.explore", "low", "Explore thinking level"},
		{"mode.default.major", "mode.default.major", "planner", "Default major mode (coder|planner|reviewer|<custom>)"},
		{"mode.plan_file_path", "mode.plan_file_path", ".goa/plan.md", "Path to plan file"},
		{"execution.mode", "execution.mode", "confirm", "Execution autonomy mode (yolo|solo|confirm|review)"},
		{"execution.retries", "execution.retries", "5", "Model request retries"},
		{"execution.auto_save_model", "execution.auto_save_model", "false", "Persist model switches to project config"},
		{"execution.auto_heal_tool_calls", "execution.auto_heal_tool_calls", "true", "Auto-heal malformed tool calls (project layer)"},
		{"execution.max_tool_calls", "execution.max_tool_calls", "100", "Duplicate tool calls per rolling window"},
		{"execution.max_tool_repeat_total", "execution.max_tool_repeat_total", "10", "Total identical tool repeat limit"},
		{"execution.max_tool_repeat", "execution.max_tool_repeat", "8", "Alias for execution.max_tool_repeat_total"},
		{"execution.max_tool_repeat_consecutive", "execution.max_tool_repeat_consecutive", "2", "Consecutive identical tool repeat limit"},
		{"execution.max_tool_error_streak", "execution.max_tool_error_streak", "4", "Consecutive failing calls before loop guard (0 = disabled)"},
		{"execution.tool_call_limit_reset_window", "execution.tool_call_limit_reset_window", "10", "Rolling duplicate window size"},
		{"execution.max_stream_rounds", "execution.max_stream_rounds", "0", "Max LLM rounds per turn (0 = unlimited)"},
		{"execution.max_consecutive_tool_rounds", "execution.max_consecutive_tool_rounds", "15", "Max consecutive tool-only rounds (0 = disabled)"},
		{"execution.activity_timeout", "execution.activity_timeout", "3m", "Stream byte-idle timeout duration (units required, e.g. 3m)"},
		{"execution.activity_warn_after", "execution.activity_warn_after", "1m", "Stall warning lead duration (must be shorter than stall window)"},
		{"execution.loop_auto_resume", "execution.loop_auto_resume", "true", "Auto-resume agent after loop stop"},
		{"execution.loop_auto_resume_message", "execution.loop_auto_resume_message", "Continue after loop stop", "Message sent on loop auto-resume"},
		{"execution.loop_auto_resume_max", "execution.loop_auto_resume_max", "3", "Consecutive auto-resume cap"},
		{"execution.loop_warning", "execution.loop_warning", "8", "Loop warning threshold"},
		{"execution.loop_interrupt", "execution.loop_interrupt", "20", "Loop interrupt threshold"},
		{"execution.disable_thinking_loop_detection", "execution.disable_thinking_loop_detection", "false", "Persistently disable thinking loop detection"},
		{"execution.disable_tool_loop_detection", "execution.disable_tool_loop_detection", "false", "Persistently disable tool loop detection"},
		{"execution.disable_stream_loop_detection", "execution.disable_stream_loop_detection", "false", "Persistently disable stream loop detection"},
		{"execution.disable_thinking_stall_detection", "execution.disable_thinking_stall_detection", "false", "Persistently disable thinking stall watchdog"},
		{"execution.disable_tool_budget", "execution.disable_tool_budget", "true", "Disable tool call budget guard"},
		{"execution.stream_loop_max_repeats", "execution.stream_loop_max_repeats", "3", "Stream-loop repeat threshold (0 = default, >= 2)"},
		{"execution.stream_loop_min_period", "execution.stream_loop_min_period", "20", "Minimum stream-loop repeat unit chars (>= 8)"},
		{"execution.stream_loop_max_strikes", "execution.stream_loop_max_strikes", "5", "Stream-loop detections before stopping turn"},
		{"goals.default_turn_budget", "goals.default_turn_budget", "40", "Default goal turn budget (-1 = unlimited)"},
		{"goals.stall_turns", "goals.stall_turns", "5", "Goal stall watchdog turns (0/-1 = disabled)"},
		{"goals.verify_timeout", "goals.verify_timeout", "2m", "Goal verify command timeout duration"},
		{"goals.done_gate", "goals.done_gate", "verify", "Goal completion gate (verify|evidence|off)"},
		{"server.ui", "server.ui", "chat", "Default goa server UI plane (chat|blocks|cells; applies to future goa server starts — use ?ui=blocks to switch a running tab)"},
		{"tui.theme", "tui.theme", "dark", "TUI theme (dark|light)"},
		{"tui.spinner", "tui.spinner", "line", "Spinner name or none"},
		{"tui.spinner_location", "tui.spinner_location", "statusbar", "Spinner location (chat|statusbar)"},
		{"tui.transparency.show_thinking", "tui.transparency.show_thinking", "true", "Show thinking blocks"},
		{"tui.transparency.thinking_collapsed", "tui.transparency.thinking_collapsed", "true", "Collapse thinking blocks by default"},
		{"logging.level", "logging.level", "debug", "Log level (debug|info|warn|error)"},
		{"logging.file", "logging.file", "goa.log", "Log file path"},
		{"skills.execution_mode", "skills.execution_mode", "subagent", "Skill execution mode (subagent|inline)"},
		{"time_context.enabled", "time_context.enabled", "true", "Inject temporal context"},
		{"time_context.time_zone", "time_context.time_zone", "UTC", "IANA time zone for temporal context"},
		{"time_context.refresh_interval", "time_context.refresh_interval", "60s", "Minimum interval between time readings"},
		{"providers.*.max_retry_delay", "providers.p-one.max_retry_delay", "5m", "Provider retry backoff cap duration"},
		{"providers.*.idle_timeout", "providers.p-one.idle_timeout", "90s", "Provider stream idle timeout duration"},
		{"providers.*.retry_policy.max_retries", "providers.p-one.retry_policy.max_retries", "3", "Provider retry count"},
		{"providers.*.retry_policy.backoff.max_ms", "providers.p-one.retry_policy.backoff.max_ms", "30000", "Provider retry cap in milliseconds"},
	}
}
