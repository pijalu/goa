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

		items := make([]ChatItem, 250)
		for i := range items {
			items[i] = ChatItem{ID: strconv.Itoa(i + 1), Kind: "user", Markdown: "m" + strconv.Itoa(i+1)}
		}
		env.proj.ResetHistoryWithOutputs(items, "truncate", nil)

		var seen []string
		cursor := ""
		pages := 0
		for {
			body := map[string]any{}
			if cursor != "" {
				body["before_cursor"] = cursor
			}
			rec = env.postActionJSON("/chat/history?s=sess-1&epoch="+s.proj.CurrentEpoch(), body, "", nil)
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
			for i := len(page.Items) - 1; i >= 0; i-- {
				seen = append(seen, page.Items[i].ID)
			}
			pages++
			if !page.HasMore {
				if page.OldestCursor != "" {
					t.Fatal("oldest_cursor non-empty when HasMore false")
				}
				break
			}
			cursor = page.OldestCursor
			if pages > 10 {
				t.Fatal("too many pages")
			}
		}
		if len(seen) != 250 || pages != 3 || seen[0] != "250" || seen[len(seen)-1] != "1" {
			t.Fatalf("history paging got %d items in %d pages (first=%s last=%s)", len(seen), pages, seen[0], seen[len(seen)-1])
		}

		// Verify explicit limit=0 -> default 100 and chronological ascending order.
		rec = env.postActionJSON("/chat/history", map[string]any{"limit": 0}, "", nil)
		pg := decodeHTTPJSON[HistoryPageResult](t, rec.Body.Bytes())
		if len(pg.Items) != 100 || pg.Items[0].ID != "151" || pg.Items[99].ID != "250" {
			t.Fatalf("default limit slice wrong: len=%d first=%s last=%s", len(pg.Items), pg.Items[0].ID, pg.Items[99].ID)
		}
	})

	t.Run("GET /chat/items/{id}/output", func(t *testing.T) {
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
		var sb strings.Builder
		off := 0
		for i := 0; i < 500; i++ {
			rec = env.do("GET", "/chat/items/tool-1/output?limit=3&offset="+strconv.Itoa(off), nil, nil)
			if rec.Code != 200 {
				t.Fatalf("chunk status %d body %s", rec.Code, rec.Body.String())
			}
			ch := decodeHTTPJSON[ToolOutputChunk](t, rec.Body.Bytes())
			if ch.ItemID != "tool-1" || ch.Epoch != s.proj.CurrentEpoch() || ch.TotalBytes != len(full) {
				t.Fatalf("chunk metadata wrong: %+v", ch)
			}
			if !utf8.ValidString(ch.Text) {
				t.Fatalf("chunk text not valid UTF-8: %q", ch.Text)
			}
			sb.WriteString(ch.Text)
			if ch.EOF {
				break
			}
			if ch.NextOffset <= off {
				t.Fatalf("non-progressing next_offset: %d <= %d", ch.NextOffset, off)
			}
			off = ch.NextOffset
		}
		if sb.String() != full {
			t.Fatalf("reassembled text mismatch: got len %d want %d", sb.Len(), len(full))
		}
	})

	t.Run("POST /chat/complete gates, sem, error mapping, recover", func(t *testing.T) {
		rec := env.do("POST", "/chat/complete", []byte(`{}`), nil)
		assertRESTError(t, rec, 415, "unsupported_media_type")
		rec = env.postActionJSON("/chat/complete?s=nope", map[string]any{}, "", nil)
		assertRESTError(t, rec, 409, "stale_session")

		env.actions.complete = func(ctx context.Context, req CompletionRequest) (CompletionResponse, error) {
			if _, ok := ctx.Deadline(); !ok {
				t.Error("complete ctx missing 200ms deadline")
			}
			return CompletionResponse{Items: nil, Trigger: "slash", ReplaceFrom: 0, ReplaceTo: req.CursorUTF16}, nil
		}
		rec = env.postActionJSON("/chat/complete?s=sess-1", map[string]any{"text": "a😀b", "cursor_utf16": 3, "client_seq": 7, "generation": 3}, "", nil)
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

		// ActionError passthrough and unknown error / panic mapping.
		env.actions.complete = func(ctx context.Context, req CompletionRequest) (CompletionResponse, error) {
			return CompletionResponse{}, &ActionError{Code: "command_loop_busy", Status: 503, Message: "completion busy"}
		}
		rec = env.postActionJSON("/chat/complete", map[string]any{"text": "/", "cursor_utf16": 1}, "", nil)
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

		// completionSem cap 16 full -> 503 "completion busy".
		for i := 0; i < 16; i++ {
			s.completionSem <- struct{}{}
		}
		rec = env.postActionJSON("/chat/complete", map[string]any{"text": "/", "cursor_utf16": 1}, "", nil)
		assertRESTError(t, rec, 503, "command_loop_busy")
		assertErrMessage(t, rec, "completion busy")
		<-s.completionSem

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
		rec = httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		assertRESTError(t, rec, 429, "rate_limited")
		if rec.Header().Get("Retry-After") == "" {
			t.Fatal("complete 429 missing Retry-After")
		}
		eb := decodeHTTPJSON[map[string]jsonErrorBody](t, rec.Body.Bytes())
		if eb["error"].RetryAfterMS <= 0 {
			t.Fatal("complete 429 missing error.retry_after_ms")
		}
	})

	t.Run("POST /chat/session-preview gates and uniform 404", func(t *testing.T) {
		rec := env.do("POST", "/chat/session-preview", []byte(`{}`), nil)
		assertRESTError(t, rec, 415, "unsupported_media_type")
		rec = env.postActionJSON("/chat/session-preview", map[string]any{"name": "x", "limit": -1}, "", nil)
		assertRESTError(t, rec, 400, "validation_error")

		// nil Catalog -> uniform 404 session_not_found.
		rec = env.postActionJSON("/chat/session-preview", map[string]any{"name": "x"}, "", nil)
		assertRESTError(t, rec, 404, "session_not_found")
		nilCatBody := rec.Body.String()

		cat := &fakeCatalog{}
		s.opts.Catalog = cat
		cat.err = errors.New("corrupt file /Users/secret/.goa/sessions/bad.jsonl")
		rec1 := env.postActionJSON("/chat/session-preview", map[string]any{"name": "bad"}, "", nil)
		assertRESTError(t, rec1, 404, "session_not_found")
		if rec1.Body.String() != nilCatBody {
			t.Fatalf("session_not_found body not uniform: %s vs %s", rec1.Body.String(), nilCatBody)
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

		// Advance fake clock so the 5/5 IP bucket above does not trip semaphore test.
		env.clock.Advance(2 * time.Second)
		s.sessionPreviewSem <- struct{}{}
		s.sessionPreviewSem <- struct{}{}
		rec = env.postActionJSON("/chat/session-preview", map[string]any{"name": "target"}, "", nil)
		assertRESTError(t, rec, 429, "rate_limited")
		if rec.Header().Get("Retry-After") != "1" {
			t.Fatalf("sessionPreviewSem 429 Retry-After = %q, want 1", rec.Header().Get("Retry-After"))
		}
		<-s.sessionPreviewSem
		<-s.sessionPreviewSem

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
		rec = httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		assertRESTError(t, rec, 429, "rate_limited")
		s.opts.Catalog = nil
	})

	t.Run("GET /chat/pager/{id} and cache bounds", func(t *testing.T) {
		testPagerRoutes(t, env)
	})

	t.Run("GET /chat/metrics content type and 10/2 bucket", func(t *testing.T) {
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
	})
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
	if pg.TotalLines != 3 || pg.Offset != 1 || pg.Limit != 1 || pg.EOF || len(pg.Lines) != 1 || pg.Lines[0] != "b" {
		t.Fatalf("pager page wrong: %+v", pg)
	}

	rec = env.do("GET", "/chat/pager/req1?offset=99", nil, nil)
	pg = decodeHTTPJSON[PagerPageResult](t, rec.Body.Bytes())
	if pg.Lines == nil || len(pg.Lines) != 0 || !pg.EOF || pg.Offset != 3 {
		t.Fatalf("out-of-range pager offset wrong: %+v", pg)
	}
	if !strings.Contains(rec.Body.String(), `"lines":[]`) {
		t.Fatalf("pager lines serialized null: %s", rec.Body.String())
	}

	rec = env.do("GET", "/chat/pager/missing-id", nil, nil)
	assertRESTError(t, rec, 404, "not_found")

	// Lazy TTL expiry.
	env.clock.Advance(pagerSnapshotTTL + time.Second)
	rec = env.do("GET", "/chat/pager/req1", nil, nil)
	assertRESTError(t, rec, 404, "not_found")

	// 2 MiB line-boundary truncation with marker line.
	bigLine := strings.Repeat("z", 4096)
	var sb strings.Builder
	for i := 0; i < 600; i++ {
		sb.WriteString(bigLine)
		sb.WriteByte('\n')
	}
	_, err = s.PutPagerSnapshot("big", sb.String())
	if err != nil {
		t.Fatal(err)
	}
	s.pagerMu.Lock()
	bigEntry := s.pagerSnaps["big"]
	s.pagerMu.Unlock()
	last := bigEntry.lines[len(bigEntry.lines)-1]
	if last != pagerTruncationMarker {
		t.Fatalf("last line = %q, want truncation marker %q", last, pagerTruncationMarker)
	}
	bodyBytes := 0
	for _, ln := range bigEntry.lines[:len(bigEntry.lines)-1] {
		bodyBytes += len(ln) + 1
	}
	if bodyBytes > maxPagerSnapshotBytes {
		t.Fatalf("retained pager bytes = %d > 2 MiB", bodyBytes)
	}

	// FIFO cap 32 and DeletePagerSnapshot.
	for i := 0; i < 40; i++ {
		_, _ = s.PutPagerSnapshot(fmt.Sprintf("fifo-%d", i), "x")
	}
	s.pagerMu.Lock()
	nSnaps := len(s.pagerSnaps)
	_, hasZero := s.pagerSnaps["fifo-0"]
	_, hasLast := s.pagerSnaps["fifo-39"]
	s.pagerMu.Unlock()
	if nSnaps != maxPagerCacheEntries || hasZero || !hasLast {
		t.Fatalf("FIFO cap wrong: n=%d has0=%v hasLast=%v", nSnaps, hasZero, hasLast)
	}
	s.DeletePagerSnapshot("fifo-39")
	if rec := env.do("GET", "/chat/pager/fifo-39", nil, nil); rec.Code != 404 {
		t.Fatalf("deleted pager snapshot still served: %d", rec.Code)
	}
}

func TestChatFilePreviewContainmentAndWindow(t *testing.T) {
	env := newChatTestEnv(t, nil)
	root := env.root

	if err := os.MkdirAll(filepath.Join(root, "sub dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	lines := make([]string, 1000)
	for i := range lines {
		lines[i] = "line-" + strconv.Itoa(i+1)
	}
	if err := os.WriteFile(filepath.Join(root, "sub dir", "code.GO"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "empty.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "nul.bin"), []byte("abc\x00def"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "badutf8.txt"), []byte("abc\xff\xfe\xfd"), 0o600); err != nil {
		t.Fatal(err)
	}

	// File straddling 512 KiB byte cap with a 4-byte rune at offset 524286.
	cutContent := strings.Repeat("a", maxFilePreviewBytes-2) + "🙂" + strings.Repeat("b", 100)
	if err := os.WriteFile(filepath.Join(root, "cap.md"), []byte(cutContent), 0o600); err != nil {
		t.Fatal(err)
	}

	outsideDir := t.TempDir()
	secretPath := filepath.Join(outsideDir, "secret.txt")
	_ = os.WriteFile(secretPath, []byte("secret"), 0o600)
	linkInRoot := filepath.Join(root, "escape.txt")
	if err := os.Symlink(secretPath, linkInRoot); err != nil {
		t.Fatal(err)
	}
	linkInsideOK := filepath.Join(root, "alias.go")
	_ = os.Symlink(filepath.Join(root, "sub dir", "code.GO"), linkInsideOK)

	fifoPath := filepath.Join(root, "pipe")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatal(err)
	}
	subDirPath := filepath.Join(root, "adir")
	_ = os.Mkdir(subDirPath, 0o755)

	get := func(rawTarget string) *httptest.ResponseRecorder {
		return env.do("GET", rawTarget, nil, nil)
	}
	wantForbiddenUniform := ""

	type fpCase struct {
		query string
		code  int
		errC  string
	}
	cases := []fpCase{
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
	for _, tc := range cases {
		rec := get("/chat/file-preview" + tc.query)
		assertRESTError(t, rec, tc.code, tc.errC)
		if tc.errC == "path_outside_workspace" {
			if wantForbiddenUniform == "" {
				wantForbiddenUniform = rec.Body.String()
				assertErrMessage(t, rec, "File preview unavailable outside workspace")
			} else if rec.Body.String() != wantForbiddenUniform {
				t.Fatalf("non-uniform 403 body: %s vs %s", rec.Body.String(), wantForbiddenUniform)
			}
		}
	}

	// Window math at line 500 of 1000 lines.
	rec := get("/chat/file-preview?path=" + url.QueryEscape("sub dir/code.GO") + "&line=500")
	if rec.Code != 200 {
		t.Fatalf("preview status %d: %s", rec.Code, rec.Body.String())
	}
	fp := decodeHTTPJSON[FilePreviewResult](t, rec.Body.Bytes())
	if fp.Path != "sub dir/code.GO" || fp.Name != "code.GO" || fp.Language != "go" ||
		fp.RequestedLine != 500 || fp.Line != 500 || fp.StartLine != 450 || fp.EndLine != 550 ||
		fp.TotalLines != 1000 || fp.Truncated || fp.Epoch != env.s.proj.CurrentEpoch() {
		t.Fatalf("FilePreviewResult metadata wrong: %+v", fp)
	}
	wantContent := strings.Join(lines[449:550], "\n")
	if fp.Content != wantContent {
		t.Fatal("FilePreviewResult content window wrong")
	}
	if strings.Contains(fp.Path, root) {
		t.Fatal("preview path leaked absolute host root")
	}

	// Anchor clamp on line > totalLines.
	fp = decodeHTTPJSON[FilePreviewResult](t, get("/chat/file-preview?path=empty.txt&line=9999").Body.Bytes())
	if fp.TotalLines != 0 || fp.Line != 1 || fp.StartLine != 1 || fp.EndLine != 0 || fp.Content != "" || fp.RequestedLine != 9999 {
		t.Fatalf("empty file preview wrong: %+v", fp)
	}

	// 512 KiB byte cap straddling rune drops partial rune and stays valid UTF-8.
	rec = get("/chat/file-preview?path=cap.md&line=1")
	if rec.Code != 200 {
		t.Fatalf("cap.md status %d body head %.80s", rec.Code, rec.Body.String())
	}
	fp = decodeHTTPJSON[FilePreviewResult](t, rec.Body.Bytes())
	if !fp.Truncated || !utf8.ValidString(fp.Content) || strings.ContainsRune(fp.Content, utf8.RuneError) {
		t.Fatalf("truncated preview invalid UTF-8 or truncated flag: truncated=%v len=%d", fp.Truncated, len(fp.Content))
	}
}
