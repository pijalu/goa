// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/internal/webui/chat"
)

type sessionCatalog struct {
	store *core.SessionStore
}

func previewSessionLimit(name string, limit int) (int, error) {
	if !validSessionName(name) {
		return 0, chat.NewActionError("session_not_found", "")
	}
	if limit < 0 {
		return 0, chat.NewActionError("validation_error", "limit must be >= 0")
	}
	if limit == 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	return limit, nil
}

func (c *sessionCatalog) scanPreviewRing(ctx context.Context, name string, limit int) ([]agentic.OutputEvent, int, int, error) {
	maxKeep := limit * 40
	if maxKeep < 512 {
		maxKeep = 512
	}
	if maxKeep > 20000 {
		maxKeep = 20000
	}
	ring := make([]agentic.OutputEvent, maxKeep)
	totalSeen := 0
	_, err := c.store.ScanSessionEvents(name, func(_ int, ev agentic.OutputEvent) bool {
		if ctx.Err() != nil {
			return false
		}
		ring[totalSeen%maxKeep] = ev
		totalSeen++
		return true
	})
	if err != nil {
		return nil, 0, maxKeep, err
	}
	kept := make([]agentic.OutputEvent, 0, minIntLocal(totalSeen, maxKeep))
	if totalSeen <= maxKeep {
		kept = append(kept, ring[:totalSeen]...)
		return kept, totalSeen, maxKeep, nil
	}
	start := totalSeen % maxKeep
	kept = append(kept, ring[start:]...)
	kept = append(kept, ring[:start]...)
	return kept, totalSeen, maxKeep, nil
}

func appendPreviewUserItem(all []chat.ChatItem, content, title string) ([]chat.ChatItem, string) {
	txt := ansi.Strip(content)
	if strings.TrimSpace(txt) == "" {
		return all, title
	}
	all = append(all, chat.ChatItem{Kind: "user", Markdown: txt})
	if title == "" {
		title = txt
	}
	return all, title
}

func appendPreviewAssistantItem(all []chat.ChatItem, m agentic.Message) []chat.ChatItem {
	body := ansi.Strip(m.Content)
	th := ansi.Strip(m.Thinking)
	if strings.TrimSpace(body) == "" && strings.TrimSpace(th) == "" {
		return all
	}
	return append(all, chat.ChatItem{Kind: "assistant", Markdown: body, Thinking: th})
}

func previewItemsFromHistory(hist []agentic.Message, title string) ([]chat.ChatItem, string) {
	all := make([]chat.ChatItem, 0, len(hist))
	for _, m := range hist {
		switch m.Role {
		case agentic.User:
			all, title = appendPreviewUserItem(all, m.Content, title)
		case agentic.Assistant:
			all = appendPreviewAssistantItem(all, m)
		}
	}
	return all, title
}

func buildSessionPreviewResult(name string, meta core.SessionInfo, all []chat.ChatItem, title string, limit, totalSeen, maxKeep int) chat.SessionPreviewResult {
	truncated := len(all) > limit || totalSeen > maxKeep
	if len(all) > limit {
		all = all[len(all)-limit:]
	}
	dateMS := meta.Date.UnixMilli()
	for i := range all {
		all[i].ID = fmt.Sprintf("preview-%d", i)
		all[i].CreatedAtMS = dateMS
	}
	if all == nil {
		all = []chat.ChatItem{}
	}
	if title == "" {
		title = name
	}
	return chat.SessionPreviewResult{
		Name:          name,
		Title:         firstLineTrimmed(title, 120),
		DateMS:        dateMS,
		EventCount:    meta.EventCount,
		TokenTotal:    meta.TokenTotal,
		Items:         all,
		TotalReturned: len(all),
		Truncated:     truncated,
	}
}

func (c *sessionCatalog) PreviewSession(ctx context.Context, name string, limit int) (chat.SessionPreviewResult, error) {
	limit, err := previewSessionLimit(name, limit)
	if err != nil {
		return chat.SessionPreviewResult{}, err
	}
	if c == nil || c.store == nil {
		return chat.SessionPreviewResult{}, chat.NewActionError("session_not_found", "")
	}
	meta, ok := c.store.SessionMeta(name)
	if !ok {
		return chat.SessionPreviewResult{}, chat.NewActionError("session_not_found", "")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	kept, totalSeen, maxKeep, err := c.scanPreviewRing(ctx, name, limit)
	if err != nil {
		return chat.SessionPreviewResult{}, chat.NewActionError("session_not_found", "")
	}
	all, title := previewItemsFromHistory(agentic.EventsToHistory(kept), ansi.Strip(meta.FirstMessage))
	return buildSessionPreviewResult(name, meta, all, title, limit, totalSeen, maxKeep), nil
}

func minIntLocal(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func validSessionName(name string) bool {
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name {
		return false
	}
	if strings.ContainsAny(name, "/\\\x00") {
		return false
	}
	for _, r := range name {
		if r < 32 || r == 127 {
			return false
		}
	}
	return true
}
