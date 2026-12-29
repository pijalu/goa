package chat

import (
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type uploadErrorSpec struct {
	status int
	code   string
	msg    string
}

type uploadPartHandle struct {
	part      multipartPartReader
	filename  string
	closePart func() error
}

type multipartPartReader interface {
	io.Reader
	FormName() string
	FileName() string
}

func isMaxBytesErr(err error) bool {
	var maxErr *http.MaxBytesError
	return errors.As(err, &maxErr)
}

func nextUploadPartErr(err error) uploadErrorSpec {
	if isMaxBytesErr(err) {
		return uploadErrorSpec{http.StatusRequestEntityTooLarge, "attachment_too_large", DefaultErrorMessage("attachment_too_large")}
	}
	return uploadErrorSpec{http.StatusBadRequest, "invalid_attachment", "malformed multipart body"}
}

// findUploadFilePart streams parts until the first FormName()=="file" part,
// discarding earlier fields under the MaxBytesReader cap (no temp files).
func findUploadFilePart(mr *multipart.Reader) (uploadPartHandle, *uploadErrorSpec) {
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			return uploadPartHandle{}, &uploadErrorSpec{http.StatusBadRequest, "invalid_attachment", "missing file part"}
		}
		if err != nil {
			spec := nextUploadPartErr(err)
			return uploadPartHandle{}, &spec
		}
		if p.FormName() == "file" {
			return uploadPartHandle{part: p, filename: p.FileName(), closePart: p.Close}, nil
		}
		_, copyErr := io.Copy(io.Discard, p)
		_ = p.Close()
		if copyErr != nil {
			spec := nextUploadPartErr(copyErr)
			return uploadPartHandle{}, &spec
		}
	}
}

func (s *Server) handleUploadAttachment(w http.ResponseWriter, r *http.Request) {
	c, aerr := s.connFromToken(r)
	if aerr != nil {
		writeJSONError(w, aerr.HTTPStatus(), aerr.Code, aerr.Message)
		return
	}
	if c.modeName() != "driver" || c.effectiveReadOnly() {
		writeJSONError(w, http.StatusForbidden, "read_only", DefaultErrorMessage("read_only"))
		return
	}
	sid := r.URL.Query().Get("s")
	if sid == "" || sid != s.liveSessionID() {
		writeJSONError(w, http.StatusConflict, "stale_session", DefaultErrorMessage("stale_session"))
		return
	}
	if !s.rateLimitUpload(w, c.clientID) {
		return
	}
	if !validMultipartContentType(r) {
		s.metrics.IncAttachment("rejected")
		writeJSONError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "expected multipart/form-data with boundary")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, MaxUploadBytes)
	mr, err := r.MultipartReader()
	if err != nil {
		spec := nextUploadPartErr(err)
		s.metrics.IncAttachment("rejected")
		writeJSONError(w, spec.status, spec.code, spec.msg)
		return
	}
	up, fail := findUploadFilePart(mr)
	if fail != nil {
		s.metrics.IncAttachment("rejected")
		writeJSONError(w, fail.status, fail.code, fail.msg)
		return
	}
	s.storeUploadedPart(w, up)
}

func (s *Server) rateLimitUpload(w http.ResponseWriter, clientID string) bool {
	s.ipRateMu.Lock()
	now := s.clock.Now()
	key := "cid:" + clientID
	tb := s.uploadRates[key]
	if tb == nil {
		tb = &tokenBucket{tokens: 5, last: now}
		s.uploadRates[key] = tb
	}
	retryMS, ok := takeTokenBucket(tb, 5, 0.5, now)
	s.ipRateMu.Unlock()
	if !ok {
		writeJSONError(w, http.StatusTooManyRequests, "rate_limited", DefaultErrorMessage("rate_limited"), retryMS)
		return false
	}
	return true
}

func validMultipartContentType(r *http.Request) bool {
	mt, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && strings.EqualFold(mt, "multipart/form-data") && params["boundary"] != ""
}

func (s *Server) storeUploadedPart(w http.ResponseWriter, up uploadPartHandle) {
	if s.opts.ImageStore == nil {
		_ = up.closePart()
		s.metrics.IncAttachment("rejected")
		writeJSONError(w, http.StatusInternalServerError, "internal_error", "could not store attachment")
		return
	}
	path, size, err := s.opts.ImageStore.Store(up.part)
	_ = up.closePart()
	if err != nil {
		spec := classifyStoreError(err)
		if spec.status >= 500 && s.logger != nil {
			s.logger.Printf("chat attachment store error: %v", err)
		}
		s.metrics.IncAttachment("rejected")
		writeJSONError(w, spec.status, spec.code, spec.msg)
		return
	}
	resolved, err := filepath.EvalSymlinks(path)
	fi, statErr := os.Stat(resolved)
	ext := strings.ToLower(filepath.Ext(resolved))
	if err != nil || statErr != nil || !fi.Mode().IsRegular() || fi.Size() != size ||
		filepath.Dir(resolved) != s.imageStoreDir || mimeForExt(ext) == "" {
		s.metrics.IncAttachment("rejected")
		writeJSONError(w, http.StatusInternalServerError, "internal_error", "could not store attachment")
		return
	}
	e := s.insertUploadedEntry(filepath.Clean(resolved), ext, size, up.filename)
	s.metrics.IncAttachment("ok")
	writeJSON(w, http.StatusOK, refFromEntry(e))
}

func classifyStoreError(err error) uploadErrorSpec {
	switch {
	case errors.Is(err, ErrNotImage):
		return uploadErrorSpec{http.StatusUnsupportedMediaType, "unsupported_media_type", "unsupported image format (allowed: PNG, JPEG, GIF, WebP)"}
	case errors.Is(err, ErrImageTooLarge) || isMaxBytesErr(err):
		return uploadErrorSpec{http.StatusRequestEntityTooLarge, "attachment_too_large", "image exceeds 16 MiB limit"}
	default:
		return uploadErrorSpec{http.StatusInternalServerError, "internal_error", "could not store attachment"}
	}
}

func (s *Server) insertUploadedEntry(pathKey, ext string, size int64, filename string) attachmentEntry {
	s.attMu.Lock()
	defer s.attMu.Unlock()
	id := newHexRandom(16)
	for {
		if _, exists := s.attachments[id]; !exists {
			break
		}
		id = newHexRandom(16)
	}
	now := s.clock.Now()
	e := attachmentEntry{
		ID:         id,
		Path:       pathKey,
		Ext:        ext,
		MIME:       mimeForExt(ext),
		Name:       sanitizeImageName(filename, ext),
		SizeBytes:  size,
		SessionID:  s.liveSessionID(),
		CreatedAt:  now,
		Referenced: false,
	}
	s.attachments[id] = e
	s.pathToRef[pathKey] = id
	s.evictUnreferencedLocked(now)
	return e
}

func (s *Server) handleGetAttachment(w http.ResponseWriter, r *http.Request) {
	if !s.rateLimitREST(w, "attachment_read", r, 120, 60) {
		return
	}
	parts := strings.Split(r.URL.Path, "/")
	id := ""
	if len(parts) > 3 {
		id = parts[3]
	}
	var e attachmentEntry
	ok := attachmentIDRe.MatchString(id)
	if ok {
		s.attMu.Lock()
		e, ok = s.attachments[id]
		s.attMu.Unlock()
	}
	f, good := openRegisteredAttachment(e, ok)
	if !good {
		writeJSONError(w, http.StatusNotFound, "attachment_not_found", "attachment not found")
		return
	}
	defer f.Close()

	h := w.Header()
	h.Set("Content-Type", mimeForExt(e.Ext))
	h.Set("Content-Length", strconv.FormatInt(e.SizeBytes, 10))
	h.Set("Content-Disposition", "inline; filename=\"image"+e.Ext+"\"")
	h.Set("Cache-Control", "private, max-age=3600")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, io.LimitReader(f, e.SizeBytes))
}

func openRegisteredAttachment(e attachmentEntry, ok bool) (*os.File, bool) {
	if !ok || mimeForExt(e.Ext) == "" {
		return nil, false
	}
	f, err := os.Open(e.Path)
	if err != nil {
		return nil, false
	}
	fi, serr := f.Stat()
	if serr != nil || !fi.Mode().IsRegular() || fi.Size() != e.SizeBytes {
		_ = f.Close()
		return nil, false
	}
	return f, true
}
