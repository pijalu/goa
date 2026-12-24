// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

// Package prompts provides access to Goa's embedded prompt files.
// All prompts/*.md files are embedded at build time and used as system
// prompts for agent modes and pipeline stages.
package prompts

import (
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/pijalu/goa/internal/embeddoc"
)

//go:embed *.md mode/*/*.md pair/*.md task/*.md pipeline/*.md tools/*.md orchestrate/*.md plan/*.md
var embeddedFS embed.FS

// stripLicense removes leading HTML comment blocks (SPDX headers) from prompt
// text: prompts are model-facing and license blocks must not consume LLM
// context.
func stripLicense(data []byte) string {
	return string(embeddoc.StripHTMLComments(data))
}

// LoadPipelinePrompt returns the stage prompt for a pipeline.
func LoadPipelinePrompt(pipelineID, stageID string) (string, error) {
	key := path.Join("pipelines", pipelineID, stageID+".md")
	data, err := embeddedFS.ReadFile(key)
	if err != nil {
		return "", fmt.Errorf("pipeline prompt %s/%s not found: %w", pipelineID, stageID, err)
	}
	return stripLicense(data), nil
}

// LoadTelegramPrompt returns the telegram talk style prompt.
func LoadTelegramPrompt() (string, error) {
	data, err := embeddedFS.ReadFile("telegram.md")
	if err != nil {
		return "", fmt.Errorf("telegram prompt not found: %w", err)
	}
	return stripLicense(data), nil
}

// LoadAgentDrivenPrompt returns the system prompt additions for agent-driven
// multi-agent collaboration (request_review, delegate_to tools).
func LoadAgentDrivenPrompt() (string, error) {
	data, err := embeddedFS.ReadFile("agent_driven.md")
	if err != nil {
		return "", fmt.Errorf("agent driven prompt not found: %w", err)
	}
	return stripLicense(data), nil
}

// LoadAgentDrivenReviewOnlyPrompt returns the agent-driven prompt variant for
// sessions where request_review is available but delegate_to is not.
func LoadAgentDrivenReviewOnlyPrompt() (string, error) {
	data, err := embeddedFS.ReadFile("agent_driven_review_only.md")
	if err != nil {
		return "", fmt.Errorf("agent driven review-only prompt not found: %w", err)
	}
	return stripLicense(data), nil
}

// LoadAgentDrivenDelegateOnlyPrompt returns the agent-driven prompt variant for
// sessions where delegate_to is available but request_review is not.
func LoadAgentDrivenDelegateOnlyPrompt() (string, error) {
	data, err := embeddedFS.ReadFile("agent_driven_delegate_only.md")
	if err != nil {
		return "", fmt.Errorf("agent driven delegate-only prompt not found: %w", err)
	}
	return stripLicense(data), nil
}

// LoadOrchestratePrompt returns an orchestrator prompt template by name. If
// userPromptDir is non-empty and contains orchestrate/<name>.md, that file is
// used instead of the embedded prompt.
func LoadOrchestratePrompt(name, userPromptDir string) (string, error) {
	key := path.Join("orchestrate", name+".md")
	if userPromptDir != "" {
		userPath := filepath.Join(userPromptDir, filepath.FromSlash(key))
		if data, err := os.ReadFile(userPath); err == nil {
			return stripLicense(data), nil
		}
	}
	data, err := embeddedFS.ReadFile(key)
	if err != nil {
		return "", fmt.Errorf("orchestrate prompt %s not found: %w", name, err)
	}
	return stripLicense(data), nil
}

// OrchestrateRolePromptPath is the per-role instruction file an orchestrator
// role picks up from the user prompts dir (prompts.dir, else
// <project>/.goa/prompts): orchestrate/roles/<role>.md. Role files are
// user-defined only (no shipped set) — a project adds a role such as a
// tester by declaring it under orchestrator.roles and, when the inline
// `prompt` is not enough, dropping its instructions there. The role name is
// a single path element: separators or ".." are rejected so a config key
// cannot escape the roles directory.
func OrchestrateRolePromptPath(role string) (string, error) {
	if role == "" || role == ".." || strings.ContainsAny(role, "/\\") {
		return "", fmt.Errorf("invalid orchestrator role name %q", role)
	}
	return path.Join("orchestrate", "roles", role+".md"), nil
}

// LoadOrchestrateRolePrompt loads a per-role instruction file for an
// orchestrator role (see OrchestrateRolePromptPath) from the user prompts
// dir. A missing file is an error (no role instructions) so the caller can
// fall back to the inline orchestrator.roles.<role>.prompt.
func LoadOrchestrateRolePrompt(role, userPromptDir string) (string, error) {
	key, err := OrchestrateRolePromptPath(role)
	if err != nil {
		return "", err
	}
	if userPromptDir == "" {
		return "", fmt.Errorf("orchestrate role prompt %s: no prompts dir", role)
	}
	data, err := os.ReadFile(filepath.Join(userPromptDir, filepath.FromSlash(key)))
	if err != nil {
		return "", fmt.Errorf("orchestrate role prompt %s not found: %w", role, err)
	}
	return stripLicense(data), nil
}

// LoadTeamReviewQuorumPrompt returns the review instruction appended to team
// review rounds so every reviewer emits a parseable last-line verdict marker.
func LoadTeamReviewQuorumPrompt() (string, error) {
	data, err := embeddedFS.ReadFile("team_review_quorum.md")
	if err != nil {
		return "", fmt.Errorf("team review quorum prompt not found: %w", err)
	}
	return stripLicense(data), nil
}

// LoadCompanionReviewEnabledPrompt returns the system prompt addition used
// when companion review is enabled mid-conversation.
func LoadCompanionReviewEnabledPrompt() (string, error) {
	data, err := embeddedFS.ReadFile("companion_review_enabled.md")
	if err != nil {
		return "", fmt.Errorf("companion review enabled prompt not found: %w", err)
	}
	doc, err := embeddoc.ParseDocument(data)
	if err != nil {
		return "", fmt.Errorf("companion review enabled prompt invalid: %w", err)
	}
	return doc.Body, nil
}

// LoadCompanionReviewDisabledPrompt returns the system prompt addition used
// when companion review is disabled mid-conversation.
func LoadCompanionReviewDisabledPrompt() (string, error) {
	data, err := embeddedFS.ReadFile("companion_review_disabled.md")
	if err != nil {
		return "", fmt.Errorf("companion review disabled prompt not found: %w", err)
	}
	doc, err := embeddoc.ParseDocument(data)
	if err != nil {
		return "", fmt.Errorf("companion review disabled prompt invalid: %w", err)
	}
	return doc.Body, nil
}

// LoadPlanPrompt returns the planner system prompt. If userPromptDir is
// non-empty and contains plan/planner.md, that file is used instead.
func LoadPlanPrompt(userPromptDir string) (string, error) {
	key := "plan/planner.md"
	if userPromptDir != "" {
		userPath := filepath.Join(userPromptDir, filepath.FromSlash(key))
		if data, err := os.ReadFile(userPath); err == nil {
			return stripLicense(data), nil
		}
	}
	data, err := embeddedFS.ReadFile(key)
	if err != nil {
		return "", fmt.Errorf("plan prompt not found: %w", err)
	}
	return stripLicense(data), nil
}

// EmbeddedFS returns the embedded filesystem for use by Registry.
func EmbeddedFS() fs.FS { return embeddedFS }
