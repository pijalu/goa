// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

// Package docs provides access to Goa's embedded documentation files.
// All docs/*.md are embedded at build time and accessible at runtime
// via the /docs command and the "docs:" namespace in DocEngine.
package docs

import (
	"embed"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/pijalu/goa/internal/embeddoc"
)

//go:embed *.md
var embeddedDocs embed.FS

// DocInfo describes a single documentation file.
type DocInfo struct {
	Name        string // e.g., "ARCHITECTURE"
	File        string // e.g., "ARCHITECTURE.md"
	Path        string // e.g., "docs/ARCHITECTURE.md"
	Description string // one-line summary
}

// List returns all available documentation files sorted by name.
func List() ([]DocInfo, error) {
	entries, err := fs.ReadDir(embeddedDocs, ".")
	if err != nil {
		return nil, fmt.Errorf("read embedded docs: %w", err)
	}

	var docs []DocInfo
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".md")
		// Lowercase planning artifacts are repository metadata, not public
		// goa:// documentation entries; public doc names are uppercase.
		if name != strings.ToUpper(name) {
			continue
		}
		docs = append(docs, DocInfo{
			Name:        name,
			File:        entry.Name(),
			Path:        "docs/" + entry.Name(),
			Description: shortDescription(name),
		})
	}

	sort.Slice(docs, func(i, j int) bool {
		return docs[i].Name < docs[j].Name
	})

	return docs, nil
}

// Get returns the content of a documentation file by name (without .md).
// Returns an error if the file is not found. Leading license-header comments
// are stripped: docs are served to the LLM via goa:// URLs and must not carry
// SPDX blocks into its context.
func Get(name string) (string, error) {
	path := name + ".md"
	data, err := embeddedDocs.ReadFile(path)
	if err != nil {
		// Try case-insensitive match for user convenience
		entries, _ := fs.ReadDir(embeddedDocs, ".")
		for _, entry := range entries {
			if strings.EqualFold(entry.Name(), path) {
				data, err = embeddedDocs.ReadFile(entry.Name())
				if err == nil {
					return string(embeddoc.StripHTMLComments(data)), nil
				}
			}
		}
		return "", fmt.Errorf("documentation not found: %s (try /docs to list available)", name)
	}
	return string(embeddoc.StripHTMLComments(data)), nil
}

// ReadDoc reads a documentation file by full filename (e.g., "ARCHITECTURE.md").
// This is the raw embed.FS access for programmatic use.
func ReadDoc(filename string) (string, error) {
	data, err := embeddedDocs.ReadFile(filename)
	if err != nil {
		return "", fmt.Errorf("doc file not found: %s", filename)
	}
	return string(data), nil
}

// FS returns the embedded filesystem for use by other packages.
func FS() embed.FS {
	return embeddedDocs
}

// shortDescription returns a one-line summary for known documentation files.
func shortDescription(name string) string {
	if desc, ok := docDescriptions[name]; ok {
		return desc
	}
	desc := strings.ReplaceAll(name, "-", " ")
	desc = strings.ReplaceAll(desc, "_", " ")
	return strings.ToLower(desc) + " documentation"
}

var docDescriptions = map[string]string{
	"AGENTIC-SDK":           "How Goa wraps the agentic SDK — integration points, observers, events",
	"CLI":                   "Command-line manual — every mode, option, configuration layer and environment variable",
	"USER-GUIDE":            "User guide covering Workflows, Orchestrator, and Companion features",
	"ARCHITECTURE":          "Full system architecture — component design, data flow, subsystem boundaries",
	"COMMANDS":              "Complete command system reference — all built-in commands and usage",
	"CONFIGURATION":         "Configuration cascade, all settings, environment overrides, schema",
	"DEVELOPMENT":           "Development guide — building, testing, debugging, contributing",
	"GOALS":                 "Autonomous goals — lifecycle, budgets, queues, and control commands",
	"LIMITS":                "Limits & defaults reference — every cap, threshold, timeout and built-in default, with keys to customize",
	"MCP":                   "MCP servers — install via CLI or /mcp, global vs project scope, enable/disable",
	"HANDOVER-SPEC":         "Internal design spec for explicit goal handover (pre-implementation proposal)",
	"HOTKEYS":               "Keyboard shortcuts reference — global, editor, selector, and modal keybindings",
	"LOOP-DETECTION":        "Loop detection safeguards — tool-call, stream, and thinking detectors and settings",
	"ORCHESTRATION-DESIGN":  "Historical orchestration microstep execution plan (superseded plan record)",
	"ORCHESTRATION-RESEARCH": "Orchestration research and pre-implementation design decisions (internal notes)",
	"ORCHESTRATOR":          "Orchestrator usage, roles, topologies, and quick start",
	"PLAN":                  "Plan mode — structured work planning with review pager and annotation",
	"PLUGINS":               "JS extensions — create custom tools, commands, and UI elements",
	"PROFILES":              "Agent profiles — built-in profiles, custom profiles, extends inheritance",
	"PROFILING":             "CPU, heap, and execution trace profiling while running Goa",
	"PROVIDER-CACHE":        "Provider prompt cache — keyed vs auto prefix cache, miss detection, goal injection, stability requirements",
	"PROVIDER-CONNECTIVITY": "Provider HTTP connectivity: User-Agent, auth flow, transport config, troubleshooting",
	"PROVIDERS":             "Provider configuration — variants, custom providers, URL templates",
	"SETUP":                 "Installation and setup guide — first-run wizard, provider configuration",
	"SKILL-EXECUTION":       "Skill execution modes, sub-agent isolation, and sub-skills",
	"SKILLS":                "Skills system — built-in skills, custom skills, inline vs sub-agent",
	"TEAMS":                 "Teams of agents — definitions, review policies, quorum gates, delegation, and workflows",
	"TEAMS-PLAN":            "Teams microstep execution plan (internal historical plan)",
	"TOOLS":                 "Tool system reference — all native tools, schemas, examples",
	"TUI":                   "TUI layout and usage — keybindings, panes, transparency features",
	"WEBUI":                 "Web UI (`goa server`) — security model, transports, URLs, browser key map",
	"TUI-REWORK-PROGRESS":   "TUI rework progress tracker — rendering, streaming, tooling fixes status",
	"WORKFLOWS":             "Workflows — pre-defined agent pipelines and task automation",
}

// nonReferenceDocs lists internal planning, progress-tracker, research, and
// pre-implementation design documents embedded alongside user reference docs.
// They are excluded from the <goa_documentation> prompt block because models
// reading historical plans or research notes mistake stale draft steps for
// shipped behavior. List() and Get() still expose them unchanged so explicit
// goa:// links and /docs keep working for backwards compatibility.
var nonReferenceDocs = []string{
	"HANDOVER-SPEC",
	"ORCHESTRATION-DESIGN",
	"ORCHESTRATION-RESEARCH",
	"TEAMS-PLAN",
	"TUI-REWORK-PROGRESS",
}

// IsReferenceDoc reports whether name is an embedded user/developer reference
// doc that should be advertised in the <goa_documentation> prompt section.
// Names are matched case-insensitively after trimming whitespace.
func IsReferenceDoc(name string) bool {
	canonical := strings.ToUpper(strings.TrimSpace(name))
	if canonical == "" || slices.Contains(nonReferenceDocs, canonical) {
		return false
	}
	_, err := fs.Stat(embeddedDocs, canonical+".md")
	return err == nil
}

// ReferenceList returns the sorted names of reference docs to advertise in
// <goa_documentation>. It is a subset of List(); List() itself is unchanged.
func ReferenceList() []string {
	list, err := List()
	if err != nil {
		return nil
	}
	refs := make([]string, 0, len(list))
	for _, d := range list {
		if IsReferenceDoc(d.Name) {
			refs = append(refs, d.Name)
		}
	}
	sort.Strings(refs)
	return refs
}

// LookupDoc tries to find a doc file matching the given query.
// It supports exact name match and case-insensitive prefix match.
func FindDocFile(query string) (DocInfo, error) {
	docs, err := List()
	if err != nil {
		return DocInfo{}, err
	}

	q := strings.ToUpper(strings.ReplaceAll(query, " ", "_"))
	q = strings.ReplaceAll(q, "-", "_")

	// Exact match first
	for _, d := range docs {
		if strings.EqualFold(d.Name, q) {
			return d, nil
		}
	}

	// Prefix match
	for _, d := range docs {
		if strings.HasPrefix(strings.ToUpper(d.Name), q) {
			return d, nil
		}
	}

	return DocInfo{}, fmt.Errorf("no documentation found for %q", query)
}

// ListCategory returns docs matching a prefix. E.g., all agentic docs:
// ListCategory("AGENTIC") returns all docs starting with "AGENTIC".
func ListCategory(prefix string) ([]DocInfo, error) {
	docs, err := List()
	if err != nil {
		return nil, err
	}

	prefix = strings.ToUpper(prefix)
	var filtered []DocInfo
	for _, d := range docs {
		if strings.HasPrefix(strings.ToUpper(d.Name), prefix) {
			filtered = append(filtered, d)
		}
	}

	if len(filtered) == 0 {
		// Fall back to containing the prefix somewhere
		for _, d := range docs {
			if strings.Contains(strings.ToUpper(d.Name), prefix) {
				filtered = append(filtered, d)
			}
		}
	}

	sort.Slice(filtered, func(i, j int) bool {
		return filtered[i].Name < filtered[j].Name
	})

	return filtered, nil
}

// ParseGoaURL extracts a documentation name from a goa:// URL.
// Supported forms: goa://NAME, goa://NAME.md, goa://docs/NAME, goa://docs/NAME.md.
func ParseGoaURL(path string) (string, bool) {
	const prefix = "goa://"
	if !strings.HasPrefix(path, prefix) {
		return "", false
	}
	name := strings.TrimPrefix(path, prefix)
	name = strings.TrimPrefix(name, "docs/")
	name = strings.TrimSuffix(name, ".md")
	name = strings.TrimSpace(name)
	if name == "" {
		return "", false
	}
	return name, true
}

// FilePath returns the relative path for a doc name.
func FilePath(docName string) string {
	return filepath.Join("docs", docName+".md")
}
