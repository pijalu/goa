// SPDX-License-Identifier: GPL-3.0-or-last
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/pijalu/goa/docs"
	"github.com/pijalu/goa/tools"
)

// documentedToolNames is the set of tool names the user-facing inventories can
// surface: every runtime-toggleable tool with its family members expanded, plus
// the always-registered tools that live outside the configurable gate.
func documentedToolNames() []string {
	seen := map[string]bool{}
	var names []string
	add := func(name string) {
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	for _, ct := range tools.ConfigurableTools() {
		for _, member := range ct.MembersOrSelf() {
			add(member)
		}
	}
	for _, always := range []string{"read", "write", "edit", "search", "bash", "tool_search", "run_skill"} {
		add(always)
	}
	return names
}

// TestToolsDoc_CoversEveryToolName pins the model-facing documentation
// contract (bugs.md B51 docs deliverable): docs/TOOLS.md must carry a
// `### `name“ section for EVERY tool the runtime can register.
// /docs <tool> falls back to these sections when a tool has no embedded
// Documentable docs, and the deferred tool_search catalog points the model
// here — a tool without a section is invisible to autonomous discovery.
//
// The heading must name the tool EXACTLY (backtick-quoted), so stale names
// (e.g. `goa_command` for the `goa` tool, `terminal` for `terminals`) fail.
func TestToolsDoc_CoversEveryToolName(t *testing.T) {
	content, err := docs.Get("TOOLS")
	if err != nil {
		t.Fatalf("docs.Get(TOOLS): %v", err)
	}

	for _, name := range documentedToolNames() {
		pattern := `(?m)^### ` + "`" + regexp.QuoteMeta(name) + "`"
		if !regexp.MustCompile(pattern).MatchString(content) {
			t.Errorf("docs/TOOLS.md has no `### \\`%s\\`` section — /docs %s degrades to a placeholder", name, name)
		}
	}
}

// TestDocsEngine_ResolvesEveryToolLongDoc pins the other end of that contract: a
// section in the file is only worth having if `/docs tool:<name>` returns it.
// toolLongDoc's last resort is a generic "see /tools" placeholder, which reads
// like documentation while saying nothing, so every runtime tool name must
// resolve to something better. This is the surface "appears in /docs" means —
// asserted through the engine, not by grepping the file it reads.
func TestDocsEngine_ResolvesEveryToolLongDoc(t *testing.T) {
	engine := &DocEngine{} // no registry: forces the docs/TOOLS.md extraction path

	names := documentedToolNames()
	// Guard against a vacuous pass — an empty or short set would make the loop
	// below assert nothing. generate_image is the tool this contract was
	// written for, so its presence is part of the pin.
	have := map[string]bool{}
	for _, name := range names {
		have[name] = true
	}
	for _, must := range []string{"generate_image", "read", "tool_search"} {
		if !have[must] {
			t.Fatalf("documentedToolNames() is missing %q: %v", must, names)
		}
	}

	for _, name := range names {
		doc, err := engine.LongDoc("tool:" + name)
		if err != nil {
			t.Errorf("/docs tool:%s: %v", name, err)
			continue
		}
		if placeholder := fmt.Sprintf("Tool '%s' — see /tools for details", name); doc == placeholder {
			t.Errorf("/docs tool:%s degrades to the placeholder", name)
			continue
		}
		if !strings.Contains(doc, "# Tool: "+name) {
			t.Errorf("/docs tool:%s does not return its own section", name)
		}
	}
}

// TestToolsDoc_MCPSectionSupportsAutonomousWork pins the autonomous-workflow
// vocabulary in the mcp section: the model must be able to discover how to
// connect a server (config_add), enumerate what it offers (list_servers/
// list_tools), use it (call_tool/read_resource/get_prompt), and load the
// deferred schema (tool_search) — without reading the Go source.
func TestToolsDoc_MCPSectionSupportsAutonomousWork(t *testing.T) {
	content, err := docs.Get("TOOLS")
	if err != nil {
		t.Fatalf("docs.Get(TOOLS): %v", err)
	}
	section := extractSection(content, "mcp")
	if section == "" {
		t.Fatal("docs/TOOLS.md has no mcp section")
	}

	for _, marker := range []string{
		"config_add", "list_servers", "list_tools", "call_tool",
		"read_resource", "get_prompt", "tool_search", "invalid_params",
		"mcp_error",
	} {
		if !strings.Contains(section, marker) {
			t.Errorf("mcp section missing %q — the model cannot learn the autonomous workflow from the docs", marker)
		}
	}
}
