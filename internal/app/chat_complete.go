// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/pijalu/goa/internal/filefind"
	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/pijalu/goa/tui"
)

const (
	completionBudget     = 200 * time.Millisecond
	completionFileBudget = 160 * time.Millisecond
	completionMaxItems   = 100
)

var errArgCompletionFailed = errors.New("argument completion failed")

type completionCatalog struct {
	names        []string
	descriptions map[string]string
	freqOrder    map[string]int
	minThreshold int
	maxMostUsed  int
	fingerprint  string
}

type completionArgResult struct {
	items []chat.CompletionItem
	err   error
}

func buildCompletionCatalogOnLoop(subs *subsystems) *completionCatalog {
	names := []string{}
	descs := make(map[string]string)
	var aliases map[string]string
	minThresh, maxMost := 0, 0
	freq := make(map[string]int)
	if subs != nil {
		if subs.registry != nil {
			names, descs = collectCmdNames(subs.registry)
		}
		if cfg := subs.liveConfig(); cfg != nil {
			aliases = cfg.Aliases
			minThresh = cfg.Completion.MinUsageThreshold
			maxMost = cfg.Completion.MaxMostUsed
		} else if subs.cfg != nil {
			aliases = subs.cfg.Aliases
			minThresh = subs.cfg.Completion.MinUsageThreshold
			maxMost = subs.cfg.Completion.MaxMostUsed
		}
		if subs.commandStats != nil {
			for k, v := range subs.commandStats.All() {
				freq[k] = v
			}
		}
	}
	addAliases(names, descs, aliases)
	copiedNames := append([]string(nil), names...)
	snap := &completionCatalog{
		names:        copiedNames,
		descriptions: descs,
		freqOrder:    freq,
		minThreshold: minThresh,
		maxMostUsed:  maxMost,
	}
	snap.fingerprint = completionFingerprint(snap)
	return snap
}

func completionFingerprint(s *completionCatalog) string {
	var b strings.Builder
	for _, n := range s.names {
		b.WriteString("n:")
		b.WriteString(n)
		b.WriteByte('\n')
	}
	keys := make([]string, 0, len(s.descriptions))
	for k := range s.descriptions {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(&b, "d:%s=%s\n", k, s.descriptions[k])
	}
	fkeys := make([]string, 0, len(s.freqOrder))
	for k := range s.freqOrder {
		fkeys = append(fkeys, k)
	}
	sort.Strings(fkeys)
	for _, k := range fkeys {
		fmt.Fprintf(&b, "f:%s=%d\n", k, s.freqOrder[k])
	}
	fmt.Fprintf(&b, "t:%d:%d\n", s.minThreshold, s.maxMostUsed)
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// refreshCompletionCatalogOnLoop publishes an immutable catalog snapshot.
// Must run on commandLoop.
func (ca *chatActions) refreshCompletionCatalogOnLoop() {
	if ca == nil || ca.app == nil {
		return
	}
	snap := buildCompletionCatalogOnLoop(ca.app.subs)
	ca.compCatalog.Store(snap)
}

func (ca *chatActions) refreshCompletionCatalogIfChangedOnLoop() {
	if ca == nil || ca.app == nil {
		return
	}
	snap := buildCompletionCatalogOnLoop(ca.app.subs)
	old := ca.compCatalog.Load()
	ca.compCatalog.Store(snap)
	if old != nil && old.fingerprint != snap.fingerprint && ca.proj != nil {
		ca.proj.Emit([]chat.Op{{
			Op:   chat.OpCompletionInvalidate,
			Data: mustRawJSON(map[string]any{"reason": "commands"}),
		}})
	}
}

func (ca *chatActions) catalogSnapshot(ctx context.Context) (*completionCatalog, error) {
	if snap := ca.compCatalog.Load(); snap != nil {
		return snap, nil
	}
	ch := make(chan *completionCatalog, 1)
	ca.applyRunner(func() {
		if ctx.Err() != nil {
			return
		}
		ca.refreshCompletionCatalogOnLoop()
		if s := ca.compCatalog.Load(); s != nil {
			ch <- s
		}
	})
	select {
	case s := <-ch:
		return s, nil
	case <-ctx.Done():
		return nil, chat.NewActionError("command_loop_busy", "completion busy")
	}
}

// Complete implements completion for slash commands, colon args, and @files.
func (ca *chatActions) Complete(ctx context.Context, req chat.CompletionRequest) (chat.CompletionResponse, error) {
	pos, trigger, startByte, pathPrefix, err := ca.resolveCompletionSpan(req)
	if err != nil {
		return chat.CompletionResponse{}, err
	}
	if trigger == "none" {
		return completionResponseFor(req, startByte, "none", nil), nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var cancel context.CancelFunc
	if _, ok := ctx.Deadline(); !ok {
		ctx, cancel = context.WithTimeout(ctx, completionBudget)
		defer cancel()
	}

	textBefore := req.Text[:pos]
	lineStart := strings.LastIndexByte(textBefore, '\n') + 1
	lineBefore := textBefore[lineStart:]

	switch trigger {
	case "at":
		return ca.runAtFileCompletion(ctx, req, startByte, pathPrefix)
	case "slash":
		return ca.runSlashCompletion(ctx, req, startByte, lineBefore)
	default:
		return ca.runArgCompletion(ctx, req, startByte, lineBefore)
	}
}

func (ca *chatActions) resolveCompletionSpan(req chat.CompletionRequest) (pos int, trigger string, startByte int, pathPrefix string, err error) {
	if len(req.Text) > chat.MaxPromptTextBytes {
		return 0, "", 0, "", chat.NewActionError("text_too_large", "text exceeds 256 KiB limit")
	}
	if strings.IndexByte(req.Text, 0) >= 0 {
		return 0, "", 0, "", chat.NewActionError("validation_error", "text contains NUL")
	}
	pos, err = chat.UTF16CursorToByteOffset(req.Text, req.CursorUTF16)
	if err != nil {
		return 0, "", 0, "", err
	}
	textBefore := req.Text[:pos]
	lineStart := strings.LastIndexByte(textBefore, '\n') + 1
	lineBefore := textBefore[lineStart:]

	if pos >= 1 && strings.HasPrefix(textBefore, "/") && strings.HasPrefix(lineBefore, "/") {
		trig := "slash"
		if strings.Contains(lineBefore, ":") {
			trig = "arg"
		}
		return pos, trig, 0, "", nil
	}
	if trig, sb, pp, ok := atCompletionSpan(textBefore); ok {
		return pos, trig, sb, pp, nil
	}
	return pos, "none", pos, "", nil
}

func atCompletionSpan(textBefore string) (string, int, string, bool) {
	atIdx := strings.LastIndex(textBefore, "@")
	if atIdx < 0 || !tui.IsTokenStart(textBefore, atIdx) {
		return "", 0, "", false
	}
	s := textBefore[atIdx+1:]
	if strings.HasPrefix(s, "\"") {
		rest := s[1:]
		if strings.Contains(rest, "\"") || strings.Contains(rest, "\n") {
			return "", 0, "", false
		}
		return "at", atIdx, rest, true
	}
	if strings.ContainsAny(s, " \t\n\"") {
		return "", 0, "", false
	}
	return "at", atIdx, s, true
}

func completionResponseFor(req chat.CompletionRequest, startByte int, trigger string, items []chat.CompletionItem) chat.CompletionResponse {
	if items == nil {
		items = []chat.CompletionItem{}
	}
	return chat.CompletionResponse{
		Items:       items,
		ReplaceFrom: utf16LenStringLocal(stringFromByteSafe(req.Text, startByte)),
		ReplaceTo:   req.CursorUTF16,
		Trigger:     trigger,
		KeepOpen:    len(items) > 0 && keepOpenForValue(items[0].Value),
		Generation:  req.Generation,
		ClientSeq:   req.ClientSeq,
	}
}

func stringFromByteSafe(s string, b int) string {
	if b < 0 || b > len(s) {
		return ""
	}
	return s[:b]
}

func keepOpenForValue(ins string) bool {
	return strings.HasSuffix(ins, "/") ||
		strings.HasSuffix(ins, ":") ||
		(strings.HasPrefix(ins, "@\"") && strings.IndexByte(ins[2:], '"') < 0)
}

func minCompletionDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

func atPrefixBlocked(p string) bool {
	lower := strings.ToLower(p)
	return strings.HasPrefix(p, "~") ||
		strings.HasPrefix(lower, "file://") ||
		strings.HasPrefix(p, "\\\\") ||
		(len(p) >= 2 && p[1] == ':')
}

func (ca *chatActions) runAtFileCompletion(ctx context.Context, req chat.CompletionRequest, startByte int, pathPrefix string) (chat.CompletionResponse, error) {
	if atPrefixBlocked(pathPrefix) {
		return completionResponseFor(req, startByte, "at", nil), nil
	}
	workdir, evalRoot := ca.workspaceRoots()
	if workdir == "" {
		return completionResponseFor(req, startByte, "at", nil), nil
	}
	deadline, hasDeadline := ctx.Deadline()
	budget := completionFileBudget
	if hasDeadline {
		budget = minCompletionDuration(time.Until(deadline)-40*time.Millisecond, completionFileBudget)
	}
	if budget <= 0 {
		return chat.CompletionResponse{}, chat.NewActionError("command_loop_busy", "completion busy")
	}
	entries := filefind.New(workdir).WithFD(true).WithTimeout(budget).Complete(pathPrefix)
	if ctx.Err() != nil {
		return chat.CompletionResponse{}, chat.NewActionError("command_loop_busy", "completion busy")
	}
	items := make([]chat.CompletionItem, 0, len(entries))
	seen := make(map[string]bool, len(entries))
	for _, e := range entries {
		pathOut, ok := chatFileCompletionAllowed(workdir, evalRoot, e.Path, e.IsDir)
		if !ok {
			continue
		}
		val := atItemValue(pathOut)
		if seen[val] {
			continue
		}
		seen[val] = true
		desc := "file"
		if strings.HasSuffix(pathOut, "/") {
			desc = "directory"
		}
		items = append(items, chat.CompletionItem{
			Value:       val,
			Display:     pathOut,
			Description: desc,
			Category:    "file",
		})
		if len(items) >= completionMaxItems {
			break
		}
	}
	return completionResponseFor(req, startByte, "at", items), nil
}

func (ca *chatActions) workspaceRoots() (string, string) {
	if ca != nil {
		if ca.workdir != "" {
			return ca.workdir, ca.evalRoot
		}
		if ca.app != nil && ca.app.subs != nil {
			return ca.app.subs.projectDir, ca.app.subs.projectDir
		}
	}
	return "", ""
}

func relNonEscaping(rel string) bool {
	if rel == "" || rel == "." || rel == ".." || filepath.IsAbs(rel) {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func validChatFileToken(raw string) bool {
	return raw != "" && raw != "." && !filepath.IsAbs(raw) && strings.IndexByte(raw, 0) < 0
}

func chatFileLexicalRel(workdir, evalRoot, raw string) (lex, relLex string, ok bool) {
	if !validChatFileToken(raw) {
		return "", "", false
	}
	lex = filepath.Clean(filepath.Join(workdir, raw))
	relLex, err := filepath.Rel(workdir, lex)
	if err != nil || !relNonEscaping(relLex) {
		return "", "", false
	}
	if filepath.Clean(workdir) != filepath.Clean(evalRoot) {
		if relEval, err := filepath.Rel(evalRoot, lex); err != nil || !relNonEscaping(relEval) {
			return "", "", false
		}
	}
	return lex, relLex, true
}

func chatFileRealContained(evalRoot, lex string) bool {
	resolved, err := filepath.EvalSymlinks(lex)
	if err != nil {
		return false
	}
	relReal, err := filepath.Rel(evalRoot, resolved)
	return err == nil && relReal != "." && relNonEscaping(relReal)
}

func chatFileCompletionAllowed(workdir, evalRoot, entryPath string, entryIsDir bool) (string, bool) {
	lex, relLex, ok := chatFileLexicalRel(workdir, evalRoot, strings.TrimSuffix(entryPath, "/"))
	if !ok || !chatFileRealContained(evalRoot, lex) {
		return "", false
	}
	isDirOut := entryIsDir || strings.HasSuffix(entryPath, "/")
	pathOut := filepath.ToSlash(relLex)
	if isDirOut && !strings.HasSuffix(pathOut, "/") {
		pathOut += "/"
	}
	return pathOut, true
}

func atItemValue(pathOut string) string {
	isDir := strings.HasSuffix(pathOut, "/")
	core := strings.TrimSuffix(pathOut, "/")
	if strings.Contains(pathOut, "\"") {
		return "@" + pathOut
	}
	if strings.ContainsAny(core, " \t") {
		if isDir {
			return "@\"" + pathOut
		}
		return "@\"" + pathOut + "\""
	}
	return "@" + pathOut
}

func (ca *chatActions) runSlashCompletion(ctx context.Context, req chat.CompletionRequest, startByte int, lineBefore string) (chat.CompletionResponse, error) {
	snap, err := ca.catalogSnapshot(ctx)
	if err != nil {
		return chat.CompletionResponse{}, err
	}
	if ctx.Err() != nil {
		return chat.CompletionResponse{}, chat.NewActionError("command_loop_busy", "completion busy")
	}
	cc := completerFromCatalog(snap, false, nil)
	return completionResponseFor(req, startByte, "slash", completerItemsToWire(cc.Complete(lineBefore))), nil
}

func (ca *chatActions) acquireArgSem() bool {
	if ca.argSem == nil {
		ca.argSem = make(chan struct{}, 4)
	}
	select {
	case ca.argSem <- struct{}{}:
		return true
	default:
		return false
	}
}

func (ca *chatActions) runArgCompletionJob(ctx context.Context, snap *completionCatalog, lineBefore string, ch chan<- completionArgResult) {
	defer func() {
		<-ca.argSem
		if r := recover(); r != nil {
			select {
			case ch <- completionArgResult{err: errArgCompletionFailed}:
			default:
			}
		}
	}()
	if ctx.Err() != nil {
		ch <- completionArgResult{err: ctx.Err()}
		return
	}
	var argFn func(string, string) []tui.Completion
	if ca.app != nil {
		argFn = ca.app.buildArgCompleter()
	}
	cc := completerFromCatalog(snap, true, argFn)
	ch <- completionArgResult{items: completerItemsToWire(cc.Complete(lineBefore))}
}

func argCompletionResponse(ctx context.Context, req chat.CompletionRequest, startByte int, ch <-chan completionArgResult) (chat.CompletionResponse, error) {
	select {
	case r := <-ch:
		if r.err != nil {
			return chat.CompletionResponse{}, chat.NewActionError("command_loop_busy", "completion busy")
		}
		return completionResponseFor(req, startByte, "arg", r.items), nil
	case <-ctx.Done():
		return chat.CompletionResponse{}, chat.NewActionError("command_loop_busy", "completion busy")
	}
}

func (ca *chatActions) runArgCompletion(ctx context.Context, req chat.CompletionRequest, startByte int, lineBefore string) (chat.CompletionResponse, error) {
	if !ca.acquireArgSem() {
		return chat.CompletionResponse{}, chat.NewActionError("command_loop_busy", "argument completion busy")
	}
	snap, err := ca.catalogSnapshot(ctx)
	if err != nil {
		<-ca.argSem
		return chat.CompletionResponse{}, err
	}
	ch := make(chan completionArgResult, 1)
	ca.applyRunner(func() { ca.runArgCompletionJob(ctx, snap, lineBefore, ch) })
	return argCompletionResponse(ctx, req, startByte, ch)
}

func completerFromCatalog(snap *completionCatalog, withArgs bool, argFn func(string, string) []tui.Completion) *tui.CommandCompleter {
	cc := tui.NewCommandCompleter(append([]string(nil), snap.names...), copyStringMap(snap.descriptions))
	cc.SetFreqOrder(copyIntMap(snap.freqOrder))
	cc.SetMinThreshold(snap.minThreshold)
	cc.SetMaxMostUsed(snap.maxMostUsed)
	if withArgs && argFn != nil {
		cc.SetArgCompleter(argFn)
	}
	return cc
}

func completerItemsToWire(cands []tui.Completion) []chat.CompletionItem {
	out := make([]chat.CompletionItem, 0, len(cands))
	seen := make(map[string]bool, len(cands))
	for _, c := range cands {
		if !strings.HasPrefix(c.Value, "/") || seen[c.Value] {
			continue
		}
		seen[c.Value] = true
		disp := c.Display
		if disp == "" {
			disp = c.Value
		}
		out = append(out, chat.CompletionItem{
			Value:       c.Value,
			Display:     disp,
			Description: c.Description,
			Category:    compCategoryString(c.Category),
		})
		if len(out) >= completionMaxItems {
			break
		}
	}
	return out
}

func compCategoryString(cat tui.CompCategory) string {
	switch cat {
	case tui.CatMostUsed:
		return "most_used"
	case tui.CatCommand:
		return "command"
	case tui.CatModifier:
		return "modifier"
	case tui.CatHistory:
		return "history"
	case tui.CatFiles:
		return "file"
	default:
		return "other"
	}
}

func copyStringMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func copyIntMap(m map[string]int) map[string]int {
	out := make(map[string]int, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
