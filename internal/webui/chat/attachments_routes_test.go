package chat

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

var (
	pngHeader  = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 13, 'I', 'H', 'D', 'R'}
	jpgHeader  = []byte{0xff, 0xd8, 0xff, 0xe0, 0, 0x10, 'J', 'F', 'I', 'F'}
	gif87      = []byte("GIF87a123456")
	gif89      = []byte("GIF89a123456")
	webpHeader = []byte{'R', 'I', 'F', 'F', 0, 0, 0, 0, 'W', 'E', 'B', 'P', 'V', 'P', '8', ' '}
	webpNoRIFF = []byte{0, 0, 0, 0, 0, 0, 0, 0, 'W', 'E', 'B', 'P'}
)

func TestChatAttachmentHelpersAndSniff(t *testing.T) {
	cases := []struct {
		name string
		head []byte
		want string
	}{
		{"png", pngHeader, ".png"},
		{"jpg", jpgHeader, ".jpg"},
		{"gif87", gif87, ".gif"},
		{"gif89", gif89, ".gif"},
		{"webp", webpHeader, ".webp"},
		{"webp no riff", webpNoRIFF, ".webp"},
		{"short jpg 2 bytes", []byte{0xff, 0xd8}, ""},
		{"webp truncated 11 bytes", webpHeader[:11], ""},
		{"svg", []byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg">`), ""},
		{"html", []byte("<html><script>alert(1)</script></html>"), ""},
		{"empty", nil, ""},
	}
	for _, tc := range cases {
		if got := sniffImageExtLocal(tc.head); got != tc.want {
			t.Errorf("%s: sniffImageExtLocal = %q, want %q", tc.name, got, tc.want)
		}
		if got := SniffImageExt(tc.head); got != tc.want {
			t.Errorf("%s: exported SniffImageExt = %q, want %q", tc.name, got, tc.want)
		}
	}

	mimes := map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp"}
	for ext, want := range mimes {
		if got := mimeForExt(ext); got != want {
			t.Errorf("mimeForExt(%q) = %q", ext, got)
		}
	}
	if mimeForExt(".svg") != "" || mimeForExt(".exe") != "" || mimeForExt("") != "" {
		t.Fatal("unsafe mimeForExt accepted non-allowlisted extension")
	}

	nameCases := []struct{ in, ext, want string }{
		{"../../etc/passwd", ".png", "passwd"},
		{"  ..my photo.PNG.  ", ".png", "my photo.PNG"},
		{"a\x00b\x1bc.png", ".png", "abc.png"},
		{"...", ".png", "image.png"},
		{"", ".webp", "image.webp"},
		{strings.Repeat("🙂", 150), ".gif", strings.Repeat("🙂", 120)},
	}
	for _, tc := range nameCases {
		if got := sanitizeImageName(tc.in, tc.ext); got != tc.want {
			t.Errorf("sanitizeImageName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func buildMultipartBody(t *testing.T, parts [][3]string) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for _, p := range parts {
		// p = {formName, filename, content}
		if p[1] == "" {
			if err := mw.WriteField(p[0], p[2]); err != nil {
				t.Fatal(err)
			}
			continue
		}
		h := textproto.MIMEHeader{}
		h.Set("Content-Disposition", `form-data; name="`+p[0]+`"; filename="`+p[1]+`"`)
		h.Set("Content-Type", "application/octet-stream") // lying MIME type must not bypass sniff
		pw, err := mw.CreatePart(h)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(pw, p[2])
	}
	_ = mw.Close()
	return &buf, mw.FormDataContentType()
}

func doUpload(env *chatTestEnv, target, token string, body []byte, contentType string) *httptest.ResponseRecorder {
	hdr := map[string]string{}
	if token != "" {
		hdr["X-Goa-Client-Token"] = token
	}
	if contentType != "" {
		hdr["Content-Type"] = contentType
	}
	return env.do("POST", target, body, hdr)
}

func metricCounterVal(out, series string) int {
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, series+" ") {
			v := strings.TrimSpace(strings.TrimPrefix(line, series+" "))
			n, _ := strconv.Atoi(v)
			return n
		}
	}
	return 0
}

func TestChatAttachmentUploadAndRead(t *testing.T) {
	env := newChatTestEnv(t, nil)
	s := env.s
	ts := startChatHTTPServer(t, env.s)
	_, ack := handshakeWS(t, ts, "s=sess-1", HelloData{ClientID: testClientID(10)})

	pngPayload := string(append(append([]byte(nil), pngHeader...), bytes.Repeat([]byte{0xAB}, 200)...))

	t.Run("auth, role, session gates do not touch attachments_total", func(t *testing.T) {
		body, ct := buildMultipartBody(t, [][3]string{{"file", "a.png", pngPayload}})
		rec := doUpload(env, "/chat/attachments?s=sess-1", "", body.Bytes(), ct)
		assertRESTError(t, rec, 401, "client_token_required")
		if !strings.Contains(rec.Body.String(), `"error"`) || strings.Contains(rec.Body.String(), `"ok"`) {
			t.Fatal("upload auth error must be REST writeJSONError body")
		}
		rec = doUpload(env, "/chat/attachments?s=sess-1", strings.Repeat("b", 64), body.Bytes(), ct)
		assertRESTError(t, rec, 401, "client_token_invalid")

		rec = doUpload(env, "/chat/attachments", ack.ClientToken, body.Bytes(), ct)
		assertRESTError(t, rec, 409, "stale_session")
		rec = doUpload(env, "/chat/attachments?s=stale", ack.ClientToken, body.Bytes(), ct)
		assertRESTError(t, rec, 409, "stale_session")

		if metricCounterVal(env.s.metrics.String(), `goa_webui_chat_attachments_total{result="rejected"}`) != 0 ||
			metricCounterVal(env.s.metrics.String(), `goa_webui_chat_attachments_total{result="ok"}`) != 0 {
			t.Fatal("auth/session rejects touched attachments_total")
		}
	})

	t.Run("viewer token gets 403 read_only REST", func(t *testing.T) {
		env.hub.mu.Lock()
		env.hub.mode = "viewer"
		env.hub.mu.Unlock()
		_, vAck := handshakeWS(t, ts, "s=sess-1", HelloData{ClientID: testClientID(12)})
		env.hub.mu.Lock()
		env.hub.mode = "driver"
		env.hub.mu.Unlock()

		body, ct := buildMultipartBody(t, [][3]string{{"file", "a.png", pngPayload}})
		rec := doUpload(env, "/chat/attachments?s=sess-1", vAck.ClientToken, body.Bytes(), ct)
		assertRESTError(t, rec, 403, "read_only")
		if metricCounterVal(env.s.metrics.String(), `goa_webui_chat_attachments_total{result="rejected"}`) != 0 {
			t.Fatal("read_only reject incremented attachments_total")
		}
	})

	t.Run("payload validation errors increment rejected", func(t *testing.T) {
		before := metricCounterVal(env.s.metrics.String(), `goa_webui_chat_attachments_total{result="rejected"}`)

		// Non-multipart Content-Type -> 415.
		rec := doUpload(env, "/chat/attachments?s=sess-1", ack.ClientToken, []byte("raw"), "application/octet-stream")
		assertRESTError(t, rec, 415, "unsupported_media_type")

		// Missing file part -> 400 invalid_attachment.
		body, ct := buildMultipartBody(t, [][3]string{{"meta", "", "hello"}})
		rec = doUpload(env, "/chat/attachments?s=sess-1", ack.ClientToken, body.Bytes(), ct)
		assertRESTError(t, rec, 400, "invalid_attachment")
		assertErrMessage(t, rec, "missing file part")

		// SVG content with image/png filename -> 415 and ZERO files created.
		svg := `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`
		body, ct = buildMultipartBody(t, [][3]string{{"file", "evil.png", svg}})
		rec = doUpload(env, "/chat/attachments?s=sess-1", ack.ClientToken, body.Bytes(), ct)
		assertRESTError(t, rec, 415, "unsupported_media_type")
		assertErrMessage(t, rec, "unsupported image format (allowed: PNG, JPEG, GIF, WebP)")
		if n := len(env.imgStore.listFiles(t)); n != 0 {
			t.Fatalf("sniff-before-create failed: %d files on disk after bad magic uploads", n)
		}

		// Malformed multipart body (truncated after boundary headers) -> 400 or 413 with rejected.
		rec = doUpload(env, "/chat/attachments?s=sess-1", ack.ClientToken, []byte("--bad\r\nContent-Disposition: form-data; name=\"file\""), ct)
		assertRESTError(t, rec, 400, "invalid_attachment")

		after := metricCounterVal(env.s.metrics.String(), `goa_webui_chat_attachments_total{result="rejected"}`)
		if after-before != 4 {
			t.Fatalf("rejected metric delta = %d, want 4", after-before)
		}
	})

	t.Run("whole body MaxBytesError maps to 413 attachment_too_large never payload_too_large", func(t *testing.T) {
		env.clock.Advance(10 * time.Second)
		oversize := make([]byte, MaxUploadBytes+1024)
		oversize[0] = 0x89
		body, ct := buildMultipartBody(t, [][3]string{{"file", "huge.png", string(oversize)}})
		rec := doUpload(env, "/chat/attachments?s=sess-1", ack.ClientToken, body.Bytes(), ct)
		assertRESTError(t, rec, 413, "attachment_too_large")
		if metricCounterVal(env.s.metrics.String(), `goa_webui_chat_attachments_total{result="rejected"}`) != 5 {
			t.Fatalf("rejected total after oversize = %d, want 5", metricCounterVal(env.s.metrics.String(), `goa_webui_chat_attachments_total{result="rejected"}`))
		}
	})

	t.Run("valid upload serves fixed headers and opaque URL", func(t *testing.T) {
		env.clock.Advance(10 * time.Second)
		body, ct := buildMultipartBody(t, [][3]string{
			{"note", "", "skip me first"},
			{"file", "../..my pic.PNG.", pngPayload},
			{"file", "second.png", "GIF89a-should-not-be-taken"},
		})
		rec := doUpload(env, "/chat/attachments?s=sess-1", ack.ClientToken, body.Bytes(), ct)
		if rec.Code != 200 {
			t.Fatalf("upload status %d body %s", rec.Code, rec.Body.String())
		}
		if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("upload headers missing no-store/nosniff: %v", rec.Header())
		}
		ref := decodeHTTPJSON[AttachmentRef](t, rec.Body.Bytes())
		if !attachmentIDRe.MatchString(ref.AttachmentID) {
			t.Fatalf("attachment_id %q invalid format", ref.AttachmentID)
		}
		if ref.URL != "/chat/attachments/"+ref.AttachmentID+"?s="+url.QueryEscape("sess-1") {
			t.Fatalf("attachment URL = %q", ref.URL)
		}
		if ref.MIME != "image/png" || ref.SizeBytes != int64(len(pngPayload)) || ref.Name != "my pic.PNG" {
			t.Fatalf("AttachmentRef fields wrong: %+v", ref)
		}
		if metricCounterVal(env.s.metrics.String(), `goa_webui_chat_attachments_total{result="ok"}`) != 1 {
			t.Fatal("attachments_total{ok} != 1")
		}

		// On-disk permissions: file 0600, store dir 0700.
		s.attMu.Lock()
		storedPath := s.attachments[ref.AttachmentID].Path
		s.attMu.Unlock()
		fi, err := os.Stat(storedPath)
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("stored file perm = %v err=%v, want 0600", fi, err)
		}
		dfi, err := os.Stat(env.imgStore.dir)
		if err != nil || dfi.Mode().Perm() != 0o700 {
			t.Fatalf("store dir perm = %v err=%v, want 0700", dfi, err)
		}

		// GET without token and non-live ?s= -> 200 exact fixed headers and bytes.
		req := httptest.NewRequest("GET", ref.URL[:strings.Index(ref.URL, "?")]+"?s=rotated-other-session", nil)
		grec := httptest.NewRecorder()
		env.s.ServeHTTP(grec, req)
		if grec.Code != 200 {
			t.Fatalf("GET attachment status = %d body=%s", grec.Code, grec.Body.String())
		}
		if got := grec.Header().Get("Content-Type"); got != "image/png" {
			t.Fatalf("GET Content-Type = %q", got)
		}
		if got := grec.Header().Get("Content-Disposition"); got != `inline; filename="image.png"` {
			t.Fatalf("GET Content-Disposition = %q", got)
		}
		if got := grec.Header().Get("Cache-Control"); got != "private, max-age=3600" {
			t.Fatalf("GET Cache-Control = %q", got)
		}
		if got := grec.Header().Get("Content-Length"); got != strconv.Itoa(len(pngPayload)) {
			t.Fatalf("GET Content-Length = %q, want %d", got, len(pngPayload))
		}
		if !bytes.Equal(grec.Body.Bytes(), []byte(pngPayload)) {
			t.Fatalf("served bytes mismatch: got %d want %d", grec.Body.Len(), len(pngPayload))
		}

		// Uniform 404 on bad hex vs unknown hex.
		rBad := env.do("GET", "/chat/attachments/not-hex", nil, nil)
		assertRESTError(t, rBad, 404, "attachment_not_found")
		rUnk := env.do("GET", "/chat/attachments/ffffffffffffffffffffffffffffffff", nil, nil)
		if rBad.Body.String() != rUnk.Body.String() || rUnk.Code != 404 {
			t.Fatalf("non-uniform attachment 404: %s vs %s", rBad.Body.String(), rUnk.Body.String())
		}
		assertErrMessage(t, rUnk, "attachment not found")

		// Size mismatch after tampering on disk -> uniform 404.
		f, err := os.OpenFile(storedPath, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write([]byte{1})
		_ = f.Close()
		rTamper := env.do("GET", ref.URL, nil, nil)
		if rTamper.Code != 404 || rTamper.Body.String() != rUnk.Body.String() {
			t.Fatalf("size-tampered attachment served or non-uniform error: %d %s", rTamper.Code, rTamper.Body.String())
		}
	})

	t.Run("per-clientID upload bucket burst 5 refill 0.5/s", func(t *testing.T) {
		// Refill bucket fully (10s at 0.5/s restores 5 tokens).
		env.clock.Advance(10 * time.Second)
		// Distinct clientID from a fresh WS connection so earlier uploads do not affect count.
		_, freshAck := handshakeWS(t, ts, "s=sess-1", HelloData{ClientID: testClientID(77)})
		body, ct := buildMultipartBody(t, [][3]string{{"file", "a.png", pngPayload}})
		for i := 0; i < 5; i++ {
			rec := doUpload(env, "/chat/attachments?s=sess-1", freshAck.ClientToken, body.Bytes(), ct)
			if rec.Code != 200 {
				t.Fatalf("burst upload #%d status %d: %s", i, rec.Code, rec.Body.String())
			}
		}
		before := metricCounterVal(env.s.metrics.String(), `goa_webui_chat_attachments_total{result="rejected"}`)
		rec := doUpload(env, "/chat/attachments?s=sess-1", freshAck.ClientToken, body.Bytes(), ct)
		assertRESTError(t, rec, 429, "rate_limited")
		if rec.Header().Get("Retry-After") == "" {
			t.Fatal("upload 429 missing Retry-After")
		}
		if metricCounterVal(env.s.metrics.String(), `goa_webui_chat_attachments_total{result="rejected"}`) != before {
			t.Fatal("upload rate-limit reject touched attachments_total")
		}
	})
}

func TestChatResolveForPromptAndJanitor(t *testing.T) {
	env := newChatTestEnv(t, nil)
	s := env.s

	writePNG := func(name string, payload []byte) string {
		t.Helper()
		p := filepath.Join(env.imgStore.dir, name)
		if err := os.WriteFile(p, payload, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	putEntry := func(id, path string, size int64, sess string, created time.Time, ref bool) {
		s.attMu.Lock()
		s.attachments[id] = attachmentEntry{
			ID: id, Path: path, Ext: ".png", MIME: "image/png", Name: "img.png",
			SizeBytes: size, SessionID: sess, CreatedAt: created, Referenced: ref,
		}
		s.pathToRef[path] = id
		s.attMu.Unlock()
	}

	mkID := func(n byte) string {
		b := make([]byte, 32)
		for i := range b {
			b[i] = "0123456789abcdef"[(int(n)+i)%16]
		}
		return string(b)
	}

	t.Run("ResolveForPrompt exact validation codes and no pinning on failure", func(t *testing.T) {
		// Too many / bad format / duplicate -> 400 invalid_attachment.
		ids11 := make([]string, 11)
		for i := range ids11 {
			ids11[i] = mkID(byte(i))
		}
		resErr := func(ids []string) error {
			_, e := s.ResolveForPrompt(ids, "sess-1")
			return e
		}
		assertActionCode(t, resErr(ids11), "invalid_attachment")
		assertActionCode(t, resErr([]string{"ABC"}), "invalid_attachment")
		idA := mkID(1)
		assertActionCode(t, resErr([]string{idA, idA}), "invalid_attachment")

		// Empty input -> non-nil empty slice.
		out, err := s.ResolveForPrompt(nil, "sess-1")
		if err != nil || out == nil || len(out) != 0 {
			t.Fatalf("empty ResolveForPrompt = (%v, %v)", out, err)
		}

		// Uniform 404 for unknown, cross-session, size-mismatch, and failed resolve leaves Referenced false.
		png1 := writePNG("valid1.png", pngHeader)
		putEntry(mkID(10), png1, int64(len(pngHeader)), "sess-1", env.clock.Now(), false)

		pCross := writePNG("cross.png", pngHeader)
		putEntry(mkID(11), pCross, int64(len(pngHeader)), "other-session", env.clock.Now(), false)

		_, errUnknown := s.ResolveForPrompt([]string{mkID(99)}, "sess-1")
		_, errCross := s.ResolveForPrompt([]string{mkID(11)}, "sess-1")
		_, errMissingFile := func() ([]ResolvedAttachment, error) {
			id := mkID(12)
			putEntry(id, filepath.Join(env.imgStore.dir, "deleted.png"), int64(len(pngHeader)), "sess-1", env.clock.Now(), false)
			return s.ResolveForPrompt([]string{id}, "sess-1")
		}()
		if !sameActionError(errUnknown, errCross) || !sameActionError(errUnknown, errMissingFile) {
			t.Fatalf("non-uniform attachment_not_found: %v / %v / %v", errUnknown, errCross, errMissingFile)
		}
		assertActionCode(t, errCross, "attachment_not_found")
		if actionErrorHTTPStatus(t, errCross) != 404 || !strings.Contains(errCross.Error(), "attachment not found or expired") {
			t.Fatalf("attachment_not_found message mismatch: %v", errCross)
		}

		// Failed resolve of [valid, cross] leaves valid's Referenced=false.
		_, _ = s.ResolveForPrompt([]string{mkID(10), mkID(11)}, "sess-1")
		s.attMu.Lock()
		refFlag := s.attachments[mkID(10)].Referenced
		s.attMu.Unlock()
		if refFlag {
			t.Fatal("failed ResolveForPrompt pinned valid attachment Referenced=true")
		}

		// Combined size > 32 MiB -> 413 attachment_too_large and Referenced unchanged.
		big1 := filepath.Join(env.imgStore.dir, "big1.png")
		big2 := filepath.Join(env.imgStore.dir, "big2.png")
		_ = os.WriteFile(big1, pngHeader, 0o600)
		_ = os.Truncate(big1, 20<<20)
		_ = os.WriteFile(big2, pngHeader, 0o600)
		_ = os.Truncate(big2, 20<<20)
		putEntry(mkID(20), big1, 20<<20, "sess-1", env.clock.Now(), false)
		putEntry(mkID(21), big2, 20<<20, "sess-1", env.clock.Now(), false)
		_, errBig := s.ResolveForPrompt([]string{mkID(20), mkID(21)}, "sess-1")
		assertActionCode(t, errBig, "attachment_too_large")
		if actionErrorHTTPStatus(t, errBig) != 413 {
			t.Fatalf("attachment_too_large status = %d", actionErrorHTTPStatus(t, errBig))
		}
		s.attMu.Lock()
		pinned := s.attachments[mkID(20)].Referenced
		s.attMu.Unlock()
		if pinned {
			t.Fatal("oversize failed resolve pinned attachment")
		}

		// Successful resolve returns exact order and marks Referenced.
		res, err := s.ResolveForPrompt([]string{mkID(10)}, "sess-1")
		if err != nil || len(res) != 1 || res[0].Path != png1 || res[0].Ref.MIME != "image/png" {
			t.Fatalf("valid ResolveForPrompt = %+v err=%v", res, err)
		}
		s.attMu.Lock()
		nowRef := s.attachments[mkID(10)].Referenced
		s.attMu.Unlock()
		if !nowRef {
			t.Fatal("successful ResolveForPrompt did not set Referenced")
		}
	})

	t.Run("RefForStoredImagePath containment, sniff and pathToRef convergence", func(t *testing.T) {
		p := writePNG("adopt.png", append(append([]byte(nil), pngHeader...), 1, 2, 3))
		r1, ok := s.RefForStoredImagePath(p)
		if !ok {
			t.Fatal("RefForStoredImagePath failed for direct child image in store dir")
		}
		r2, ok := s.RefForStoredImagePath(p)
		if !ok || r1.AttachmentID != r2.AttachmentID {
			t.Fatal("concurrent/adjacent adoption did not converge to one canonical ID")
		}

		// Subdirectory rejected (direct parent equality only).
		subDir := filepath.Join(env.imgStore.dir, "sub")
		_ = os.Mkdir(subDir, 0o700)
		subFile := filepath.Join(subDir, "sub.png")
		_ = os.WriteFile(subFile, pngHeader, 0o600)
		if _, ok := s.RefForStoredImagePath(subFile); ok {
			t.Fatal("RefForStoredImagePath accepted file in subdirectory")
		}

		// Extension-mismatch rejected.
		misExt := filepath.Join(env.imgStore.dir, "wrong.jpg")
		_ = os.WriteFile(misExt, pngHeader, 0o600)
		if _, ok := s.RefForStoredImagePath(misExt); ok {
			t.Fatal("RefForStoredImagePath accepted PNG bytes with .jpg extension")
		}

		// Outside root rejected even via symlink inside store dir.
		outside := filepath.Join(t.TempDir(), "outside.png")
		_ = os.WriteFile(outside, pngHeader, 0o600)
		sym := filepath.Join(env.imgStore.dir, "link.png")
		_ = os.Symlink(outside, sym)
		if _, ok := s.RefForStoredImagePath(sym); ok {
			t.Fatal("RefForStoredImagePath accepted symlink escaping imageStoreDir")
		}
		if _, ok := s.RefForStoredImagePath(outside); ok {
			t.Fatal("RefForStoredImagePath accepted direct path outside imageStoreDir")
		}

		// Stale pathToRef index entry self-heals.
		staleFile := writePNG("stale.png", pngHeader)
		s.attMu.Lock()
		s.pathToRef[staleFile] = strings.Repeat("f", 32) // missing in attachments
		s.attMu.Unlock()
		rs, ok := s.RefForStoredImagePath(staleFile)
		if !ok || !attachmentIDRe.MatchString(rs.AttachmentID) {
			t.Fatalf("stale pathToRef recovery failed: %+v ok=%v", rs, ok)
		}
	})

	t.Run("attachmentJanitorTick TTL, FIFO 512 and Referenced round-robin never os.Remove", func(t *testing.T) {
		// Clean slate in registry for deterministic counts.
		s.attMu.Lock()
		s.attachments = make(map[string]attachmentEntry)
		s.pathToRef = make(map[string]string)
		s.attJanitorCursor = 0
		s.attMu.Unlock()

		now := env.clock.Now()
		baseDir := env.imgStore.dir

		// 520 unreferenced live files: >512 FIFO cap evicts oldest 8 from registry only.
		paths := make([]string, 520)
		for i := 0; i < 520; i++ {
			id := fmt.Sprintf("%032x", i+1)
			p := filepath.Join(baseDir, fmt.Sprintf("u-%03d.png", i))
			_ = os.WriteFile(p, pngHeader, 0o600)
			paths[i] = p
			age := time.Duration(520-i) * time.Second
			putEntry(id, p, int64(len(pngHeader)), "sess-1", now.Add(-age), false)
		}
		// Value-guard check: map paths[0] to a DIFFERENT ID so deleting paths[0]
		// entry does not clobber that newer mapping.
		guardID := fmt.Sprintf("%032x", 99999)
		keepPath := writePNG("guarded.png", pngHeader)
		putEntry(guardID, keepPath, int64(len(pngHeader)), "sess-1", now, false)
		s.attMu.Lock()
		victimID := fmt.Sprintf("%032x", 1)
		victimPath := paths[0]
		s.pathToRef[victimPath] = guardID
		s.attMu.Unlock()

		s.attachmentJanitorTick()

		s.attMu.Lock()
		unrefCount := 0
		for _, e := range s.attachments {
			if !e.Referenced {
				unrefCount++
			}
		}
		_, victimStillInPathMap := s.pathToRef[victimPath]
		_, victimStillInAtt := s.attachments[victimID]
		s.attMu.Unlock()

		// guardID also unreferenced -> total unref = 521 before eviction; cap to 512 -> 512 remain.
		if unrefCount != maxUnreferencedAttachments {
			t.Fatalf("unreferenced count after tick = %d, want %d", unrefCount, maxUnreferencedAttachments)
		}
		if victimStillInAtt {
			t.Fatal("oldest unreferenced victim not evicted")
		}
		if !victimStillInPathMap {
			t.Fatal("pathToRef value-guard failed: unrelated mapping deleted")
		}
		// On-disk files never removed by janitor.
		for i, p := range paths {
			if _, err := os.Stat(p); err != nil {
				t.Fatalf("janitor deleted on-disk file %d: %v", i, err)
			}
		}

		// Referenced entries survive 25h TTL; unreferenced entries aged 25h are evicted.
		refOldPath := writePNG("ref-old.png", pngHeader)
		refOldID := fmt.Sprintf("%032x", 88888)
		putEntry(refOldID, refOldPath, int64(len(pngHeader)), "sess-1", now, true)

		// Dead Referenced entry (file missing) reaped by Phase B.
		deadPath := filepath.Join(baseDir, "dead-ref.png")
		deadID := fmt.Sprintf("%032x", 77777)
		putEntry(deadID, deadPath, int64(len(pngHeader)), "sess-1", now, true)

		env.clock.Advance(25 * time.Hour)
		// Run several ticks so round-robin Phase B batch 32 definitely samples our entries.
		for i := 0; i < 20; i++ {
			s.attachmentJanitorTick()
		}
		s.attMu.Lock()
		_, refSurvived := s.attachments[refOldID]
		_, deadSurvived := s.attachments[deadID]
		s.attMu.Unlock()
		if !refSurvived {
			t.Fatal("live Referenced attachment evicted by TTL")
		}
		if deadSurvived {
			t.Fatal("dead-file Referenced attachment not reaped by Phase B")
		}
		if _, err := os.Stat(refOldPath); err != nil {
			t.Fatal("janitor removed Referenced file on disk")
		}
	})
}

func sameActionError(a, b error) bool {
	var ae, be *ActionError
	if !errors.As(a, &ae) || !errors.As(b, &be) {
		return false
	}
	return ae.Code == be.Code && ae.Status == be.Status && ae.Message == be.Message
}
