// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package goal

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"mvdan.cc/sh/v3/syntax"
)

const defaultVerifyTimeoutLimit = time.Hour

// errVerifyScopeChanged marks a replacement command that is NOT scope
// preserving: it changes what the verification proves (packages, tests, or
// any other argument), so it needs an explicit user authorization instead of
// riding the scope-preserving timeout-update path.
var errVerifyNeedsGoTest = errors.New("verifyCommand timeout update requires a go test command")

var errVerifyScopeChanged = errors.New("verifyCommand update may change only its timeout; package scope, test selection, and all other arguments must stay unchanged")

// validateVerifyCommandUpdate permits a model to correct the verification
// timeouts without weakening the recorded scope. Every statement of BOTH
// commands must canonicalize identically once the `go test -timeout` flags are
// removed, so a compound command accepted at creation — e.g.
// `make check && go test ./internal/e2e -timeout 25m` — has a supported update
// path (bugs.md: "Compound verifyCommand values accepted at creation cannot be
// updated"). Each replacement timeout must be positive and within limit.
//
// A scope change is reported as errVerifyScopeChanged so the caller can require
// a user confirmation for it rather than rejecting it outright.
func validateVerifyCommandUpdate(oldCommand, newCommand string, limit time.Duration) error {
	newScope, timeouts, err := canonicalVerifyCommand(newCommand)
	if err != nil {
		return err
	}
	if len(timeouts) == 0 {
		return fmt.Errorf("replacement verifyCommand must include a -timeout value")
	}
	for _, text := range timeouts {
		if err := validateTimeoutBound(text, limit); err != nil {
			return err
		}
	}
	oldScope, _, err := canonicalVerifyCommand(oldCommand)
	if err != nil {
		// The recorded command cannot be canonicalized (created before this
		// path existed, or a non-`go test` shell pipeline). Scope equality is
		// then unprovable, so the replacement is treated as a scope CHANGE: the
		// user must authorize it instead of the model rewriting the gate
		// unwatched.
		return fmt.Errorf("%w (the recorded verifyCommand could not be compared: %v)", errVerifyScopeChanged, err)
	}
	if !oldScope.equal(newScope) {
		return errVerifyScopeChanged
	}
	return nil
}

// validateTimeoutBound checks one go test -timeout value against the authorized
// ceiling.
func validateTimeoutBound(text string, limit time.Duration) error {
	timeout, err := time.ParseDuration(text)
	if err != nil {
		return fmt.Errorf("invalid go test timeout %q: %w", text, err)
	}
	if timeout <= 0 {
		return fmt.Errorf("go test timeout must be positive (got %s)", timeout)
	}
	if limit <= 0 {
		limit = defaultVerifyTimeoutLimit
	}
	if timeout > limit {
		return fmt.Errorf("go test timeout must be at most %s (got %s)", limit, timeout)
	}
	return nil
}

// verifyScope is the timeout-free canonical form of a verify command: the
// literal argument vector of every statement, in order.
type verifyScope [][]string

// equal reports whether two scopes are the same verification.
func (s verifyScope) equal(other verifyScope) bool {
	if len(s) != len(other) {
		return false
	}
	for i := range s {
		if !slices.Equal(s[i], other[i]) {
			return false
		}
	}
	return true
}

// canonicalVerifyCommand parses a verify command into its timeout-free scope and
// the timeout values it carries. Every statement must be a simple literal
// command (no expansions, pipelines, redirects, or assignments): none of those
// can be proven scope-preserving by static comparison. At least one statement
// must be a `go test` invocation, otherwise there is no timeout to manage.
func canonicalVerifyCommand(command string) (verifyScope, []string, error) {
	stmts, err := parseVerifyStatements(command)
	if err != nil {
		return nil, nil, err
	}
	scope := make(verifyScope, 0, len(stmts))
	timeouts := make([]string, 0, len(stmts))
	sawGoTest := false
	for _, stmt := range stmts {
		base, timeout, err := canonicalStatement(stmt)
		if err != nil {
			return nil, nil, err
		}
		if timeout != "" {
			timeouts = append(timeouts, timeout)
		}
		if isGoTestInvocation(base) {
			sawGoTest = true
		}
		scope = append(scope, base)
	}
	if !sawGoTest {
		return nil, nil, errVerifyNeedsGoTest
	}
	return scope, timeouts, nil
}

// parseVerifyStatements parses a command and flattens it to its leaf statements.
func parseVerifyStatements(command string) ([]*syntax.Stmt, error) {
	file, err := syntax.NewParser().Parse(strings.NewReader(command), "")
	if err != nil {
		return nil, fmt.Errorf("invalid go test verifyCommand: %w", err)
	}
	stmts, err := flattenStatements(file)
	if err != nil {
		return nil, err
	}
	if len(stmts) == 0 {
		return nil, errVerifyNeedsGoTest
	}
	return stmts, nil
}

// canonicalStatement returns one statement's timeout-free argument vector and
// the `go test -timeout` value it carried ("" when it is not a go test run with
// a timeout).
func canonicalStatement(stmt *syntax.Stmt) ([]string, string, error) {
	call, err := simpleLiteralCall(stmt)
	if err != nil {
		return nil, "", err
	}
	args, err := literalShellWords(call.Args)
	if err != nil {
		return nil, "", err
	}
	if !isGoTestInvocation(args) {
		return args, "", nil
	}
	base, timeout, err := stripGoTestTimeout(args)
	if err != nil {
		return nil, "", err
	}
	return base, timeout, nil
}

// isGoTestInvocation reports whether argv is a `go test` call.
func isGoTestInvocation(args []string) bool {
	return len(args) > 1 && args[0] == "go" && args[1] == "test"
}

// flattenStatements walks a parsed command down to its LEAF statements, so a
// compound gate (`make check && go test …`, `a || b`) is compared statement by
// statement. Only && and || lists are accepted: pipelines redirect a command's
// output into another program, which no static comparison can prove
// scope-preserving.
func flattenStatements(file *syntax.File) ([]*syntax.Stmt, error) {
	var out []*syntax.Stmt
	var walk func(*syntax.Stmt) error
	walk = func(stmt *syntax.Stmt) error {
		if bin, ok := stmt.Cmd.(*syntax.BinaryCmd); ok {
			if bin.Op != syntax.AndStmt && bin.Op != syntax.OrStmt {
				return fmt.Errorf("verifyCommand timeout update requires literal commands joined by && or ||, without pipelines")
			}
			if err := walk(bin.X); err != nil {
				return err
			}
			return walk(bin.Y)
		}
		out = append(out, stmt)
		return nil
	}
	for _, stmt := range file.Stmts {
		if err := walk(stmt); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func simpleLiteralCall(stmt *syntax.Stmt) (*syntax.CallExpr, error) {
	call, ok := stmt.Cmd.(*syntax.CallExpr)
	if !ok || hasShellOperators(stmt) || len(call.Assigns) > 0 {
		return nil, fmt.Errorf("verifyCommand update requires simple literal commands without shell expansions or redirects")
	}
	return call, nil
}

func hasShellOperators(stmt *syntax.Stmt) bool {
	return stmt.Negated || stmt.Background || stmt.Coprocess || stmt.Disown || len(stmt.Redirs) > 0
}

func literalShellWords(words []*syntax.Word) ([]string, error) {
	args := make([]string, len(words))
	for i, word := range words {
		value, ok := literalShellWord(word)
		if !ok {
			return nil, fmt.Errorf("verifyCommand timeout update requires literal go test arguments without shell expansion")
		}
		args[i] = value
	}
	return args, nil
}

func literalShellWord(word *syntax.Word) (string, bool) {
	var b strings.Builder
	for _, part := range word.Parts {
		switch p := part.(type) {
		case *syntax.Lit:
			b.WriteString(p.Value)
		case *syntax.SglQuoted:
			if p.Dollar {
				return "", false
			}
			b.WriteString(p.Value)
		case *syntax.DblQuoted:
			value, ok := literalDoubleQuoted(p)
			if !ok {
				return "", false
			}
			b.WriteString(value)
		default:
			return "", false
		}
	}
	return b.String(), true
}

func literalDoubleQuoted(quoted *syntax.DblQuoted) (string, bool) {
	if quoted.Dollar {
		return "", false
	}
	var b strings.Builder
	for _, part := range quoted.Parts {
		lit, ok := part.(*syntax.Lit)
		if !ok {
			return "", false
		}
		b.WriteString(lit.Value)
	}
	return b.String(), true
}

func stripGoTestTimeout(args []string) ([]string, string, error) {
	base := make([]string, 0, len(args))
	var timeout string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "-timeout" || arg == "--timeout" {
			if i+1 >= len(args) {
				return nil, "", fmt.Errorf("go test %s requires a duration", arg)
			}
			if timeout != "" {
				return nil, "", fmt.Errorf("go test command contains multiple timeout flags")
			}
			timeout = args[i+1]
			i++
			continue
		}
		if value, ok := inlineGoTestTimeout(arg); ok {
			if timeout != "" {
				return nil, "", fmt.Errorf("go test command contains multiple timeout flags")
			}
			timeout = value
			continue
		}
		base = append(base, arg)
	}
	return base, timeout, nil
}

func inlineGoTestTimeout(arg string) (string, bool) {
	for _, prefix := range []string{"-timeout=", "--timeout="} {
		if strings.HasPrefix(arg, prefix) {
			return strings.TrimPrefix(arg, prefix), true
		}
	}
	return "", false
}
