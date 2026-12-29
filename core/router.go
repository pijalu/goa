// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"fmt"
	"strings"
)

// DocSuffix indicates whether the user is requesting documentation.
type DocSuffix int

const (
	DocSuffixNone  DocSuffix = 0 // execute the command
	DocSuffixShort DocSuffix = 1 // /command?  → short help
	DocSuffixLong  DocSuffix = 2 // /command?? → long help
)

// RouteResult holds the result of routing a user input.
type RouteResult struct {
	Command  Command
	Args     []string
	DocLevel DocSuffix
	IsHelp   bool   // true if the user asked for help on a command
	CmdName  string // original command name (for not-found messages)
	// RawInput is the original input line passed to Parse (including leading
	// '/'), preserved so commands can reconstruct free-text arguments that
	// contain colons (URLs, paths) without losing spacing.
	RawInput string
}

// CommandRouter parses user input and routes it to the appropriate
// command or documentation engine.
type CommandRouter struct {
	registry *CommandRegistry
	docEng   *DocEngine
	aliases  map[string]string // user-defined command aliases
}

// NewCommandRouter creates a router with the given registry and doc engine.
func NewCommandRouter(registry *CommandRegistry, docEng *DocEngine) *CommandRouter {
	return &CommandRouter{
		registry: registry,
		docEng:   docEng,
	}
}

// Registry returns the underlying command registry.
func (r *CommandRouter) Registry() *CommandRegistry {
	return r.registry
}

// SetAliases configures user-defined command aliases for the router.
// The map keys are alias names, values are the target command invocation
// (e.g. "n" → "session:new"). Aliases are resolved in Parse before looking
// up the command in the registry.
func (r *CommandRouter) SetAliases(aliases map[string]string) {
	r.aliases = aliases
}

// SpaceArgsCapable is an optional command interface for commands with a
// multi-word subcommand grammar (such as /team run <name> <task>) that also
// accept a space separator between command and first subcommand even when the
// line contains no colon. Commands that do not implement it (or return false)
// remain strictly colon-only per TestRouterParseSpaceOnly.
type SpaceArgsCapable interface {
	AcceptsSpaceArgs() bool
}

// Parse parses a user input string and returns the route result.
// Input should start with '/'. Uses colon as the argument separator:
//
//	/mode:coder         → command=mode, args=["coder"]
//	/skill:run:refactor → command=skill, args=["run", "refactor"]
//	/help               → command=help
//	/help?              → short help suffix
//	/help??             → long help suffix
//
// The old space-separated syntax is NOT supported.
func (r *CommandRouter) Parse(input string) *RouteResult {
	input = strings.TrimSpace(input)
	if !strings.HasPrefix(input, "/") {
		return nil
	}

	// Strip the leading slash
	rest := input[1:]

	// Check for doc suffixes (must remove before colon split,
	// since args like "cmd:test" end in actual content, not ?/??)
	rest, docLevel := splitDocSuffix(rest)

	// Split by colon only. First element is the command name (plus any
	// space-separated leading tokens before the first colon).
	parts := strings.Split(rest, ":")
	if len(parts) == 0 || parts[0] == "" {
		return nil
	}

	cmdName, args := splitColonHead(parts[0], parts[1:], len(parts) > 1)

	// Resolve user-defined aliases before registry lookup.
	if r.aliases != nil {
		if target, ok := r.aliases[cmdName]; ok {
			// The alias target may itself contain colons (e.g. "session:new").
			// Re-parse the target and prepend any remaining original args.
			aliasParts := strings.Split(target, ":")
			cmdName = aliasParts[0]
			args = append(aliasParts[1:], args...)
		}
	}

	cmdName, args = r.resolveSpaceOnlyHead(cmdName, args)

	cmd, found := r.registry.Resolve(cmdName)
	if !found {
		return &RouteResult{
			IsHelp:   false,
			DocLevel: docLevel,
			Args:     args,
			CmdName:  cmdName,
			RawInput: input,
		}
	}

	return &RouteResult{
		Command:  cmd,
		Args:     args,
		DocLevel: docLevel,
		IsHelp:   docLevel != DocSuffixNone,
		CmdName:  cmdName,
		RawInput: input,
	}
}

// resolveSpaceOnlyHead resolves a space-separated command head ("/team run …")
// only when the target command explicitly opts in via SpaceArgsCapable.
func (r *CommandRouter) resolveSpaceOnlyHead(cmdName string, args []string) (string, []string) {
	if len(args) > 0 || !strings.ContainsAny(cmdName, " \t") {
		return cmdName, args
	}
	fields := strings.Fields(cmdName)
	if len(fields) < 2 {
		return cmdName, args
	}
	lookup := fields[0]
	if r.aliases != nil {
		if target, ok := r.aliases[lookup]; ok {
			lookup = strings.Split(target, ":")[0]
		}
	}
	cmd, found := r.registry.Resolve(lookup)
	if !found {
		return cmdName, args
	}
	if sa, ok := cmd.(SpaceArgsCapable); !ok || !sa.AcceptsSpaceArgs() {
		return cmdName, args
	}
	return fields[0], fields[1:]
}

// splitColonHead separates the command token and any space-separated leading
// argument tokens that appear before the first ':' (for example
// "/orchestrate new :template:xyz" → cmd="orchestrate", args=["new","template","xyz"]).
// Lines without a colon ("/mode confirm") are left untouched so legacy
// space-only command syntax stays unsupported.
func splitColonHead(head string, tail []string, hasColon bool) (string, []string) {
	if !hasColon || !strings.ContainsAny(head, " \t") {
		return head, tail
	}
	fields := strings.Fields(head)
	if len(fields) == 0 {
		return head, tail
	}
	args := make([]string, 0, len(fields)-1+len(tail))
	args = append(args, fields[1:]...)
	args = append(args, tail...)
	return fields[0], args
}

// splitDocSuffix separates the trailing documentation suffix ('??' = long,
// '?' = short) from the command line and returns the remaining body.
//
// The suffix belongs to the COMMAND token, not to the line: it is recognized
// only when it terminates a whitespace-free line ("/help?", "/mode??",
// "/goal:next:last?", "/skill:run:refactor?"). As soon as the line carries
// free text after a space, a trailing '?' is part of that text — an objective
// like "/goal:next:last Investigate a possible race ?" — and must be preserved
// verbatim. Stripping it made the whole line a short-help request, so the
// objective never reached the command and the TUI rendered ShortHelp instead
// of creating the goal (bugs.md B1).
func splitDocSuffix(rest string) (body string, level DocSuffix) {
	// TrimSpace already ran in Parse, so any space here is an internal
	// separator between the command and its free-text argument.
	if strings.ContainsAny(rest, " \t\n") {
		return rest, DocSuffixNone
	}
	if strings.HasSuffix(rest, "??") {
		return strings.TrimSuffix(rest, "??"), DocSuffixLong
	}
	if strings.HasSuffix(rest, "?") {
		return strings.TrimSuffix(rest, "?"), DocSuffixShort
	}
	return rest, DocSuffixNone
}

// resolveShortStatus returns the output for the "/<cmd>?" suffix. Commands
// implementing StatusProvider get to print their live state; everything else
// falls back to the static ShortHelp text.
func resolveShortStatus(cmd Command, ctx Context) string {
	if sp, ok := cmd.(StatusProvider); ok {
		if s := sp.Status(ctx); s != "" {
			return s
		}
	}
	return cmd.ShortHelp()
}

// Execute runs the command with the given context. Returns the output string.
func (r *CommandRouter) Execute(ctx Context, result *RouteResult) (string, error) {
	if result == nil {
		return "", nil
	}

	// Not found handling
	if result.Command == nil {
		name := result.CmdName
		if name == "" && len(result.Args) > 0 {
			name = result.Args[0]
		}
		if name == "" {
			name = "unknown"
		}
		msg := fmt.Sprintf("Unknown command: /%s. Type /help for available commands.", name)
		return msg, nil
	}

	// Doc suffix handling
	switch result.DocLevel {
	case DocSuffixShort:
		return resolveShortStatus(result.Command, ctx), nil
	case DocSuffixLong:
		return result.Command.LongHelp(), nil
	}

	// Set up OutputBuffer so commands can write their response
	buf := new(strings.Builder)
	ctx.OutputBuffer = buf
	if result.RawInput != "" {
		ctx.CommandLine = result.RawInput
	}

	// Execute the command
	err := result.Command.Run(ctx, result.Args)
	if err != nil {
		buf.WriteString(fmt.Sprintf("Error: %v", err))
		return buf.String(), err
	}
	if buf.Len() > 0 {
		return buf.String(), nil
	}
	// Descriptive fallback when command produces no output
	cmdName := result.Command.Name()
	args := result.Args
	feedback := fmt.Sprintf("✓ /%s", cmdName)
	if len(args) > 0 {
		feedback += ":" + strings.Join(args, ",")
	}
	feedback += " completed successfully"
	return feedback, nil
}
