package chat

import (
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
)

const (
	attachmentUnrefTTL         = 24 * time.Hour
	maxUnreferencedAttachments = 512
	maxPromptAttachments       = 10
	maxPromptAttachmentBytes   = 32 << 20

	attJanitorInterval  = 60 * time.Second
	attJanitorBatchSize = 32
	sniffHeadBytes      = 64
)

// attachmentEntry is the in-memory D9 registry record (stored by value in
// Server.attachments). Registry eviction NEVER removes on-disk image files.
type attachmentEntry struct {
	ID         string
	Path       string
	Ext        string
	MIME       string
	Name       string
	SizeBytes  int64
	SessionID  string
	CreatedAt  time.Time
	Referenced bool
}

var localImageSigs = []struct {
	ext    string
	sig    string
	offset int
}{
	{ext: ".png", sig: "\x89PNG\r\n\x1a\n"},
	{ext: ".jpg", sig: "\xff\xd8\xff"},
	{ext: ".gif", sig: "GIF87a"},
	{ext: ".gif", sig: "GIF89a"},
	{ext: ".webp", sig: "WEBP", offset: 8},
}

var attachmentMIMETypes = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
}

// sniffImageExtLocal maps leading magic bytes to a canonical image extension
// (.png, .jpg, .gif, .webp) or "" — exact parity with internal.SniffImageExt.
func sniffImageExtLocal(head []byte) string {
	for _, s := range localImageSigs {
		end := s.offset + len(s.sig)
		if len(head) >= end && string(head[s.offset:end]) == s.sig {
			return s.ext
		}
	}
	return ""
}

// SniffImageExt is the exported local magic-byte sniffer (pure stdlib).
func SniffImageExt(head []byte) string { return sniffImageExtLocal(head) }

func mimeForExt(ext string) string {
	return attachmentMIMETypes[strings.ToLower(ext)]
}

func sanitizeImageName(rawName, ext string) string {
	base := filepath.Base(rawName)
	clean := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '/' || r == '\\' {
			return -1
		}
		return r
	}, base)
	clean = strings.Trim(strings.TrimSpace(clean), ". ")
	if r := []rune(clean); len(r) > 120 {
		clean = string(r[:120])
	}
	if clean == "" {
		return "image" + ext
	}
	return clean
}

func refFromEntry(e attachmentEntry) AttachmentRef {
	return AttachmentRef{
		AttachmentID: e.ID,
		URL:          "/chat/attachments/" + e.ID + "?s=" + url.QueryEscape(e.SessionID),
		Name:         e.Name,
		MIME:         e.MIME,
		SizeBytes:    e.SizeBytes,
	}
}

func validatePromptAttachmentIDs(ids []string) *ActionError {
	if len(ids) > maxPromptAttachments {
		return &ActionError{Code: "invalid_attachment", Status: 400, Message: "too many attachments (max 10)"}
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !attachmentIDRe.MatchString(id) {
			return &ActionError{Code: "invalid_attachment", Status: 400, Message: "invalid attachment_id"}
		}
		if seen[id] {
			return &ActionError{Code: "invalid_attachment", Status: 400, Message: "duplicate attachment_id"}
		}
		seen[id] = true
	}
	return nil
}

func promptAttachmentNotFoundErr() *ActionError {
	return &ActionError{Code: "attachment_not_found", Status: 404, Message: "attachment not found or expired"}
}

func (s *Server) snapshotAttachmentEntries(ids []string) ([]attachmentEntry, []bool) {
	s.attMu.Lock()
	defer s.attMu.Unlock()
	entries := make([]attachmentEntry, len(ids))
	found := make([]bool, len(ids))
	for i, id := range ids {
		if e, ok := s.attachments[id]; ok {
			entries[i] = e
			found[i] = true
		}
	}
	return entries, found
}

func verifyAttachmentEntries(entries []attachmentEntry, found []bool, liveSessionID string) (int64, error) {
	var total int64
	for i, e := range entries {
		if !found[i] || e.SessionID != liveSessionID {
			return 0, promptAttachmentNotFoundErr()
		}
		fi, err := os.Stat(e.Path)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() != e.SizeBytes {
			return 0, promptAttachmentNotFoundErr()
		}
		total += e.SizeBytes
	}
	if total > maxPromptAttachmentBytes {
		return 0, &ActionError{Code: "attachment_too_large", Status: 413, Message: "attachments exceed 32 MiB total limit"}
	}
	return total, nil
}

// ResolveForPrompt validates opaque attachment IDs for prompt.submit (D9):
// syntactic/count checks, off-lock stat + session + size checks, and only then
// marks Referenced=true so failed resolutions never pin junk uploads.
func (s *Server) ResolveForPrompt(ids []string, liveSessionID string) ([]ResolvedAttachment, error) {
	if aerr := validatePromptAttachmentIDs(ids); aerr != nil {
		return nil, aerr
	}
	entries, found := s.snapshotAttachmentEntries(ids)
	if _, err := verifyAttachmentEntries(entries, found, liveSessionID); err != nil {
		return nil, err
	}
	s.attMu.Lock()
	for _, id := range ids {
		if cur, ok := s.attachments[id]; ok {
			cur.Referenced = true
			s.attachments[id] = cur
		}
	}
	s.attMu.Unlock()

	out := make([]ResolvedAttachment, len(ids))
	for i, e := range entries {
		out[i] = ResolvedAttachment{Ref: refFromEntry(e), Path: e.Path}
	}
	return out, nil
}

func (s *Server) fastPathRefLocked(pathKey string) (AttachmentRef, bool) {
	id, ok := s.pathToRef[pathKey]
	if !ok {
		return AttachmentRef{}, false
	}
	e, exists := s.attachments[id]
	if !exists {
		if s.pathToRef[pathKey] == id {
			delete(s.pathToRef, pathKey)
		}
		return AttachmentRef{}, false
	}
	if e.Path != pathKey {
		return AttachmentRef{}, false
	}
	e.Referenced = true
	s.attachments[id] = e
	return refFromEntry(e), true
}

func (s *Server) fastPathRef(pathKey string) (AttachmentRef, bool) {
	s.attMu.Lock()
	defer s.attMu.Unlock()
	return s.fastPathRefLocked(pathKey)
}

func verifyStoredImageFile(pathKey, imageStoreDir string) (os.FileInfo, string, bool) {
	fi, err := os.Stat(pathKey)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() <= 0 || fi.Size() > MaxUploadBytes {
		return nil, "", false
	}
	if imageStoreDir == "" || filepath.Dir(pathKey) != imageStoreDir {
		return nil, "", false
	}
	ext, ok := sniffStoredImageExt(pathKey)
	if !ok {
		return nil, "", false
	}
	return fi, ext, true
}

func sniffStoredImageExt(pathKey string) (string, bool) {
	f, err := os.Open(pathKey)
	if err != nil {
		return "", false
	}
	var head [sniffHeadBytes]byte
	n, rerr := io.ReadFull(f, head[:])
	_ = f.Close()
	if rerr != nil && rerr != io.EOF && rerr != io.ErrUnexpectedEOF {
		return "", false
	}
	ext := sniffImageExtLocal(head[:n])
	if ext == "" || ext != strings.ToLower(filepath.Ext(pathKey)) {
		return "", false
	}
	return ext, true
}

func (s *Server) registerStoredRefLocked(pathKey, ext string, size int64) AttachmentRef {
	if id, ok := s.pathToRef[pathKey]; ok {
		if e, exists := s.attachments[id]; exists && e.Path == pathKey {
			e.Referenced = true
			s.attachments[id] = e
			return refFromEntry(e)
		}
	}
	id := newHexRandom(16)
	for {
		if _, exists := s.attachments[id]; !exists && attachmentIDRe.MatchString(id) {
			break
		}
		id = newHexRandom(16)
	}
	e := attachmentEntry{
		ID:         id,
		Path:       pathKey,
		Ext:        ext,
		MIME:       mimeForExt(ext),
		Name:       sanitizeImageName(filepath.Base(pathKey), ext),
		SizeBytes:  size,
		SessionID:  s.liveSessionID(),
		CreatedAt:  s.clock.Now(),
		Referenced: true,
	}
	s.attachments[id] = e
	s.pathToRef[pathKey] = id
	return refFromEntry(e)
}

// RefForStoredImagePath adopts a regular image file directly inside
// ImageStoreDir into one canonical AttachmentRef (deduped via pathToRef).
func (s *Server) RefForStoredImagePath(path string) (AttachmentRef, bool) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return AttachmentRef{}, false
	}
	pathKey := filepath.Clean(resolved)
	if ref, ok := s.fastPathRef(pathKey); ok {
		return ref, true
	}
	fi, ext, ok := verifyStoredImageFile(pathKey, s.imageStoreDir)
	if !ok {
		return AttachmentRef{}, false
	}
	s.attMu.Lock()
	defer s.attMu.Unlock()
	return s.registerStoredRefLocked(pathKey, ext, fi.Size()), true
}

func deleteRegistryEntryLocked(attachments map[string]attachmentEntry, pathToRef map[string]string, id string) {
	e, ok := attachments[id]
	if !ok {
		return
	}
	delete(attachments, id)
	if cur, exists := pathToRef[e.Path]; exists && cur == id {
		delete(pathToRef, e.Path)
	}
}

func sortAttachmentEntriesByAge(entries []attachmentEntry) {
	sort.Slice(entries, func(i, j int) bool {
		if !entries[i].CreatedAt.Equal(entries[j].CreatedAt) {
			return entries[i].CreatedAt.Before(entries[j].CreatedAt)
		}
		return entries[i].ID < entries[j].ID
	})
}

// evictUnreferencedLocked enforces TTL and FIFO cap among !Referenced entries.
func (s *Server) evictUnreferencedLocked(now time.Time) {
	unref := make([]attachmentEntry, 0, len(s.attachments))
	for _, e := range s.attachments {
		if !e.Referenced {
			unref = append(unref, e)
		}
	}
	sortAttachmentEntriesByAge(unref)

	evict := make(map[string]bool, len(unref))
	remaining := 0
	for _, e := range unref {
		if !now.Before(e.CreatedAt.Add(attachmentUnrefTTL)) {
			evict[e.ID] = true
		} else {
			remaining++
		}
	}
	overflow := remaining - maxUnreferencedAttachments
	for _, e := range unref {
		if overflow <= 0 {
			break
		}
		if !evict[e.ID] {
			evict[e.ID] = true
			overflow--
		}
	}
	for id := range evict {
		deleteRegistryEntryLocked(s.attachments, s.pathToRef, id)
	}
}

func (s *Server) attachmentJanitorLoop() {
	t := time.NewTicker(attJanitorInterval)
	defer t.Stop()
	for {
		select {
		case <-s.stopCh:
			return
		case <-t.C:
			s.attachmentJanitorTick()
		}
	}
}

func (s *Server) collectReferencedSampleLocked() []attachmentEntry {
	all := make([]attachmentEntry, 0, len(s.attachments))
	for _, e := range s.attachments {
		if e.Referenced {
			all = append(all, e)
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].ID < all[j].ID })
	if len(all) == 0 {
		return nil
	}
	n := attJanitorBatchSize
	if len(all) < n {
		n = len(all)
	}
	start := s.attJanitorCursor % len(all)
	s.attJanitorCursor = (start + n) % len(all)
	out := make([]attachmentEntry, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, all[(start+i)%len(all)])
	}
	return out
}

func (s *Server) reapDeadReferencedEntries() {
	s.attMu.Lock()
	sample := s.collectReferencedSampleLocked()
	s.attMu.Unlock()

	type deadRef struct{ id, path string }
	dead := make([]deadRef, 0, len(sample))
	for _, e := range sample {
		fi, err := os.Stat(e.Path)
		if err != nil || !fi.Mode().IsRegular() {
			dead = append(dead, deadRef{id: e.ID, path: e.Path})
		}
	}
	if len(dead) == 0 {
		return
	}
	s.attMu.Lock()
	for _, d := range dead {
		if cur, ok := s.attachments[d.id]; ok && cur.Path == d.path {
			deleteRegistryEntryLocked(s.attachments, s.pathToRef, d.id)
		}
	}
	s.attMu.Unlock()
}

// attachmentJanitorTick runs Phase A (unreferenced TTL/FIFO eviction) and
// Phase B (round-robin dead-file Referenced metadata reaping) — never os.Remove.
func (s *Server) attachmentJanitorTick() {
	s.attMu.Lock()
	s.evictUnreferencedLocked(s.clock.Now())
	s.attMu.Unlock()
	s.reapDeadReferencedEntries()
}
