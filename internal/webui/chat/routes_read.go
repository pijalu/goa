package chat

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxFilePreviewBytes      = 512 << 10
	filePreviewContextLines  = 50
	sessionPreviewDefaultLim = 50
)

var languageRe = regexp.MustCompile(`^[a-z0-9_+-]{1,20}$`)

func (s *Server) handleComplete(w http.ResponseWriter, r *http.Request) {
	if !requireJSONContentType(w, r) {
		return
	}
	if sid := r.URL.Query().Get("s"); sid != "" && sid != s.liveSessionID() {
		writeJSONError(w, http.StatusConflict, "stale_session", DefaultErrorMessage("stale_session"))
		return
	}
	if !s.rateLimitREST(w, "complete", r, 30, 15) {
		return
	}
	select {
	case s.completionSem <- struct{}{}:
		defer func() { <-s.completionSem }()
	default:
		writeJSONError(w, http.StatusServiceUnavailable, "command_loop_busy", "completion busy")
		return
	}
	var req CompletionRequest
	if !decodeJSONBody(w, r, &req, MaxChatActionBytes) {
		return
	}
	if len(req.Text) > MaxPromptTextBytes {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "text_too_large", DefaultErrorMessage("text_too_large"))
		return
	}
	if strings.IndexByte(req.Text, 0) >= 0 {
		writeJSONError(w, http.StatusBadRequest, "validation_error", "text contains NUL")
		return
	}
	if _, err := UTF16CursorToByteOffset(req.Text, req.CursorUTF16); err != nil {
		var ae *ActionError
		if errors.As(err, &ae) {
			writeJSONError(w, http.StatusBadRequest, "invalid_cursor", ae.Message)
		} else {
			writeJSONError(w, http.StatusBadRequest, "invalid_cursor", DefaultErrorMessage("invalid_cursor"))
		}
		return
	}
	s.runCompleteWithBudget(w, r, req)
}

func (s *Server) callCompleteRecover(ctx context.Context, req CompletionRequest) (res CompletionResponse, err error) {
	defer func() {
		if r := recover(); r != nil {
			s.logPanic("complete", r)
			err = errors.New("completion panic")
		}
	}()
	return s.opts.Actions.Complete(ctx, req)
}

func (s *Server) runCompleteWithBudget(w http.ResponseWriter, r *http.Request, req CompletionRequest) {
	ctx, cancel := context.WithTimeout(r.Context(), 200*time.Millisecond)
	defer cancel()
	res, err := s.callCompleteRecover(ctx, req)
	if err != nil {
		var ae *ActionError
		switch {
		case errors.As(err, &ae) && ae != nil:
			writeJSONError(w, ae.HTTPStatus(), ae.Code, ae.Message, ae.RetryAfterMS)
		case errors.Is(err, context.DeadlineExceeded):
			writeJSONError(w, http.StatusServiceUnavailable, "command_loop_busy", DefaultErrorMessage("command_loop_busy"))
		default:
			writeJSONError(w, http.StatusInternalServerError, "internal_error", "completion unavailable")
		}
		return
	}
	if res.Items == nil {
		res.Items = []CompletionItem{}
	}
	res.Generation = req.Generation
	res.ClientSeq = req.ClientSeq
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	if !requireJSONContentType(w, r) {
		return
	}
	if !s.checkLiveSessionEpochQuery(w, r) {
		return
	}
	if !s.rateLimitREST(w, "history", r, 30, 15) {
		return
	}
	var req HistoryPageRequest
	if !decodeJSONBody(w, r, &req, MaxChatActionBytes) {
		return
	}
	if req.Limit < 0 {
		writeJSONError(w, http.StatusBadRequest, "validation_error", "limit must be non-negative")
		return
	}
	if req.Limit == 0 {
		req.Limit = historyPageDefaultLimit
	}
	if req.Limit > historyPageMaxLimit {
		req.Limit = historyPageMaxLimit
	}
	res, err := s.opts.Projector.PageHistory(r.Context(), req)
	if err != nil {
		writeRouteError(w, err, DefaultErrorMessage("internal_error"))
		return
	}
	if res.Items == nil {
		res.Items = []ChatItem{}
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleItemOutput(w http.ResponseWriter, r *http.Request) {
	if !s.checkLiveSessionEpochQuery(w, r) {
		return
	}
	if !s.rateLimitREST(w, "item_output", r, 60, 30) {
		return
	}
	offset, ok := queryIntParam(r, "offset", 0)
	if !ok || offset < 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid_cursor", "invalid offset")
		return
	}
	limit, ok := queryIntParam(r, "limit", toolOutputChunkBytes)
	if !ok || limit < 1 {
		writeJSONError(w, http.StatusBadRequest, "invalid_cursor", "invalid limit")
		return
	}
	if limit > maxToolOutputChunkBytes {
		limit = maxToolOutputChunkBytes
	}
	parts := strings.Split(r.URL.Path, "/")
	itemID := parts[3]
	ch, err := s.proj.ToolOutputChunk(itemID, offset, limit)
	if err != nil {
		writeRouteError(w, err, DefaultErrorMessage("internal_error"))
		return
	}
	writeJSON(w, http.StatusOK, ch)
}

func queryIntParam(r *http.Request, key string, def int) (int, bool) {
	raw := r.URL.Query().Get(key)
	if raw == "" {
		return def, true
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return 0, false
	}
	return v, true
}

func relEscapesRoot(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel)
}

func resolveWorkspaceFile(workdir, evalRoot, rawPath string) (string, string, string) {
	if rawPath == "" || len(rawPath) > 4096 || strings.IndexByte(rawPath, 0) >= 0 {
		return "", "", "outside"
	}
	cleaned := filepath.Clean(rawPath)
	if !filepath.IsAbs(rawPath) {
		cleaned = filepath.Clean(filepath.Join(workdir, rawPath))
	}
	rel, err := filepath.Rel(workdir, cleaned)
	if err != nil || relEscapesRoot(rel) {
		return "", "", "outside"
	}
	if rel == "." {
		return "", "", "not_regular"
	}
	relEval, err := filepath.Rel(evalRoot, cleaned)
	if err != nil || relEscapesRoot(relEval) {
		return "", "", "outside"
	}
	if relEval == "." {
		return "", "", "not_regular"
	}
	return resolveAndVerifyContained(evalRoot, cleaned)
}

func resolveAndVerifyContained(evalRoot, cleaned string) (string, string, string) {
	resolved, err := filepath.EvalSymlinks(cleaned)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "", "missing"
		}
		return "", "", "outside"
	}
	relReal, err := filepath.Rel(evalRoot, resolved)
	if err != nil || relReal == "." || relEscapesRoot(relReal) {
		return "", "", "outside"
	}
	fi, err := os.Stat(resolved)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "", "missing"
		}
		return "", "", "outside"
	}
	if !fi.Mode().IsRegular() {
		return "", "", "not_regular"
	}
	return resolved, filepath.ToSlash(relReal), "ok"
}

func writePreviewContainmentError(w http.ResponseWriter, outcome string) {
	switch outcome {
	case "missing":
		writeJSONError(w, http.StatusNotFound, "not_found", "file not found")
	default:
		writeJSONError(w, http.StatusForbidden, "path_outside_workspace", "File preview unavailable outside workspace")
	}
}

func trimIncompleteUTF8Tail(buf []byte, truncated bool) ([]byte, bool) {
	if !truncated {
		return buf, utf8.Valid(buf)
	}
	if len(buf) == 0 {
		return buf, true
	}
	last := len(buf) - 1
	for last > 0 && !utf8.RuneStart(buf[last]) {
		last--
	}
	r, w := utf8.DecodeRune(buf[last:])
	if r == utf8.RuneError && w == 1 {
		buf = buf[:last]
	}
	return buf, utf8.Valid(buf)
}

func filePreviewWindow(text string, requestedLine int) (anchor, startLine, endLine, totalLines int, content string) {
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	totalLines = len(lines)
	lineMax := totalLines
	if lineMax < 1 {
		lineMax = 1
	}
	anchor = requestedLine
	if anchor > lineMax {
		anchor = lineMax
	}
	startLine, endLine = 1, 0
	if totalLines > 0 {
		startLine = max(1, anchor-filePreviewContextLines)
		endLine = min(totalLines, anchor+filePreviewContextLines)
		return anchor, startLine, endLine, totalLines, strings.Join(lines[startLine-1:endLine], "\n")
	}
	return anchor, startLine, endLine, totalLines, ""
}

func (s *Server) handleFilePreview(w http.ResponseWriter, r *http.Request) {
	if !s.checkLiveSessionEpochQuery(w, r) || !s.rateLimitREST(w, "file_preview", r, 30, 10) {
		return
	}
	pathVals, present := r.URL.Query()["path"]
	if !present || len(pathVals) != 1 {
		msg := "path must be specified once"
		if !present {
			msg = "path query parameter is required"
		}
		writeJSONError(w, http.StatusBadRequest, "validation_error", msg)
		return
	}
	line, ok := queryIntParam(r, "line", 1)
	if !ok || line < 1 {
		writeJSONError(w, http.StatusBadRequest, "invalid_cursor", "invalid line")
		return
	}
	line = min(line, 1<<30)
	resolved, relSlash, outcome := resolveWorkspaceFile(s.projectRoot, s.projectRoot, pathVals[0])
	if outcome != "ok" {
		writePreviewContainmentError(w, outcome)
		return
	}
	s.serveFilePreviewWindow(w, resolved, relSlash, line)
}

func (s *Server) serveFilePreviewWindow(w http.ResponseWriter, resolved, relSlash string, line int) {
	f, err := os.Open(resolved)
	if err != nil {
		if os.IsNotExist(err) {
			writePreviewContainmentError(w, "missing")
		} else {
			writePreviewContainmentError(w, "outside")
		}
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		writePreviewContainmentError(w, "not_regular")
		return
	}
	buf, err := io.ReadAll(io.LimitReader(f, maxFilePreviewBytes+1))
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal_error", DefaultErrorMessage("internal_error"))
		return
	}
	truncated := len(buf) > maxFilePreviewBytes
	if truncated {
		buf = buf[:maxFilePreviewBytes]
	}
	if bytes.IndexByte(buf, 0) >= 0 {
		writeJSONError(w, http.StatusUnsupportedMediaType, "binary_file", "binary files cannot be previewed")
		return
	}
	buf, ok := trimIncompleteUTF8Tail(buf, truncated)
	if !ok {
		writeJSONError(w, http.StatusUnsupportedMediaType, "binary_file", "binary files cannot be previewed")
		return
	}
	anchor, startLine, endLine, totalLines, content := filePreviewWindow(string(buf), line)
	lang := strings.ToLower(strings.TrimPrefix(filepath.Ext(relSlash), "."))
	if !languageRe.MatchString(lang) {
		lang = ""
	}
	writeJSON(w, http.StatusOK, FilePreviewResult{
		Path:          relSlash,
		Name:          filepath.Base(resolved),
		Language:      lang,
		RequestedLine: line,
		Line:          anchor,
		StartLine:     startLine,
		EndLine:       endLine,
		TotalLines:    totalLines,
		Content:       content,
		Truncated:     truncated,
		Epoch:         s.proj.CurrentEpoch(),
	})
}

func (s *Server) handlePager(w http.ResponseWriter, r *http.Request) {
	if !s.rateLimitREST(w, "pager", r, 60, 30) {
		return
	}
	offset, ok := queryIntParam(r, "offset", 0)
	if !ok || offset < 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid_cursor", "invalid offset")
		return
	}
	limit, ok := queryIntParam(r, "limit", 200)
	if !ok || limit < 1 {
		writeJSONError(w, http.StatusBadRequest, "invalid_cursor", "invalid limit")
		return
	}
	limit = min(limit, 1000)
	parts := strings.Split(r.URL.Path, "/")
	id := parts[3]
	e, ok := s.getPagerSnapshot(id)
	if !ok {
		writeJSONError(w, http.StatusNotFound, "not_found", "pager snapshot not found")
		return
	}
	n := len(e.lines)
	clamped := min(offset, n)
	end := clamped + limit
	if end < clamped || end > n {
		end = n
	}
	out := make([]string, end-clamped)
	copy(out, e.lines[clamped:end])
	writeJSON(w, http.StatusOK, PagerPageResult{
		ID:          id,
		Offset:      clamped,
		Limit:       limit,
		TotalLines:  n,
		Lines:       nonNilSlice(out),
		EOF:         end >= n,
		ExpiresAtMS: e.expiresAt.UnixMilli(),
	})
}

func (s *Server) handleSessionPreview(w http.ResponseWriter, r *http.Request) {
	if !requireJSONContentType(w, r) {
		return
	}
	if !s.rateLimitREST(w, "session_preview", r, 5, 5) {
		return
	}
	select {
	case s.sessionPreviewSem <- struct{}{}:
		defer func() { <-s.sessionPreviewSem }()
	default:
		writeJSONError(w, http.StatusTooManyRequests, "rate_limited", DefaultErrorMessage("rate_limited"), 1000)
		return
	}
	var req SessionPreviewRequest
	if !decodeJSONBody(w, r, &req, MaxChatActionBytes) {
		return
	}
	if req.Limit < 0 {
		writeJSONError(w, http.StatusBadRequest, "validation_error", "limit must be non-negative")
		return
	}
	if req.Limit == 0 {
		req.Limit = sessionPreviewDefaultLim
	}
	req.Limit = min(req.Limit, 200)
	s.runSessionPreview(w, r, req)
}

func (s *Server) callPreviewSessionRecover(ctx context.Context, name string, limit int) (res SessionPreviewResult, err error) {
	defer func() {
		if r := recover(); r != nil {
			s.logPanic("session-preview", r)
			err = errors.New("session preview panic")
		}
	}()
	if s.opts.Catalog == nil {
		return SessionPreviewResult{}, NewActionError("session_not_found", "")
	}
	return s.opts.Catalog.PreviewSession(ctx, name, limit)
}

func (s *Server) runSessionPreview(w http.ResponseWriter, r *http.Request, req SessionPreviewRequest) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	res, err := s.callPreviewSessionRecover(ctx, req.Name, req.Limit)
	if err != nil {
		var ae *ActionError
		if errors.As(err, &ae) && ae != nil && ae.Code != "session_not_found" {
			writeJSONError(w, ae.HTTPStatus(), ae.Code, ae.Message, ae.RetryAfterMS)
			return
		}
		writeJSONError(w, http.StatusNotFound, "session_not_found", DefaultErrorMessage("session_not_found"))
		return
	}
	if res.Items == nil {
		res.Items = []ChatItem{}
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	if !s.rateLimitREST(w, "metrics", r, 10, 2) {
		return
	}
	s.metrics.ServeHTTP(w, r)
}
