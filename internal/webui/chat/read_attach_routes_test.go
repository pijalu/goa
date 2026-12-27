package chat

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"
)

func TestChatReadRoutes(t *testing.T) {
	env := newChatTestEnv(t, nil)
	s := env.s

	t.Run("POST /chat/history gates and full paging", func(t *testing.T) {
		runHistoryGatesAndPaging(t, env, s)
	})
	t.Run("GET /chat/items/{id}/output", func(t *testing.T) {
		runToolOutputRoute(t, env, s)
	})
	t.Run("POST /chat/complete gates, sem, error mapping, recover", func(t *testing.T) {
		runCompleteRoute(t, env, s)
	})
	t.Run("POST /chat/session-preview gates and uniform 404", func(t *testing.T) {
		runSessionPreviewRoute(t, env, s)
	})
	t.Run("GET /chat/pager/{id} and cache bounds", func(t *testing.T) {
		testPagerRoutes(t, env)
	})
	t.Run("GET /chat/metrics content type and 10/2 bucket", func(t *testing.T) {
		assertMetricsRouteAndBucket(t, env)
	})
}

func runHistoryGatesAndPaging(t *testing.T, env *chatTestEnv, s *Server) {
	t.Helper()
	assertHistoryRequestGates(t, env)
	seedHistoryItems(env)
	seen, pages := collectHistoryPages(t, env, s)
	if len(seen) != 250 || pages != 3 || seen[0] != "250" || seen[len(seen)-1] != "1" {
		t.Fatalf("history paging got %d items in %d pages (first=%s last=%s)", len(seen), pages, seen[0], seen[len(seen)-1])
	}
	// Verify explicit limit=0 -> default 100 and chronological ascending order.
	rec := env.postActionJSON("/chat/history", map[string]any{"limit": 0}, "", nil)
	pg := decodeHTTPJSON[HistoryPageResult](t, rec.Body.Bytes())
	if len(pg.Items) != 100 || pg.Items[0].ID != "151" || pg.Items[99].ID != "250" {
		t.Fatalf("default limit slice wrong: len=%d first=%s last=%s", len(pg.Items), pg.Items[0].ID, pg.Items[99].ID)
	}
}

func assertHistoryRequestGates(t *testing.T, env *chatTestEnv) {
	t.Helper()
	rec := env.do("POST", "/chat/history", []byte(`{}`), nil)
	assertRESTError(t, rec, 415, "unsupported_media_type")
	rec = env.postActionJSON("/chat/history?s=stale", map[string]any{}, "", nil)
	assertRESTError(t, rec, 409, "stale_session")
	rec = env.postActionJSON("/chat/history?epoch=stale", map[string]any{}, "", nil)
	assertRESTError(t, rec, 409, "stale_session")
	rec = env.postActionJSON("/chat/history", map[string]any{"limit": -1}, "", nil)
	assertRESTError(t, rec, 400, "validation_error")
	rec = env.postActionJSON("/chat/history", map[string]any{"before_cursor": "not-valid-base64!!"}, "", nil)
	assertRESTError(t, rec, 400, "invalid_cursor")
}

func seedHistoryItems(env *chatTestEnv) {
	items := make([]ChatItem, 250)
	for i := range items {
		items[i] = ChatItem{ID: strconv.Itoa(i + 1), Kind: "user", Markdown: "m" + strconv.Itoa(i+1)}
	}
	env.proj.ResetHistoryWithOutputs(items, "truncate", nil)
}

func collectHistoryPages(t *testing.T, env *chatTestEnv, s *Server) ([]string, int) {
	t.Helper()
	var seen []string
	cursor := ""
	pages := 0
	for {
		page := fetchHistoryPage(t, env, s, cursor)
		seen = appendHistoryIDsReversed(seen, page.Items)
		pages++
		if !page.HasMore {
			if page.OldestCursor != "" {
				t.Fatal("oldest_cursor non-empty when HasMore false")
			}
			return seen, pages
		}
		cursor = page.OldestCursor
		if pages > 10 {
			t.Fatal("too many pages")
		}
	}
}

func fetchHistoryPage(t *testing.T, env *chatTestEnv, s *Server, cursor string) HistoryPageResult {
	t.Helper()
	body := map[string]any{}
	if cursor != "" {
		body["before_cursor"] = cursor
	}
	rec := env.postActionJSON("/chat/history?s=sess-1&epoch="+s.proj.CurrentEpoch(), body, "", nil)
	if rec.Code != 200 {
		t.Fatalf("history status %d: %s", rec.Code, rec.Body.String())
	}
	page := decodeHTTPJSON[HistoryPageResult](t, rec.Body.Bytes())
	if page.Items == nil {
		t.Fatal("history items must be non-nil")
	}
	if page.Epoch != s.proj.CurrentEpoch() {
		t.Fatalf("history epoch mismatch")
	}
	return page
}

func appendHistoryIDsReversed(seen []string, items []ChatItem) []string {
	for i := len(items) - 1; i >= 0; i-- {
		seen = append(seen, items[i].ID)
	}
	return seen
}

func runToolOutputRoute(t *testing.T, env *chatTestEnv, s *Server) {
	t.Helper()
	full := "🙂你好世界" + strings.Repeat("ab", 50)
	prefix := servedToolOutputChunk("tool1", s.proj.CurrentEpoch(), full, 0, 30).Text
	env.proj.ResetHistoryWithOutputs([]ChatItem{
		{ID: "user-1", Kind: "user", Markdown: "not a tool"},
		{ID: "tool-1", Kind: "tool", Tool: &ToolItem{ToolCallID: "c1", Name: "bash", Status: "ok", Output: prefix}},
	}, "truncate", map[string]string{"tool-1": full})

	rec := env.do("GET", "/chat/items/tool-1/output?s=stale", nil, nil)
	assertRESTError(t, rec, 409, "stale_session")
	rec = env.do("GET", "/chat/items/tool-1/output?offset=-1", nil, nil)
	assertRESTError(t, rec, 400, "invalid_cursor")
	rec = env.do("GET", "/chat/items/tool-1/output?limit=0", nil, nil)
	assertRESTError(t, rec, 400, "invalid_cursor")
	rec = env.do("GET", "/chat/items/tool-1/output?offset=abc", nil, nil)
	assertRESTError(t, rec, 400, "invalid_cursor")
	rec = env.do("GET", "/chat/items/missing/output", nil, nil)
	assertRESTError(t, rec, 404, "not_found")
	rec = env.do("GET", "/chat/items/user-1/output", nil, nil)
	assertRESTError(t, rec, 404, "not_found")

	// Sequential reassembly with tiny page size 3 over multibyte runes.
	if got := collectToolOutputChunks(t, env, s, len(full)); got != full {
		t.Fatalf("reassembled text mismatch: got len %d want %d", len(got), len(full))
	}
}

func collectToolOutputChunks(t *testing.T, env *chatTestEnv, s *Server, total int) string {
	t.Helper()
	var sb strings.Builder
	off := 0
	for i := 0; i < 500; i++ {
		rec := env.do("GET", "/chat/items/tool-1/output?limit=3&offset="+strconv.Itoa(off), nil, nil)
		if rec.Code != 200 {
			t.Fatalf("chunk status %d body %s", rec.Code, rec.Body.String())
		}
		ch := decodeHTTPJSON[ToolOutputChunk](t, rec.Body.Bytes())
		assertChunkMetadata(t, ch, s.proj.CurrentEpoch(), total)
		sb.WriteString(ch.Text)
		if ch.EOF {
			break
		}
		if ch.NextOffset <= off {
			t.Fatalf("non-progressing next_offset: %d <= %d", ch.NextOffset, off)
		}
		off = ch.NextOffset
	}
	return sb.String()
}

func assertChunkMetadata(t *testing.T, ch ToolOutputChunk, epoch string, total int) {
	t.Helper()
	if ch.ItemID != "tool-1" || ch.Epoch != epoch || ch.TotalBytes != total {
		t.Fatalf("chunk metadata wrong: %+v", ch)
	}
	if !utf8.ValidString(ch.Text) {
		t.Fatalf("chunk text not valid UTF-8: %q", ch.Text)
	}
}

func runCompleteRoute(t *testing.T, env *chatTestEnv, s *Server) {
	t.Helper()
	assertCompleteRequestGates(t, env)
	assertCompleteHappyAndValidation(t, env)
	assertCompleteErrorMapping(t, env)
	assertCompleteSemaphoreBusy(t, env, s)
	assertCompleteIPBucket(t, env, s)
}

func assertCompleteRequestGates(t *testing.T, env *chatTestEnv) {
	t.Helper()
	rec := env.do("POST", "/chat/complete", []byte(`{}`), nil)
	assertRESTError(t, rec, 415, "unsupported_media_type")
	rec = env.postActionJSON("/chat/complete?s=nope", map[string]any{}, "", nil)
	assertRESTError(t, rec, 409, "stale_session")
}

func assertCompleteHappyAndValidation(t *testing.T, env *chatTestEnv) {
	t.Helper()
	env.actions.complete = func(ctx context.Context, req CompletionRequest) (CompletionResponse, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("complete ctx missing 200ms deadline")
		}
		return CompletionResponse{Items: nil, Trigger: "slash", ReplaceFrom: 0, ReplaceTo: req.CursorUTF16}, nil
	}
	rec := env.postActionJSON("/chat/complete?s=sess-1", map[string]any{"text": "a😀b", "cursor_utf16": 3, "client_seq": 7, "generation": 3}, "", nil)
	if rec.Code != 200 {
		t.Fatalf("complete status %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Fatalf("complete items not non-nil empty slice: %s", rec.Body.String())
	}
	cres := decodeHTTPJSON[CompletionResponse](t, rec.Body.Bytes())
	if cres.Items == nil || cres.ClientSeq != 7 || cres.Generation != 3 {
		t.Fatalf("complete echo wrong: %+v", cres)
	}

	// UTF-16 cursor inside surrogate pair -> 400 invalid_cursor.
	rec = env.postActionJSON("/chat/complete", map[string]any{"text": "a😀b", "cursor_utf16": 2}, "", nil)
	assertRESTError(t, rec, 400, "invalid_cursor")
	// NUL byte -> 400 validation_error.
	rec = env.postActionJSON("/chat/complete", map[string]any{"text": "a\x00b", "cursor_utf16": 1}, "", nil)
	assertRESTError(t, rec, 400, "validation_error")
	// >256 KiB text -> 413 text_too_large.
	rec = env.postActionJSON("/chat/complete", map[string]any{"text": strings.Repeat("x", MaxPromptTextBytes+1), "cursor_utf16": 0}, "", nil)
	assertRESTError(t, rec, 413, "text_too_large")
}

func assertCompleteErrorMapping(t *testing.T, env *chatTestEnv) {
	t.Helper()
	// ActionError passthrough and unknown error / panic mapping.
	env.actions.complete = func(ctx context.Context, req CompletionRequest) (CompletionResponse, error) {
		return CompletionResponse{}, &ActionError{Code: "command_loop_busy", Status: 503, Message: "completion busy"}
	}
	rec := env.postActionJSON("/chat/complete", map[string]any{"text": "/", "cursor_utf16": 1}, "", nil)
	assertRESTError(t, rec, 503, "command_loop_busy")

	env.actions.complete = func(ctx context.Context, req CompletionRequest) (CompletionResponse, error) {
		return CompletionResponse{}, errors.New("secret db path /private/var")
	}
	rec = env.postActionJSON("/chat/complete", map[string]any{"text": "/", "cursor_utf16": 1}, "", nil)
	assertRESTError(t, rec, 500, "internal_error")
	if strings.Contains(rec.Body.String(), "/private") {
		t.Fatal("internal error leaked raw error string")
	}

	env.actions.complete = func(ctx context.Context, req CompletionRequest) (CompletionResponse, error) {
		panic("kaboom")
	}
	rec = env.postActionJSON("/chat/complete", map[string]any{"text": "/", "cursor_utf16": 1}, "", nil)
	assertRESTError(t, rec, 500, "internal_error")
}

func assertCompleteSemaphoreBusy(t *testing.T, env *chatTestEnv, s *Server) {
	t.Helper()
	// completionSem cap 16 full -> 503 "completion busy".
	for i := 0; i < 16; i++ {
		s.completionSem <- struct{}{}
	}
	rec := env.postActionJSON("/chat/complete", map[string]any{"text": "/", "cursor_utf16": 1}, "", nil)
	assertRESTError(t, rec, 503, "command_loop_busy")
	assertErrMessage(t, rec, "completion busy")
	<-s.completionSem
}

func assertCompleteIPBucket(t *testing.T, env *chatTestEnv, s *Server) {
	t.Helper()
	// Per-IP complete bucket 30/15: fresh IP, 30 requests pass bucket, 31st -> 429.
	env.actions.complete = nil
	for i := 0; i < 30; i++ {
		req := httptest.NewRequest("POST", "/chat/complete", strings.NewReader(`{"text":"","cursor_utf16":0}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "203.0.113.50:1234"
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("complete #%d in burst got %d", i, rec.Code)
		}
	}
	req := httptest.NewRequest("POST", "/chat/complete", strings.NewReader(`{"text":"","cursor_utf16":0}`))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "203.0.113.50:1234"
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	assertRESTError(t, rec, 429, "rate_limited")
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("complete 429 missing Retry-After")
	}
	eb := decodeHTTPJSON[map[string]jsonErrorBody](t, rec.Body.Bytes())
	if eb["error"].RetryAfterMS <= 0 {
		t.Fatal("complete 429 missing error.retry_after_ms")
	}
}

func runSessionPreviewRoute(t *testing.T, env *chatTestEnv, s *Server) {
	t.Helper()
	nilCatBody := assertSessionPreviewGatesAndNilCatalog(t, env)
	assertSessionPreviewCatalogLookup(t, env, s, nilCatBody)
	assertSessionPreviewSemaphoreBusy(t, env, s)
	assertSessionPreviewIPBucket(t, env, s)
	s.opts.Catalog = nil
}

func assertSessionPreviewGatesAndNilCatalog(t *testing.T, env *chatTestEnv) string {
	t.Helper()
	rec := env.do("POST", "/chat/session-preview", []byte(`{}`), nil)
	assertRESTError(t, rec, 415, "unsupported_media_type")
	rec = env.postActionJSON("/chat/session-preview", map[string]any{"name": "x", "limit": -1}, "", nil)
	assertRESTError(t, rec, 400, "validation_error")

	// nil Catalog -> uniform 404 session_not_found.
	rec = env.postActionJSON("/chat/session-preview", map[string]any{"name": "x"}, "", nil)
	assertRESTError(t, rec, 404, "session_not_found")
	return rec.Body.String()
}

func assertSessionPreviewCatalogLookup(t *testing.T, env *chatTestEnv, s *Server, nilCatBody string) {
	t.Helper()
	cat := &fakeCatalog{}
	s.opts.Catalog = cat
	cat.err = errors.New("corrupt file /Users/secret/.goa/sessions/bad.jsonl")
	rec := env.postActionJSON("/chat/session-preview", map[string]any{"name": "bad"}, "", nil)
	assertRESTError(t, rec, 404, "session_not_found")
	if rec.Body.String() != nilCatBody {
		t.Fatalf("session_not_found body not uniform: %s vs %s", rec.Body.String(), nilCatBody)
	}

	// Non-live ?s= is routing-only, not rejected; limit 0->50, >200->200.
	cat.err = nil
	cat.res = SessionPreviewResult{Name: "target", Items: nil}
	rec = env.postActionJSON("/chat/session-preview?s=non-live-other", map[string]any{"name": "target", "limit": 0}, "", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Fatalf("session-preview status %d body %s", rec.Code, rec.Body.String())
	}
	if cat.lastLimit != 50 {
		t.Fatalf("limit 0 -> %d, want 50", cat.lastLimit)
	}
	_ = env.postActionJSON("/chat/session-preview", map[string]any{"name": "target", "limit": 500}, "", nil)
	if cat.lastLimit != 200 {
		t.Fatalf("limit 500 -> %d, want 200", cat.lastLimit)
	}
}

func assertSessionPreviewSemaphoreBusy(t *testing.T, env *chatTestEnv, s *Server) {
	t.Helper()
	// Advance fake clock so the 5/5 IP bucket above does not trip semaphore test.
	env.clock.Advance(2 * time.Second)
	s.sessionPreviewSem <- struct{}{}
	s.sessionPreviewSem <- struct{}{}
	rec := env.postActionJSON("/chat/session-preview", map[string]any{"name": "target"}, "", nil)
	assertRESTError(t, rec, 429, "rate_limited")
	if rec.Header().Get("Retry-After") != "1" {
		t.Fatalf("sessionPreviewSem 429 Retry-After = %q, want 1", rec.Header().Get("Retry-After"))
	}
	<-s.sessionPreviewSem
	<-s.sessionPreviewSem
}

func assertSessionPreviewIPBucket(t *testing.T, env *chatTestEnv, s *Server) {
	t.Helper()
	// IP bucket 5/5 on fresh RemoteAddr: 5 pass, 6th -> 429.
	for i := 0; i < 5; i++ {
		req := httptest.NewRequest("POST", "/chat/session-preview", strings.NewReader(`{"name":"target"}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "203.0.113.77:4321"
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("session-preview burst #%d = %d", i, rec.Code)
		}
	}
	req := httptest.NewRequest("POST", "/chat/session-preview", strings.NewReader(`{"name":"target"}`))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "203.0.113.77:4321"
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	assertRESTError(t, rec, 429, "rate_limited")
}

func assertMetricsRouteAndBucket(t *testing.T, env *chatTestEnv) {
	t.Helper()
	for i := 0; i < 10; i++ {
		rec := env.do("GET", "/chat/metrics?s=ignored", nil, nil)
		if rec.Code != 200 {
			t.Fatalf("metrics #%d status %d", i, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "text/plain; version=0.0.4; charset=utf-8" {
			t.Fatalf("metrics Content-Type = %q", ct)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("metrics Cache-Control = %q", cc)
		}
		if !strings.Contains(rec.Body.String(), "goa_webui_chat_active_connections ") {
			t.Fatal("metrics missing active_connections family")
		}
	}
	rec := env.do("GET", "/chat/metrics", nil, nil)
	assertRESTError(t, rec, 429, "rate_limited")
}

func assertErrMessage(t *testing.T, rec *httptest.ResponseRecorder, want string) {
	t.Helper()
	eb := decodeHTTPJSON[map[string]jsonErrorBody](t, rec.Body.Bytes())
	if eb["error"].Message != want {
		t.Fatalf("error.message = %q, want %q", eb["error"].Message, want)
	}
}

type fakeCatalog struct {
	res       SessionPreviewResult
	err       error
	lastLimit int
}

func (c *fakeCatalog) PreviewSession(ctx context.Context, name string, limit int) (SessionPreviewResult, error) {
	c.lastLimit = limit
	if c.err != nil {
		return SessionPreviewResult{}, c.err
	}
	c.res.Name = name
	return c.res, nil
}

func testPagerRoutes(t *testing.T, env *chatTestEnv) {
	s := env.s
	expMS, err := s.PutPagerSnapshot("req1", "a\nb\nc\n")
	if err != nil {
		t.Fatal(err)
	}
	wantExp := env.clock.Now().Add(pagerSnapshotTTL).UnixMilli()
	if expMS != wantExp {
		t.Fatalf("expiresAtMS = %d, want %d", expMS, wantExp)
	}
	assertPagerCursorGates(t, env)
	assertPagerOutOfRangeAndMissing(t, env)
	assertPagerLazyTTLExpiry(t, env)
	assertPagerTruncationMarker(t, env)
	assertPagerFIFOCapAndDelete(t, env)
}

func assertPagerCursorGates(t *testing.T, env *chatTestEnv) {
	t.Helper()
	rec := env.do("GET", "/chat/pager/req1?offset=-1", nil, nil)
	assertRESTError(t, rec, 400, "invalid_cursor")
	rec = env.do("GET", "/chat/pager/req1?limit=0", nil, nil)
	assertRESTError(t, rec, 400, "invalid_cursor")
	rec = env.do("GET", "/chat/pager/req1?s=non-live", nil, nil)
	if rec.Code != 200 {
		t.Fatalf("pager ?s= routing should not be rejected: %d", rec.Code)
	}
	rec = env.do("GET", "/chat/pager/req1?offset=1&limit=1", nil, nil)
	pg := decodeHTTPJSON[PagerPageResult](t, rec.Body.Bytes())
	assertPagerSecondLine(t, pg)
}

func assertPagerSecondLine(t *testing.T, pg PagerPageResult) {
	t.Helper()
	if pg.TotalLines != 3 {
		t.Fatalf("pager page wrong: %+v", pg)
	}
	if pg.Offset != 1 || pg.Limit != 1 || pg.EOF {
		t.Fatalf("pager page wrong: %+v", pg)
	}
	if len(pg.Lines) != 1 {
		t.Fatalf("pager page wrong: %+v", pg)
	}
	if pg.Lines[0] != "b" {
		t.Fatalf("pager page wrong: %+v", pg)
	}
}

func assertPagerOutOfRangeAndMissing(t *testing.T, env *chatTestEnv) {
	t.Helper()
	rec := env.do("GET", "/chat/pager/req1?offset=99", nil, nil)
	pg := decodeHTTPJSON[PagerPageResult](t, rec.Body.Bytes())
	if pg.Lines == nil || len(pg.Lines) != 0 {
		t.Fatalf("out-of-range pager offset wrong: %+v", pg)
	}
	if !pg.EOF || pg.Offset != 3 {
		t.Fatalf("out-of-range pager offset wrong: %+v", pg)
	}
	if !strings.Contains(rec.Body.String(), `"lines":[]`) {
		t.Fatalf("pager lines serialized null: %s", rec.Body.String())
	}
	rec = env.do("GET", "/chat/pager/missing-id", nil, nil)
	assertRESTError(t, rec, 404, "not_found")
}

func assertPagerLazyTTLExpiry(t *testing.T, env *chatTestEnv) {
	t.Helper()
	// Lazy TTL expiry.
	env.clock.Advance(pagerSnapshotTTL + time.Second)
	rec := env.do("GET", "/chat/pager/req1", nil, nil)
	assertRESTError(t, rec, 404, "not_found")
}

func assertPagerTruncationMarker(t *testing.T, env *chatTestEnv) {
	t.Helper()
	s := env.s
	// 2 MiB line-boundary truncation with marker line.
	bigLine := strings.Repeat("z", 4096)
	var sb strings.Builder
	for i := 0; i < 600; i++ {
		sb.WriteString(bigLine)
		sb.WriteByte('\n')
	}
	if _, err := s.PutPagerSnapshot("big", sb.String()); err != nil {
		t.Fatal(err)
	}
	s.pagerMu.Lock()
	lines := append([]string(nil), s.pagerSnaps["big"].lines...)
	s.pagerMu.Unlock()
	last := lines[len(lines)-1]
	if last != pagerTruncationMarker {
		t.Fatalf("last line = %q, want truncation marker %q", last, pagerTruncationMarker)
	}
	assertPagerRetainedBytesWithinCap(t, lines[:len(lines)-1])
}

func assertPagerRetainedBytesWithinCap(t *testing.T, lines []string) {
	t.Helper()
	bodyBytes := 0
	for _, ln := range lines {
		bodyBytes += len(ln) + 1
	}
	if bodyBytes > maxPagerSnapshotBytes {
		t.Fatalf("retained pager bytes = %d > 2 MiB", bodyBytes)
	}
}

func assertPagerFIFOCapAndDelete(t *testing.T, env *chatTestEnv) {
	t.Helper()
	s := env.s
	// FIFO cap 32 and DeletePagerSnapshot.
	for i := 0; i < 40; i++ {
		_, _ = s.PutPagerSnapshot(fmt.Sprintf("fifo-%d", i), "x")
	}
	s.pagerMu.Lock()
	nSnaps := len(s.pagerSnaps)
	_, hasZero := s.pagerSnaps["fifo-0"]
	_, hasLast := s.pagerSnaps["fifo-39"]
	s.pagerMu.Unlock()
	if nSnaps != maxPagerCacheEntries {
		t.Fatalf("FIFO cap wrong: n=%d has0=%v hasLast=%v", nSnaps, hasZero, hasLast)
	}
	if hasZero || !hasLast {
		t.Fatalf("FIFO cap wrong: n=%d has0=%v hasLast=%v", nSnaps, hasZero, hasLast)
	}
	s.DeletePagerSnapshot("fifo-39")
	if rec := env.do("GET", "/chat/pager/fifo-39", nil, nil); rec.Code != 404 {
		t.Fatalf("deleted pager snapshot still served: %d", rec.Code)
	}
}

func TestChatFilePreviewContainmentAndWindow(t *testing.T) {
	f := newFilePreviewFixture(t)
	assertFilePreviewErrorCases(t, f, filePreviewErrorCases(f.secretPath))
	assertFilePreviewWindow(t, f)
	assertFilePreviewEmptyClamp(t, f)
	assertFilePreviewRuneTruncation(t, f)
}

type filePreviewFixture struct {
	env        *chatTestEnv
	root       string
	lines      []string
	secretPath string
}

func newFilePreviewFixture(t *testing.T) *filePreviewFixture {
	t.Helper()
	env := newChatTestEnv(t, nil)
	root := env.root
	mkdirAllOrFatal(t, filepath.Join(root, "sub dir"))
	lines := make([]string, 1000)
	for i := range lines {
		lines[i] = "line-" + strconv.Itoa(i+1)
	}
	writeFileOrFatal(t, filepath.Join(root, "sub dir", "code.GO"), []byte(strings.Join(lines, "\n")+"\n"))
	writeFileOrFatal(t, filepath.Join(root, "empty.txt"), nil)
	writeFileOrFatal(t, filepath.Join(root, "nul.bin"), []byte("abc\x00def"))
	writeFileOrFatal(t, filepath.Join(root, "badutf8.txt"), []byte("abc\xff\xfe\xfd"))
	// File straddling 512 KiB byte cap with a 4-byte rune at offset 524286.
	cutContent := strings.Repeat("a", maxFilePreviewBytes-2) + "\U0001F642" + strings.Repeat("b", 100)
	writeFileOrFatal(t, filepath.Join(root, "cap.md"), []byte(cutContent))
	outsideDir := t.TempDir()
	secretPath := filepath.Join(outsideDir, "secret.txt")
	_ = os.WriteFile(secretPath, []byte("secret"), 0o600)
	symlinkOrFatal(t, secretPath, filepath.Join(root, "escape.txt"))
	_ = os.Symlink(filepath.Join(root, "sub dir", "code.GO"), filepath.Join(root, "alias.go"))
	mkfifoOrFatal(t, filepath.Join(root, "pipe"))
	_ = os.Mkdir(filepath.Join(root, "adir"), 0o755)
	return &filePreviewFixture{env: env, root: root, lines: lines, secretPath: secretPath}
}

func mkdirAllOrFatal(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func writeFileOrFatal(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func symlinkOrFatal(t *testing.T, oldname, newname string) {
	t.Helper()
	if err := os.Symlink(oldname, newname); err != nil {
		t.Fatal(err)
	}
}

func mkfifoOrFatal(t *testing.T, path string) {
	t.Helper()
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f *filePreviewFixture) get(rawTarget string) *httptest.ResponseRecorder {
	return f.env.do("GET", rawTarget, nil, nil)
}

type filePreviewErrorCase struct {
	query string
	code  int
	errC  string
}

func filePreviewErrorCases(secretPath string) []filePreviewErrorCase {
	return []filePreviewErrorCase{
		{"", 400, "validation_error"},
		{"?path=a&path=b", 400, "validation_error"},
		{"?path=", 403, "path_outside_workspace"},
		{"?path=..%2Foutside", 403, "path_outside_workspace"},
		{"?path=" + url.QueryEscape(secretPath), 403, "path_outside_workspace"},
		{"?path=escape.txt", 403, "path_outside_workspace"},
		{"?path=.", 403, "path_outside_workspace"},
		{"?path=adir", 403, "path_outside_workspace"},
		{"?path=pipe", 403, "path_outside_workspace"},
		{"?path=missing-inside.txt", 404, "not_found"},
		{"?path=nul.bin", 415, "binary_file"},
		{"?path=badutf8.txt", 415, "binary_file"},
		{"?path=missing-inside.txt&line=0", 400, "invalid_cursor"},
		{"?path=empty.txt&line=abc", 400, "invalid_cursor"},
		{"?path=empty.txt&line=-5", 400, "invalid_cursor"},
		{"?path=empty.txt&s=other", 409, "stale_session"},
		{"?path=empty.txt&epoch=other", 409, "stale_session"},
	}
}

func assertFilePreviewErrorCases(t *testing.T, f *filePreviewFixture, cases []filePreviewErrorCase) {
	t.Helper()
	wantForbiddenUniform := ""
	for _, tc := range cases {
		rec := f.get("/chat/file-preview" + tc.query)
		assertRESTError(t, rec, tc.code, tc.errC)
		if tc.errC != "path_outside_workspace" {
			continue
		}
		if wantForbiddenUniform == "" {
			wantForbiddenUniform = rec.Body.String()
			assertErrMessage(t, rec, "File preview unavailable outside workspace")
			continue
		}
		if rec.Body.String() != wantForbiddenUniform {
			t.Fatalf("non-uniform 403 body: %s vs %s", rec.Body.String(), wantForbiddenUniform)
		}
	}
}

func assertFilePreviewWindow(t *testing.T, f *filePreviewFixture) {
	t.Helper()
	// Window math at line 500 of 1000 lines.
	rec := f.get("/chat/file-preview?path=" + url.QueryEscape("sub dir/code.GO") + "&line=500")
	if rec.Code != 200 {
		t.Fatalf("preview status %d: %s", rec.Code, rec.Body.String())
	}
	fp := decodeHTTPJSON[FilePreviewResult](t, rec.Body.Bytes())
	assertFilePreviewIdent(t, fp)
	assertFilePreviewSpan(t, fp, f.env.s.proj.CurrentEpoch())
	wantContent := strings.Join(f.lines[449:550], "\n")
	if fp.Content != wantContent {
		t.Fatal("FilePreviewResult content window wrong")
	}
	if strings.Contains(fp.Path, f.root) {
		t.Fatal("preview path leaked absolute host root")
	}
}

func assertFilePreviewIdent(t *testing.T, fp FilePreviewResult) {
	t.Helper()
	if fp.Path != "sub dir/code.GO" {
		t.Fatalf("FilePreviewResult metadata wrong: %+v", fp)
	}
	if fp.Name != "code.GO" {
		t.Fatalf("FilePreviewResult metadata wrong: %+v", fp)
	}
	if fp.Language != "go" {
		t.Fatalf("FilePreviewResult metadata wrong: %+v", fp)
	}
}

func assertFilePreviewSpan(t *testing.T, fp FilePreviewResult, epoch string) {
	t.Helper()
	if fp.RequestedLine != 500 {
		t.Fatalf("FilePreviewResult metadata wrong: %+v", fp)
	}
	if fp.Line != 500 {
		t.Fatalf("FilePreviewResult metadata wrong: %+v", fp)
	}
	if fp.StartLine != 450 {
		t.Fatalf("FilePreviewResult metadata wrong: %+v", fp)
	}
	if fp.EndLine != 550 {
		t.Fatalf("FilePreviewResult metadata wrong: %+v", fp)
	}
	if fp.TotalLines != 1000 {
		t.Fatalf("FilePreviewResult metadata wrong: %+v", fp)
	}
	if fp.Truncated {
		t.Fatalf("FilePreviewResult metadata wrong: %+v", fp)
	}
	if fp.Epoch != epoch {
		t.Fatalf("FilePreviewResult metadata wrong: %+v", fp)
	}
}

func assertFilePreviewEmptyClamp(t *testing.T, f *filePreviewFixture) {
	t.Helper()
	// Anchor clamp on line > totalLines.
	fp := decodeHTTPJSON[FilePreviewResult](t, f.get("/chat/file-preview?path=empty.txt&line=9999").Body.Bytes())
	if fp.TotalLines != 0 || fp.Line != 1 {
		t.Fatalf("empty file preview wrong: %+v", fp)
	}
	if fp.StartLine != 1 || fp.EndLine != 0 {
		t.Fatalf("empty file preview wrong: %+v", fp)
	}
	if fp.Content != "" || fp.RequestedLine != 9999 {
		t.Fatalf("empty file preview wrong: %+v", fp)
	}
}

func assertFilePreviewRuneTruncation(t *testing.T, f *filePreviewFixture) {
	t.Helper()
	// 512 KiB byte cap straddling rune drops partial rune and stays valid UTF-8.
	rec := f.get("/chat/file-preview?path=cap.md&line=1")
	if rec.Code != 200 {
		t.Fatalf("cap.md status %d body head %.80s", rec.Code, rec.Body.String())
	}
	fp := decodeHTTPJSON[FilePreviewResult](t, rec.Body.Bytes())
	if !fp.Truncated {
		t.Fatalf("truncated preview invalid UTF-8 or truncated flag: truncated=%v len=%d", fp.Truncated, len(fp.Content))
	}
	if !utf8.ValidString(fp.Content) || strings.ContainsRune(fp.Content, utf8.RuneError) {
		t.Fatalf("truncated preview invalid UTF-8 or truncated flag: truncated=%v len=%d", fp.Truncated, len(fp.Content))
	}
}
