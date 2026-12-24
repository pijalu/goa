// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"strings"

	"github.com/pijalu/goa/core"
)

// configCommandArgs holds a parsed /config subcommand with its verbatim value
// portion (never whitespace-collapsed) plus normalized tokens for subcommands
// with simple token grammars (add/temp/remove provider|model).
type configCommandArgs struct {
	sub      string
	key      string
	value    string
	hasValue bool
	tokens   []string
}

var knownConfigSubcommands = map[string]bool{
	"set": true, "get": true, "schema": true, "add": true,
	"remove": true, "reload": true, "temp": true,
}

func isConfigSubToken(r rune) bool {
	return r == ':' || r == ' ' || r == '\t'
}

// parseConfigCommandArgs extracts subcommand, key, and verbatim value from
// ctx.CommandLine (raw text before router colon-splitting) when available and
// consistent with args, falling back to args token shapes otherwise.
func parseConfigCommandArgs(ctx core.Context, args []string) configCommandArgs {
	if body, ok := configBodyFromCommandLine(ctx.CommandLine); ok {
		rawSub, tail := splitConfigSubHead(body)
		if knownConfigSubcommands[rawSub] && configRawSubMatchesArgs(rawSub, args) {
			return buildRawConfigCommandArgs(rawSub, tail)
		}
	}
	return configArgsFromTokens(args)
}

// configBodyFromCommandLine returns the raw text after the command word in a
// slash command line ("/config:set a b:c" → "set a b:c", "/config" → "").
func configBodyFromCommandLine(line string) (string, bool) {
	s := strings.TrimRight(line, "\r\n")
	s = strings.TrimLeft(s, " \t")
	if !strings.HasPrefix(s, "/") {
		return "", false
	}
	s = strings.TrimLeft(s[1:], " \t")
	idx := strings.IndexFunc(s, isConfigSubToken)
	if idx < 0 {
		return "", true
	}
	rest := strings.TrimPrefix(s[idx:], ":")
	rest = strings.TrimLeft(rest, " \t")
	return rest, true
}

func configRawSubMatchesArgs(rawSub string, args []string) bool {
	if len(args) == 0 || args[0] == "" {
		return true
	}
	if args[0] == rawSub {
		return true
	}
	for _, sep := range []string{" ", "\t", ":"} {
		if strings.HasPrefix(args[0], rawSub+sep) {
			return true
		}
	}
	return false
}

func splitConfigSubHead(body string) (sub, tail string) {
	body = strings.TrimLeft(body, " \t")
	if body == "" {
		return "", ""
	}
	idx := strings.IndexFunc(body, isConfigSubToken)
	if idx < 0 {
		return body, ""
	}
	return body[:idx], body[idx:]
}

func buildRawConfigCommandArgs(rawSub, tail string) configCommandArgs {
	switch rawSub {
	case "set":
		key, val, hasVal := parseConfigKeyValueTail(tail)
		return configCommandArgs{sub: rawSub, key: key, value: val, hasValue: hasVal}
	case "get", "schema":
		return configCommandArgs{sub: rawSub, key: trimConfigKeyTail(tail)}
	case "remove":
		tokens := strings.FieldsFunc(tail, isConfigSubToken)
		key := trimConfigKeyTail(tail)
		if len(tokens) > 0 && (tokens[0] == "provider" || tokens[0] == "model") {
			return configCommandArgs{sub: rawSub, key: tokens[0], tokens: tokens}
		}
		return configCommandArgs{sub: rawSub, key: key, tokens: tokens}
	default:
		return configCommandArgs{sub: rawSub, tokens: strings.FieldsFunc(tail, isConfigSubToken)}
	}
}

func trimConfigKeyTail(tail string) string {
	s := strings.TrimPrefix(tail, ":")
	return strings.TrimLeft(s, " \t")
}

// parseConfigKeyValueTail splits the tail after "set" into key and verbatim
// value. For space separator exactly one space after key is consumed (so
// "key   v" yields "  v"); for colon separator value after ':' is verbatim
// (so "key:http://x" yields "http://x"). Only trailing CR/LF are stripped.
func parseConfigKeyValueTail(tail string) (key, value string, hasValue bool) {
	s := strings.TrimPrefix(tail, ":")
	s = strings.TrimLeft(s, " \t")
	idx := strings.IndexAny(s, " \t:")
	if idx < 0 {
		return s, "", false
	}
	key = s[:idx]
	// One separator character (space/tab or ':') at s[idx] is consumed here;
	// everything after it (including extra spaces and colons) is verbatim.
	value = s[idx+1:]
	return key, strings.TrimRight(value, "\r\n"), true
}

func configArgsFromTokens(args []string) configCommandArgs {
	if len(args) == 0 {
		return configCommandArgs{}
	}
	if len(args) == 1 && strings.ContainsAny(args[0], " \t:") {
		sub, tail := splitConfigSubHead(args[0])
		return buildRawConfigCommandArgs(sub, tail)
	}
	sub := args[0]
	tokens := args[1:]
	switch sub {
	case "set":
		return configSetFromTokens(tokens)
	case "get", "schema":
		return configCommandArgs{sub: sub, key: strings.Join(tokens, " "), tokens: tokens}
	case "remove":
		key := strings.Join(tokens, " ")
		if len(tokens) > 0 && (tokens[0] == "provider" || tokens[0] == "model") {
			key = tokens[0]
		}
		return configCommandArgs{sub: sub, key: key, tokens: tokens}
	default:
		return configCommandArgs{sub: sub, tokens: tokens}
	}
}

func configSetFromTokens(tokens []string) configCommandArgs {
	if len(tokens) == 0 {
		return configCommandArgs{sub: "set"}
	}
	if len(tokens) == 1 {
		if strings.ContainsAny(tokens[0], " \t") {
			key, val, hasVal := parseConfigKeyValueTail(" " + tokens[0])
			return configCommandArgs{sub: "set", key: key, value: val, hasValue: hasVal}
		}
		return configCommandArgs{sub: "set", key: tokens[0]}
	}
	valueArgs := tokens[1:]
	value := valueArgs[0]
	if len(valueArgs) > 1 {
		value = strings.Join(valueArgs, " ")
	}
	return configCommandArgs{sub: "set", key: tokens[0], value: value, hasValue: true}
}
