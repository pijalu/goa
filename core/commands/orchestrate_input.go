// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/pijalu/goa/config"
)

// OrchestrateInput is the parsed form of a /orchestrate colon command.
// It is produced by parseOrchestrateInput and consumed by the command handler.
type OrchestrateInput struct {
	Subcommand string
	Name       string // custom friendly name for new runs
	Topology   string // hub, fanout, pipeline
	Template   string // template ID selected for new runs (:template:xyz or template:xyz)
	Objective  string // run objective for new runs
	ID         string // run ID for resume/delete, agent target for steer
	Message    string // steering message
	Confirm    bool   // delete bypass flag
	Goal       string // deprecated/forward-compat goal binding
	Tab        string // tab key/index for the tab subcommand
}

// orchestrateKnownKeys maps each subcommand to the set of keys it accepts.
// The order matters: earlier keys take precedence when scanning a raw string.
var orchestrateKnownKeys = map[string][]string{
	"new":     {"topology", "name", "goal", "objective", "template"},
	"resume":  {"id"},
	"delete":  {"id", "confirm"},
	"steer":   {"id", "message"},
	"list":    {},
	"manage":  {},
	"status":  {},
	"tab":     {},
	"browser": {},
}

// orchestrateTemplateIDRe mirrors config's template ID rule so malformed
// markers fail at parse time while valid-but-unconfigured IDs reach template
// resolution (which reports sorted available IDs).
var orchestrateTemplateIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// parseOrchestrateInput parses the arguments after the /orchestrate command name.
// Both key=value pairs (colon- or comma-separated) and the literal template
// marker forms are accepted:
//
//	["new", "topology=fanout,objective=Build auth"]
//	[":template:xyz"] / ["new", ":template:xyz"] / ["new", "template:xyz"]
//	["new", ":template:xyz", "topology:fanout"]
//
// The global slash router splits on ':' only, so literal markers also arrive as
// token runs (["", "template", "xyz"], ["template", "xyz"],
// ["new", "template", "xyz"]). Those are recognized locally here without any
// global router change.
func parseOrchestrateInput(args []string) (OrchestrateInput, error) {
	args = trimLeadingEmptyTokens(args)
	if len(args) == 0 {
		return OrchestrateInput{}, nil // bare /orchestrate → interactive menu
	}

	sub := strings.ToLower(strings.TrimSpace(args[0]))
	if isKnownSubcommand(sub) || sub == "status" {
		return parseOrchestrateSubcommand(sub, args[1:])
	}

	if isTemplateTokenStart(args) {
		// Bare "/orchestrate :template:xyz" (or router-split equivalent) is a
		// new-run template selection without an explicit "new" subcommand.
		return parseOrchestrateSubcommand("new", args)
	}

	if containsTemplateOption(args) {
		return OrchestrateInput{}, templateSubcommandError(sub)
	}
	return OrchestrateInput{}, nil
}

func trimLeadingEmptyTokens(tokens []string) []string {
	for len(tokens) > 0 && strings.TrimSpace(tokens[0]) == "" {
		tokens = tokens[1:]
	}
	return tokens
}

func isKnownSubcommand(sub string) bool {
	switch sub {
	case "new", "resume", "delete", "steer", "list", "tab", "browser", "manage":
		return true
	}
	return false
}

func templateSubcommandError(sub string) error {
	return fmt.Errorf("template selection is only valid for new runs, not %q (use /orchestrate:new:template:<id> or /orchestrate::template:<id>)", sub)
}

// parseOrchestrateSubcommand parses the option tokens belonging to sub.
func parseOrchestrateSubcommand(sub string, rest []string) (OrchestrateInput, error) {
	if sub == "tab" {
		if containsTemplateOption(rest) {
			return OrchestrateInput{}, templateSubcommandError(sub)
		}
		return OrchestrateInput{Subcommand: "tab", Tab: strings.TrimSpace(strings.Join(rest, " "))}, nil
	}
	if sub == "status" {
		if containsTemplateOption(rest) {
			return OrchestrateInput{}, templateSubcommandError(sub)
		}
		return OrchestrateInput{}, nil
	}

	segments, err := normalizeOrchestrateOptionTokens(sub, rest)
	if err != nil {
		return OrchestrateInput{}, err
	}
	keys := orchestrateKnownKeys[sub]
	pairs, err := splitKeyValuePairs(strings.Join(segments, ","), keys)
	if err != nil {
		return OrchestrateInput{}, err
	}
	in := OrchestrateInput{Subcommand: sub}
	return applyPairs(in, pairs)
}

// isTemplateTokenStart reports whether tokens begin with a template selection
// option (literal ":template:xyz", "template:xyz", "template=xyz", or the bare
// key "template" from router-split syntax).
func isTemplateTokenStart(tokens []string) bool {
	if len(tokens) == 0 {
		return false
	}
	return isTemplateOptionToken(tokens[0])
}

// isTemplateOptionToken reports whether a single standalone token is a template
// option or marker. Text embedded inside another value (e.g.
// "objective=explain :template:xyz") is never a template option token.
func isTemplateOptionToken(tok string) bool {
	if tok == ":template" || strings.HasPrefix(tok, ":template:") || isBareTemplateKey(tok) {
		return true
	}
	key, _, ok := cutKeySep(tok)
	return ok && strings.EqualFold(strings.TrimSpace(key), "template")
}

func containsTemplateOption(tokens []string) bool {
	for _, tok := range tokens {
		if isTemplateOptionToken(tok) {
			return true
		}
	}
	return false
}

// cutKeySep splits a token at its first '=' or ':' separator.
func cutKeySep(tok string) (key, val string, ok bool) {
	idx := strings.IndexAny(tok, "=:")
	if idx < 0 {
		return "", "", false
	}
	return tok[:idx], tok[idx+1:], true
}

func isBareTemplateKey(tok string) bool {
	return strings.EqualFold(strings.TrimSpace(tok), "template")
}

// isLiteralTemplateMarker reports whether tok uses the leading-colon literal
// marker spelling (":template:<id>" or malformed ":template").
func isLiteralTemplateMarker(tok string) bool {
	return tok == ":template" || strings.HasPrefix(tok, ":template:")
}

func validateOrchestrateTemplateID(id string) error {
	if id == "" {
		return fmt.Errorf("template ID must not be empty (expected :template:<id> or template:<id>)")
	}
	if !orchestrateTemplateIDRe.MatchString(id) {
		return fmt.Errorf("malformed or invalid template ID %q (must match %s)", id, orchestrateTemplateIDRe.String())
	}
	return nil
}

func applyPairs(in OrchestrateInput, pairs []keyValuePair) (OrchestrateInput, error) {
	for _, p := range pairs {
		key := strings.ToLower(p.key)
		val := p.value
		switch key {
		case "topology":
			in.Topology = strings.ToLower(val)
		case "name":
			in.Name = strings.ToLower(val)
		case "template":
			if err := applyOrchestrateTemplatePair(&in, val); err != nil {
				return in, err
			}
		case "objective":
			in.Objective = val
		case "goal":
			in.Goal = val
		case "id":
			in.ID = val
		case "message":
			in.Message = val
		case "confirm":
			in.Confirm = strings.EqualFold(val, "true") || val == "1"
		default:
			return in, fmt.Errorf("unknown argument %q for /orchestrate:%s", key, in.Subcommand)
		}
	}
	return in, nil
}

func applyOrchestrateTemplatePair(in *OrchestrateInput, val string) error {
	if in.Subcommand != "new" {
		return templateSubcommandError(in.Subcommand)
	}
	if in.Template != "" {
		return fmt.Errorf("duplicate or conflicting template argument %q (already selected %q)", val, in.Template)
	}
	if err := validateOrchestrateTemplateID(val); err != nil {
		return err
	}
	in.Template = val
	return nil
}

// normalizeOrchestrateOptionTokens converts template markers, colon key:value
// tokens, and router-split bare key + value tokens into canonical key=value
// segments suitable for splitKeyValuePairs.
func normalizeOrchestrateOptionTokens(sub string, rest []string) ([]string, error) {
	keys := orchestrateKnownKeys[sub]
	known := make(map[string]bool, len(keys))
	for _, k := range keys {
		known[k] = true
	}
	known["objective"] = true

	var segments []string
	for i := 0; i < len(rest); i++ {
		tok := rest[i]
		if strings.TrimSpace(tok) == "" {
			continue
		}
		if isTemplateOptionToken(tok) {
			segs, next, err := normalizeTemplateToken(sub, rest, i)
			if err != nil {
				return nil, err
			}
			segments = append(segments, segs...)
			i = next
			continue
		}
		if segs, next, ok := normalizeKnownKeySegment(rest, i, keys, known); ok {
			segments = append(segments, segs...)
			i = next
			continue
		}
		segments = append(segments, tok)
	}
	return segments, nil
}

func normalizeKnownKeySegment(rest []string, i int, keys []string, known map[string]bool) ([]string, int, bool) {
	tok := rest[i]
	if key, val, ok := cutKeySep(tok); ok && known[strings.ToLower(strings.TrimSpace(key))] {
		sepIdx := strings.IndexAny(tok, "=:")
		if sepIdx >= 0 && tok[sepIdx] == '=' {
			return []string{tok}, i, true // preserve legacy key=value byte-for-byte
		}
		return normalizeColonPairSegments(strings.TrimSpace(key), val, keys), i, true
	}
	if known[strings.ToLower(tok)] {
		seg, next := normalizeBareKeyToken(rest, i, strings.ToLower(tok))
		return []string{seg}, next, true
	}
	return nil, i, false
}

// normalizeTemplateToken normalizes one template token starting at index i and
// returns its canonical segment(s) plus the last consumed index.
func normalizeTemplateToken(sub string, rest []string, i int) ([]string, int, error) {
	if sub != "new" {
		return nil, i, templateSubcommandError(sub)
	}
	tok := rest[i]
	if isLiteralTemplateMarker(tok) {
		if tok == ":template" {
			return nil, i, fmt.Errorf("malformed template marker %q: expected :template:<id>", tok)
		}
		return templateIDSegments(strings.TrimPrefix(tok, ":template:"), i)
	}
	if _, val, ok := cutKeySep(tok); ok {
		return templateIDSegments(val, i)
	}
	// Bare "template" key followed by its ID token (router-split or space form).
	if i+1 >= len(rest) {
		return nil, i, fmt.Errorf("template argument requires an ID (expected template:<id>)")
	}
	id := rest[i+1]
	if strings.TrimSpace(id) == "" {
		return nil, i + 1, fmt.Errorf("template ID must not be empty (expected template:<id>)")
	}
	if isOrchestrateOptionStart(id) {
		return nil, i, fmt.Errorf("template argument requires a template ID before %q", id)
	}
	segs, _, err := templateIDSegments(id, i)
	return segs, i + 1, err
}

// templateIDSegments validates a template ID token value (which may carry
// trailing comma-separated key=value pairs) and builds canonical segments.
func templateIDSegments(val string, i int) ([]string, int, error) {
	id, tail, _ := strings.Cut(val, ",")
	if err := validateOrchestrateTemplateID(id); err != nil {
		return nil, i, err
	}
	segs := []string{"template=" + id}
	if tail != "" {
		segs = append(segs, normalizeCommaParts(tail, orchestrateKnownKeys["new"])...)
	}
	return segs, i, nil
}

func normalizeColonPairSegments(key, val string, knownList []string) []string {
	segs := []string{key + "="}
	parts := normalizeCommaParts(val, knownList)
	if len(parts) == 0 {
		return segs
	}
	segs[0] += parts[0]
	return append(segs, parts[1:]...)
}

// normalizeCommaParts splits comma-separated fragments, converting key:value
// fragments to key=value while leaving plain value text untouched (so
// splitKeyValuePairs still joins it back to the preceding value).
func normalizeCommaParts(s string, knownList []string) []string {
	known := make(map[string]bool, len(knownList))
	for _, k := range knownList {
		known[k] = true
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if k, v, ok := cutKeySep(p); ok && known[strings.ToLower(strings.TrimSpace(k))] {
			out = append(out, strings.TrimSpace(k)+"="+v)
			continue
		}
		out = append(out, p)
	}
	return out
}

// normalizeBareKeyToken converts a bare known key token (from splitting
// "key:value" on ':') plus its following value token(s) into key=value form.
func normalizeBareKeyToken(rest []string, i int, key string) (string, int) {
	if i+1 >= len(rest) {
		return key + "=", i
	}
	if key != "objective" && key != "message" {
		if strings.TrimSpace(rest[i+1]) == "" || isOrchestrateOptionStart(rest[i+1]) {
			return key + "=", i
		}
		return key + "=" + rest[i+1], i + 1
	}
	var parts []string
	j := i + 1
	for ; j < len(rest); j++ {
		if isOrchestrateOptionStart(rest[j]) {
			break
		}
		parts = append(parts, rest[j])
	}
	if len(parts) == 0 {
		return key + "=", i
	}
	return key + "=" + strings.Join(parts, " "), j - 1
}

// isOrchestrateOptionStart reports whether tok begins a new option token rather
// than continuing a bare key's value.
func isOrchestrateOptionStart(tok string) bool {
	if isTemplateOptionToken(tok) {
		return true
	}
	if key, _, ok := cutKeySep(tok); ok {
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "topology", "name", "goal", "objective", "id", "confirm":
			return true
		}
	}
	switch strings.ToLower(tok) {
	case "topology", "name", "goal", "objective":
		return true
	}
	return false
}

// keyValuePair is one parsed key=value fragment.
type keyValuePair struct {
	key   string
	value string
}

// splitKeyValuePairs parses a comma-separated string of key=value pairs. It
// tolerates commas inside values unless the comma is immediately followed by a
// known key and an equals sign.
func splitKeyValuePairs(raw string, keys []string) ([]keyValuePair, error) {
	if raw == "" {
		return nil, nil
	}
	known := make(map[string]bool, len(keys))
	for _, k := range keys {
		known[k] = true
	}
	known["objective"] = true // objective is always allowed to contain commas

	isKnownPrefix := func(s string) (string, bool) {
		key, _, hasEq := strings.Cut(s, "=")
		if !hasEq {
			return "", false
		}
		key = strings.ToLower(strings.TrimSpace(key))
		if known[key] {
			return key, true
		}
		return "", false
	}

	parts := strings.Split(raw, ",")
	var pairs []keyValuePair
	for _, part := range parts {
		part = strings.TrimPrefix(part, "/") // tolerate leading slash if any
		key, ok := isKnownPrefix(part)
		if ok {
			val := strings.TrimSpace(part[len(key)+1:])
			pairs = append(pairs, keyValuePair{key: key, value: val})
			continue
		}
		if len(pairs) == 0 {
			return nil, fmt.Errorf("expected key=value, got %q", part)
		}
		last := &pairs[len(pairs)-1]
		last.value += "," + part
	}
	return pairs, nil
}

// normalizeTopology returns a valid topology or the default if the input is
// empty or invalid. It returns an error only for non-empty invalid values.
func normalizeTopology(topology string, cfg *config.Config) (string, error) {
	if topology == "" {
		return cfg.Orchestrator.Defaults.Topology, nil
	}
	low := strings.ToLower(topology)
	switch low {
	case config.OrchestratorTopologyHub, config.OrchestratorTopologyFanout, config.OrchestratorTopologyPipeline:
		return low, nil
	}
	return "", fmt.Errorf("unknown topology %q (use hub, fanout, or pipeline)", topology)
}
