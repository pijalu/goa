// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"sort"
	"strings"

	"github.com/pijalu/goa/internal/filefind"
)

// Completer defines the tab completion interface.
type Completer interface {
	// Complete returns completion candidates for the given prefix.
	Complete(prefix string) []Completion
}

// CompCategory groups completion items by type for ordered display.
type CompCategory int

const (
	CatMostUsed CompCategory = iota // top frequent items
	CatCommand                      // base commands
	CatModifier                     // parameter variants
	CatHistory                      // history-search entries
	// CatFiles groups @-file completions. It must be explicit: the zero value
	// is CatMostUsed, so an unset Category used to render files under the
	// ── Most Used ── header (Issue 8).
	CatFiles // @-file path completions
)

// Completion represents a single completion candidate.
type Completion struct {
	Value       string       // text to insert
	Display     string       // display text (may differ from Value)
	Description string       // optional description
	Category    CompCategory // display grouping
	Score       int          // usage count (meaningful only for CatMostUsed)
}

// ArgCompletionsFunc provides argument completions for a command.
// cmdName is the command name (with leading slash), argPrefix is the partial
// argument text the user has typed so far.
type ArgCompletionsFunc func(cmdName, argPrefix string) []Completion

const (
	// minCharsForModifiers is the number of characters the user must type after
	// the leading '/' before sub-parameter (modifier) completions are expanded.
	// Bare "/" (and short "/x") would otherwise expand every matched command's
	// args plus their nested args — hundreds of options for "/" alone.
	// Deferring until 2 characters keeps the root list to base commands.
	minCharsForModifiers = 2

	// maxCompletionOptions bounds the total number of options returned by
	// Complete. The popup renders the top rows with a "(N more)" hint, so an
	// unbounded list only adds latency; capping keeps typing responsive.
	maxCompletionOptions = 100
)

// CommandCompleter completes /command names and their arguments.
type CommandCompleter struct {
	commands     []string
	descriptions map[string]string  // command/alias → description
	argCompleter ArgCompletionsFunc // optional: completes args for known commands
	freqOrder    map[string]int     // command → usage count for frequency sorting
	minThreshold int                // min count for Most Used tier (0 = disable)
	maxMostUsed  int                // max items in Most Used tier
}

// NewCommandCompleter creates a CommandCompleter with command descriptions.
// commands is a list of command and alias names (with leading slash).
// descriptions maps command/alias names to short descriptions.
func NewCommandCompleter(commands []string, descriptions map[string]string) *CommandCompleter {
	if descriptions == nil {
		descriptions = make(map[string]string)
	}
	return &CommandCompleter{
		commands:     commands,
		descriptions: descriptions,
		minThreshold: 10,
		maxMostUsed:  3,
	}
}

// SetCommands replaces the command list and descriptions. Used when commands
// are registered after construction (e.g. plugin commands like /quota loaded
// asynchronously at startup).
func (c *CommandCompleter) SetCommands(commands []string, descriptions map[string]string) {
	if descriptions == nil {
		descriptions = make(map[string]string)
	}
	c.commands = commands
	c.descriptions = descriptions
}

// SetFreqOrder sets command usage frequencies for smart completion sorting.
func (c *CommandCompleter) SetFreqOrder(freqs map[string]int) {
	c.freqOrder = freqs
}

// SetMinThreshold sets the minimum usage count for the Most Used tier (0 = disable).
func (c *CommandCompleter) SetMinThreshold(n int) {
	c.minThreshold = n
}

// SetMaxMostUsed sets the maximum number of items in the Most Used tier.
func (c *CommandCompleter) SetMaxMostUsed(n int) {
	if n <= 0 {
		n = 3
	}
	c.maxMostUsed = n
}

// SetArgCompleter sets the function that provides argument completions.
func (c *CommandCompleter) SetArgCompleter(fn ArgCompletionsFunc) {
	c.argCompleter = fn
}

// Complete returns matching commands or argument completions for the given prefix.
// Results are categorized into Most Used, Commands, and Modifiers tiers.
func (c *CommandCompleter) Complete(prefix string) []Completion {
	// Colon-triggered arg completion: /cmd:argprefix
	// Only activates when the text before : is a /command, not regular text.
	if strings.Contains(prefix, ":") && c.argCompleter != nil {
		return c.completeArgs(prefix)
	}

	// Find matching base commands
	matchedCmds := c.matchCommands(prefix)

	// Build the Most Used and Commands tiers.
	mostUsed := c.buildMostUsed(matchedCmds, prefix)
	commands := c.buildCommands(matchedCmds, mostUsed)

	// Sub-parameter (modifier) completions are deferred until the user has
	// typed a couple of characters after '/', so bare "/" stays a compact base
	// command list instead of expanding every command's args.
	var modifiers []Completion
	if len(prefix)-1 >= minCharsForModifiers {
		modifiers = c.buildModifiers(matchedCmds, mostUsed, prefix)
	}

	// Sort Most Used by score (descending), keep other tiers in prefix-first order
	sortCompletions(mostUsed)

	// Concatenate: Most Used → Commands → Modifiers, bounded for responsiveness.
	var result []Completion
	result = append(result, mostUsed...)
	result = append(result, commands...)
	result = append(result, modifiers...)
	if len(result) > maxCompletionOptions {
		result = result[:maxCompletionOptions]
	}
	return result
}

// joinCommandValue joins a slash command and a relative argument completion
// with exactly one colon separator, trimming redundant colons on either side
// so `/cmd:` + `:template:x` yields `/cmd:template:x`, never `/cmd::...`.
func joinCommandValue(cmdName, val string) string {
	cmd := strings.TrimRight(cmdName, ":")
	v := strings.TrimLeft(val, ":")
	if v == "" {
		return cmd
	}
	return cmd + ":" + v
}

// completeArgs handles colon-triggered argument completion (/cmd:argprefix),
// expanding one level plus its nested level and deduplicating by Value.
func (c *CommandCompleter) completeArgs(prefix string) []Completion {
	colonIdx := strings.Index(prefix, ":")
	cmdName := strings.TrimRight(prefix[:colonIdx], ":")
	if !strings.HasPrefix(cmdName, "/") {
		return nil
	}
	// Trim leading colons from the arg prefix so legacy/double-colon input like
	// `/orchestrate::template:` still queries its arg completer with "template:".
	argPrefix := strings.TrimLeft(prefix[colonIdx+1:], ":")
	results := c.argCompleter(cmdName, argPrefix)
	if len(results) == 0 {
		results = c.parentFallbackCompletions(cmdName, argPrefix)
	}
	return c.expandUniqueArgs(cmdName, results)
}

// parentFallbackCompletions handles a partially-typed nested segment (e.g.
// /goal:cancel typed without its trailing colon): completes the parent scope
// and keeps entries extending the typed text.
func (c *CommandCompleter) parentFallbackCompletions(cmdName, argPrefix string) []Completion {
	lastColon := strings.LastIndex(argPrefix, ":")
	if lastColon < 0 {
		return nil
	}
	parent := argPrefix[:lastColon+1]
	var out []Completion
	for _, p := range c.argCompleter(cmdName, parent) {
		if strings.HasPrefix(strings.TrimLeft(p.Value, ":"), argPrefix) {
			out = append(out, p)
		}
	}
	return out
}

// expandUniqueArgs expands each arg completion and deduplicates by Value.
func (c *CommandCompleter) expandUniqueArgs(cmdName string, results []Completion) []Completion {
	var expanded []Completion
	seen := make(map[string]bool)
	for _, r := range results {
		for _, item := range c.expandArg(cmdName, r) {
			if item.Value == "" || seen[item.Value] {
				continue
			}
			seen[item.Value] = true
			expanded = append(expanded, item)
		}
	}
	return expanded
}

// expandArg prefixes one argument completion with its command (single colon)
// and appends any nested (level-2) completions reachable from it.
func (c *CommandCompleter) expandArg(cmdName string, r Completion) []Completion {
	rawVal := strings.TrimLeft(r.Value, ":")
	r.Value = joinCommandValue(cmdName, rawVal)
	r.Display = r.Value
	r.Category = CatModifier
	out := []Completion{r}
	seen := map[string]bool{r.Value: true}
	for _, d := range c.argCompleter(cmdName, rawVal+":") {
		val := joinCommandValue(cmdName, d.Value)
		if seen[val] {
			continue
		}
		seen[val] = true
		d.Value = val
		d.Display = val
		d.Category = CatModifier
		out = append(out, d)
	}
	return out
}

// matchCommands finds base commands matching the prefix.
// Returns prefix matches first, then fuzzy matches — each group sorted alphabetically.
func (c *CommandCompleter) matchCommands(prefix string) []string {
	var prefixMatched []string
	var fuzzyMatched []string
	seen := make(map[string]bool)

	for _, cmd := range c.commands {
		if seen[cmd] {
			continue
		}
		if strings.HasPrefix(cmd, prefix) {
			seen[cmd] = true
			prefixMatched = append(prefixMatched, cmd)
		} else if fuzzyMatch(prefix, cmd) {
			seen[cmd] = true
			fuzzyMatched = append(fuzzyMatched, cmd)
		}
	}

	return append(prefixMatched, fuzzyMatched...)
}

// buildMostUsed creates the Most Used tier from matched commands and their modifiers.
// Only includes items with frequency >= minThreshold. Disabled if minThreshold == 0.
func (c *CommandCompleter) buildMostUsed(matchedCmds []string, prefix string) []Completion {
	if c.minThreshold <= 0 || len(c.freqOrder) == 0 {
		return nil
	}

	seen := make(map[string]bool)
	freqArgCmds := c.frequentArgCommands()
	var items []Completion
	for _, cmd := range matchedCmds {
		items = c.appendMostUsedForCommand(items, seen, cmd, freqArgCmds)
	}

	if len(items) == 0 {
		return nil
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].Score > items[j].Score
	})
	if len(items) > c.maxMostUsed {
		items = items[:c.maxMostUsed]
	}
	return items
}

// frequentArgCommands returns the set of commands whose argument/modifier
// completions meet minThreshold in freqOrder. Only those commands can yield
// Most Used argument items, so argCompleter is never queried for other commands
// (avoiding expensive provider/catalog argument enumeration on every keystroke).
func (c *CommandCompleter) frequentArgCommands() map[string]bool {
	out := make(map[string]bool)
	for key, score := range c.freqOrder {
		if score < c.minThreshold {
			continue
		}
		if idx := strings.IndexByte(key, ':'); idx > 0 {
			out[key[:idx]] = true
		}
	}
	return out
}

// appendMostUsedForCommand adds qualifying completions for a single command.
func (c *CommandCompleter) appendMostUsedForCommand(items []Completion, seen map[string]bool, cmd string, freqArgCmds map[string]bool) []Completion {
	if score := c.freqOrder[cmd]; score >= c.minThreshold {
		items = appendIfNotSeen(items, seen, Completion{
			Value: cmd, Display: cmd, Description: c.descriptions[cmd],
			Category: CatMostUsed, Score: score,
		})
	}
	if c.argCompleter == nil || !freqArgCmds[strings.TrimRight(cmd, ":")] {
		return items
	}
	for _, p := range c.argCompleter(cmd, "") {
		full := joinCommandValue(cmd, p.Value)
		if score := c.freqOrder[full]; score >= c.minThreshold {
			items = appendIfNotSeen(items, seen, Completion{
				Value: full, Display: full, Description: p.Description,
				Category: CatMostUsed, Score: score,
			})
		}
		for _, n := range c.argCompleter(cmd, strings.TrimLeft(p.Value, ":")+":") {
			fullNested := joinCommandValue(cmd, n.Value)
			if score := c.freqOrder[fullNested]; score >= c.minThreshold {
				items = appendIfNotSeen(items, seen, Completion{
					Value: fullNested, Display: fullNested, Description: n.Description,
					Category: CatMostUsed, Score: score,
				})
			}
		}
	}
	return items
}

// appendIfNotSeen adds item to items if its Value is not already in seen.
func appendIfNotSeen(items []Completion, seen map[string]bool, item Completion) []Completion {
	if seen[item.Value] {
		return items
	}
	seen[item.Value] = true
	return append(items, item)
}

// buildCommands creates the Commands tier (base commands not in mostUsed).
func (c *CommandCompleter) buildCommands(matchedCmds []string, mostUsed []Completion) []Completion {
	excluded := make(map[string]bool)
	for _, mu := range mostUsed {
		excluded[mu.Value] = true
	}

	var items []Completion
	for _, cmd := range matchedCmds {
		if excluded[cmd] {
			continue
		}
		items = append(items, Completion{
			Value:       cmd,
			Display:     cmd,
			Description: c.descriptions[cmd],
			Category:    CatCommand,
		})
	}
	return items
}

// buildModifiers creates the Modifiers tier (parameter variants not in mostUsed).
func (c *CommandCompleter) buildModifiers(matchedCmds []string, mostUsed []Completion, prefix string) []Completion {
	if c.argCompleter == nil {
		return nil
	}

	excluded := make(map[string]bool)
	for _, mu := range mostUsed {
		excluded[mu.Value] = true
	}

	var items []Completion
	for _, cmd := range matchedCmds {
		items = c.appendModifiersForCommand(items, excluded, cmd, prefix)
	}
	return items
}

// appendModifiersForCommand adds modifier completions for a single command.
// Prefix matches are added before fuzzy matches.
func (c *CommandCompleter) appendModifiersForCommand(items []Completion, excluded map[string]bool, cmd, prefix string) []Completion {
	var prefixItems []Completion
	var fuzzyItems []Completion

	for _, p := range c.argCompleter(cmd, "") {
		prefixItems, fuzzyItems = appendModifierIfMatch(prefixItems, fuzzyItems, cmd, p.Value, p.Description, prefix, excluded)
		for _, n := range c.argCompleter(cmd, strings.TrimLeft(p.Value, ":")+":") {
			prefixItems, fuzzyItems = appendModifierIfMatch(prefixItems, fuzzyItems, cmd, n.Value, n.Description, prefix, excluded)
		}
	}

	return append(items, append(prefixItems, fuzzyItems...)...)
}

// appendModifierIfMatch appends a modifier completion to the prefix or fuzzy
// tier when it matches and is not excluded or already appended.
func appendModifierIfMatch(prefixItems, fuzzyItems []Completion, cmd, val, desc, prefix string, excluded map[string]bool) ([]Completion, []Completion) {
	full := joinCommandValue(cmd, val)
	if excluded[full] {
		return prefixItems, fuzzyItems
	}
	item := Completion{Value: full, Display: full, Description: desc, Category: CatModifier}
	if strings.HasPrefix(full, prefix) {
		excluded[full] = true
		return append(prefixItems, item), fuzzyItems
	}
	if fuzzyMatch(prefix, full) {
		excluded[full] = true
		return prefixItems, append(fuzzyItems, item)
	}
	return prefixItems, fuzzyItems
}

func sortCompletions(result []Completion) {
	if len(result) <= 1 {
		return
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].Value < result[j].Value
	})
}

// FileCompleter completes file paths using the filesystem.
type FileCompleter struct {
	workdir string
}

// NewFileCompleter creates a FileCompleter.
func NewFileCompleter(workdir string) *FileCompleter {
	return &FileCompleter{workdir: workdir}
}

// Complete returns file path completions for the given prefix.
// Only activates when prefix starts with @ (e.g., @src/main.go).
// The search runs through the shared internal/filefind engine: `fd` CLI for
// fast gitignore-aware search when available, os.ReadDir fallback otherwise.
// Results are ranked exact > prefix > fuzzy and carry the CatFiles category
// (Issue 8); a token that already names an existing file completes
// to nothing (popup suppressed — the path is done).
func (f *FileCompleter) Complete(prefix string) []Completion {
	if prefix == "" || !strings.HasPrefix(prefix, "@") {
		return nil
	}
	// Strip the @ prefix; the shared engine applies exact-file suppression,
	// directory drill-down, the 50-result cap and Issue-8 ranking.
	pathPrefix := prefix[1:]
	entries := filefind.New(f.workdir).WithFD(fdAvailable).Complete(pathPrefix)
	return rankFileCompletions(completionsFromEntries("@", entries), pathPrefix)
}

// CombinedCompleter combines multiple completers, removing duplicates.
type CombinedCompleter struct {
	completers []Completer
}

// NewCombinedCompleter creates a CombinedCompleter.
func NewCombinedCompleter(completers ...Completer) *CombinedCompleter {
	return &CombinedCompleter{completers: completers}
}

// Complete returns merged results from all completers (no duplicates).
func (c *CombinedCompleter) Complete(prefix string) []Completion {
	var result []Completion
	seen := make(map[string]bool)
	for _, comp := range c.completers {
		for _, item := range comp.Complete(prefix) {
			if !seen[item.Value] {
				seen[item.Value] = true
				result = append(result, item)
			}
		}
	}
	return result
}

// fuzzyMatch implements simple prefix + character-in-order fuzzy matching.
// Returns true if:
//   - pattern matches the START of candidate (prefix match on name part)
//   - OR all characters in pattern appear in order in candidate
//     (e.g., "md" matches "/mode")
//
// Does NOT do substring matching — "res" should not match "/compress"
// even though "compress" contains "res" as a substring.
func fuzzyMatch(pattern, candidate string) bool {
	patternLower := strings.ToLower(pattern)
	candLower := strings.ToLower(candidate)

	// Only fuzzy match on the name part after /, not the leading slash itself.
	namePart := candLower
	if strings.HasPrefix(candLower, "/") && len(candLower) > 1 {
		namePart = candLower[1:]
	}
	patternName := patternLower
	if strings.HasPrefix(patternLower, "/") && len(patternLower) > 1 {
		patternName = patternLower[1:]
	}

	// Minimum meaningful pattern length for fuzzy matching —
	// single-char patterns only do prefix match.
	if len(patternName) < 2 {
		return false
	}

	// Prefix match on the name part (not substring match).
	// "res" matches "restore" but NOT "compress".
	if strings.HasPrefix(namePart, patternName) {
		return true
	}

	// Character-in-order match (e.g., "md" matches "mode")
	pi := 0
	for _, c := range namePart {
		if pi < len(patternName) && c == rune(patternName[pi]) {
			pi++
		}
	}
	return pi == len(patternName)
}
