// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package docs

import (
	"strings"
	"testing"
)

func TestList_KnownDocs(t *testing.T) {
	list, err := List()
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(list) == 0 {
		t.Fatal("expected at least one embedded doc")
	}

	required := []string{"ARCHITECTURE", "COMMANDS", "CONFIGURATION", "SKILLS", "TOOLS", "WEBUI"}
	found := make(map[string]bool)
	for _, d := range list {
		found[d.Name] = true
	}
	for _, name := range required {
		if !found[name] {
			t.Errorf("missing required doc %q in list: %v", name, list)
		}
	}
}

// TestGet_WebUI documents the web UI end to end through the model-facing path:
// the doc must be readable by name and case-insensitively, and it must carry
// the facts a user cannot guess — the subcommand, the loopback default and the
// auth flag.
func TestGet_WebUI(t *testing.T) {
	content, err := Get("WEBUI")
	if err != nil {
		t.Fatalf("Get(WEBUI) failed: %v", err)
	}
	for _, want := range []string{
		"goa server",
		"127.0.0.1:8080",
		"--server-auth",
		"--insecure-no-auth",
		"--server-read-only",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("WEBUI.md must document %q so the web UI can be used without guessing", want)
		}
	}
	if _, err := Get("webui"); err != nil {
		t.Errorf("Get(webui) must resolve case-insensitively: %v", err)
	}
}

func TestList_UppercaseNames(t *testing.T) {
	list, err := List()
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	for _, d := range list {
		if d.Name != strings.ToUpper(d.Name) {
			t.Errorf("doc name %q should be uppercase", d.Name)
		}
	}
}

func TestList_HasDescription(t *testing.T) {
	list, err := List()
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	for _, d := range list {
		if strings.TrimSpace(d.Description) == "" {
			t.Errorf("doc %q has empty description", d.Name)
		}
		if strings.Contains(d.Description, "documentation") && len(d.Description) < 20 {
			// Generic fallback descriptions are acceptable but we prefer rich ones.
			// This assertion documents that all core docs should have explicit descriptions.
			t.Logf("doc %q uses generic fallback description: %q", d.Name, d.Description)
		}
	}
}

func TestGet_KnownDoc(t *testing.T) {
	content, err := Get("SKILLS")
	if err != nil {
		t.Fatalf("Get(SKILLS) failed: %v", err)
	}
	if !strings.Contains(content, "Skills") {
		t.Errorf("expected SKILLS content to mention Skills, got: %s", content[:200])
	}
}

// TestGet_StripsComments guards the model-facing doc path (read/webfetch
// goa:// URLs): embedded docs carry SPDX headers on disk, but comments must
// never reach the LLM context.
func TestGet_StripsComments(t *testing.T) {
	for _, name := range []string{"SKILLS", "TOOLS", "TUI", "SETUP", "CLI"} {
		content, err := Get(name)
		if err != nil {
			t.Fatalf("Get(%s) failed: %v", name, err)
		}
		for _, banned := range []string{"SPDX-License-Identifier", "Copyright (C)", "<!--"} {
			if strings.Contains(content, banned) {
				t.Errorf("Get(%s) contains %q — comments must be stripped", name, banned)
			}
		}
		if content == "" {
			t.Errorf("Get(%s) returned empty content after stripping", name)
		}
	}
}

// TestGet_GoalsPlanningGuidance pins the goals-enabled planning guidance
// subsection on the model-facing goa://GOALS path.
func TestGet_GoalsPlanningGuidance(t *testing.T) {
	content, err := Get("GOALS")
	if err != nil {
		t.Fatalf("Get(GOALS) failed: %v", err)
	}
	for _, want := range []string{
		"Planning long work as micro-goal queues",
		"completionCriterion",
		"verifyCommand",
		"add_todo",
		"append-only",
		"tools.enabled.goal",
		"tooling off",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("GOALS.md must document %q for goals-enabled planning guidance", want)
		}
	}
}

func TestGet_CaseInsensitive(t *testing.T) {
	content, err := Get("skills")
	if err != nil {
		t.Fatalf("Get(skills) failed: %v", err)
	}
	if content == "" {
		t.Error("expected non-empty content for case-insensitive lookup")
	}
}

func TestGet_UnknownDoc(t *testing.T) {
	_, err := Get("DOES_NOT_EXIST")
	if err == nil {
		t.Fatal("expected error for unknown doc")
	}
}

// TestGet_SSHBashDocs pins the facts an agent needs to author an ssh_bash
// skill without reading tools/sshbash.go: the init recipe contract, the
// secret-substitution rules and the worked press-key → wait → press-key gate.
func TestGet_SSHBashDocs(t *testing.T) {
	tools, err := Get("TOOLS")
	if err != nil {
		t.Fatalf("Get(TOOLS) failed: %v", err)
	}
	for _, want := range []string{
		"ssh_bash",
		"connect", "sessions", "close",
		"${password}", "${user}", "${host}", "${port}",
		"optional",
		"Press ENTER to continue",
		"Continuing in 1 sec",
		"password_env", "password_command",
		"tools.ssh.hosts", "~/.goa/config.yaml",
		"cannot create a host", "restart Goa",
		"host_not_found", "timeout", "ssh_error",
	} {
		if !strings.Contains(tools, want) {
			t.Errorf("TOOLS.md must document %q so an agent can drive ssh_bash without source", want)
		}
	}

	cfg, err := Get("CONFIGURATION")
	if err != nil {
		t.Fatalf("Get(CONFIGURATION) failed: %v", err)
	}
	for _, want := range []string{
		"tools.ssh.hosts", "# ~/.goa/config.yaml",
		"host_key_policy", "accept-new",
		"init_timeout_seconds", "timeout_seconds",
		"SEGFAULT_SSH_PASSWORD",
		"        password_command: \"",
		"Press ENTER to continue",
		"Continuing in 1 sec",
		"restart Goa",
	} {
		if !strings.Contains(cfg, want) {
			t.Errorf("CONFIGURATION.md must document %q so an ssh host entry can be written without source", want)
		}
	}
	if strings.Contains(cfg, "when no config entry exists") {
		t.Error("CONFIGURATION.md must not claim that inline init replaces the mandatory host entry")
	}

	skills, err := Get("SKILLS")
	if err != nil {
		t.Fatalf("Get(SKILLS) failed: %v", err)
	}
	for _, want := range []string{
		"ssh_bash",
		"init",
		"expect",
		"tools.ssh.hosts", "host_not_found", "restart Goa",
		"~/.agents/skills/",
	} {
		if !strings.Contains(skills, want) {
			t.Errorf("SKILLS.md must document %q so an agent can author an ssh_bash skill without source", want)
		}
	}
}

func TestParseGoaURL_Valid(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"goa://SKILLS", "SKILLS"},
		{"goa://SKILLS.md", "SKILLS"},
		{"goa://docs/SKILLS", "SKILLS"},
		{"goa://docs/SKILLS.md", "SKILLS"},
		{"goa://docs/CONFIGURATION.md", "CONFIGURATION"},
	}
	for _, c := range cases {
		got, ok := ParseGoaURL(c.input)
		if !ok {
			t.Errorf("ParseGoaURL(%q) expected ok, got !ok", c.input)
			continue
		}
		if got != c.want {
			t.Errorf("ParseGoaURL(%q) = %q, want %q", c.input, got, c.want)
		}
	}
}

func TestParseGoaURL_Invalid(t *testing.T) {
	cases := []string{
		"",
		"https://example.com/SKILLS.md",
		"goa://",
		"goa://docs/",
		"goa://  ",
	}
	for _, c := range cases {
		got, ok := ParseGoaURL(c)
		if ok {
			t.Errorf("ParseGoaURL(%q) expected !ok, got %q", c, got)
		}
	}
}

// TestGet_CLI pins the command-line manual's content. docs/CLI.md is the
// narrative half of `goa --help` (the option reference and the document index
// are generated from the live flag set and embedded docs), so a mode that is
// missing here is a mode the user cannot discover from the CLI.
func TestGet_CLI(t *testing.T) {
	content, err := Get("CLI")
	if err != nil {
		t.Fatalf("Get(CLI) failed: %v", err)
	}
	for _, want := range []string{
		// Every invocation surface.
		"goa server", "goa mcp", "goa help",
		// Modes and the flags that select them.
		"--prompt", "--prompt-file", "--goal", "--orchestrate", "--acp",
		"--dream", "--export-output", "--check-update", "--perf-load",
		"--with-profiling", "--cpuprofile", "--memprofile", "--trace",
		// Configuration cascade and environment.
		"~/.goa/config.yaml", ".goa/config.yaml", ".goa/config.local.yaml",
		"GOA_HOME", "GOA_SERVER_AUTH_TOKEN", "GOA_CRASH_LOG", "${VAR:-default}",
		// Files a user needs to find again.
		"~/.goa/usage.db", ".goa/crash.log", ".goa/exports/",
		// Headless exit codes: scripts depend on the numbers.
		"`0`", "`1`", "`2`", "`3`", "`4`", "`5`", "`6`",
		// Help topics the generated sections answer.
		"goa help options", "goa help docs",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("CLI.md must document %q", want)
		}
	}
	if _, err := Get("cli"); err != nil {
		t.Errorf("Get(cli) must resolve case-insensitively: %v", err)
	}
}
