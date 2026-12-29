// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/webui/chat"
)

// ChatSurface is the server-injected native chat backend (nil = chat disabled).
// *chat.Server satisfies it structurally without importing package webui.
type ChatSurface interface {
	http.Handler                                     // serves every /chat/... REST endpoint via chat.Server
	ServeWS(w http.ResponseWriter, r *http.Request)  // GET /ws?plane=chat (after Guard auth)
	ServeSSE(w http.ResponseWriter, r *http.Request) // GET /events?plane=chat (after Guard auth)
	Clients() int                                    // live chat attachments; Hub.Clients() stays Hub-wide
}

// writeChatJSONNotFound writes the canonical chat JSON 404 response. Optional
// argument may be a custom message string or an *http.Request (ignored).
func writeChatJSONNotFound(w http.ResponseWriter, args ...any) {
	msg := "chat not enabled"
	for _, a := range args {
		if s, ok := a.(string); ok && s != "" {
			msg = s
			break
		}
	}
	writeWebuiChatJSON(w, http.StatusNotFound, map[string]any{
		"error": map[string]any{"code": "not_found", "message": msg},
	})
}

func writeWebuiChatJSON(w http.ResponseWriter, status int, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		raw = []byte(`{"error":{"code":"internal_error","message":"internal error"}}`)
		status = http.StatusInternalServerError
	}
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

// ChatHubBridge adapts a webui Hub to chat's HubBridge port so chat connections
// share Hub driver/viewer caps across all planes while never receiving frames.
type ChatHubBridge struct {
	hub *Hub
}

// NewChatHubBridge creates a bridge over hub. A nil hub fails closed (every
// AttachChat returns refused without admitting an uncounted client).
func NewChatHubBridge(hub *Hub) *ChatHubBridge {
	return &ChatHubBridge{hub: hub}
}

// AttachChat attaches a bridgeClient to Hub on PlaneChat. The returned detach
// closure is always sync.Once-guarded (including on refusal).
func (b *ChatHubBridge) AttachChat(c chat.HubClientPort) (detach func(), mode string, refused bool) {
	if b == nil || b.hub == nil || c == nil {
		port := c
		var once sync.Once
		return func() {
			once.Do(func() {
				if port != nil {
					port.HandleHubClose()
				}
			})
		}, AttachRefused.String(), true
	}
	bc := &bridgeClient{port: c}
	rawDetach, m := b.hub.Attach(bc, PlaneChat)
	var once sync.Once
	return func() { once.Do(rawDetach) }, m.String(), m == AttachRefused
}

// bridgeClient adapts chat's HubClientPort to webui's Client interface. Hub.Publish
// filters by slot.plane so Send is never invoked for PlaneChat slots; if called
// directly it fails closed (returns false) rather than delivering frame bytes.
type bridgeClient struct {
	port chat.HubClientPort
}

func (bc *bridgeClient) Send(_ *Payload) bool { return false }

func (bc *bridgeClient) SendControl(ctrl Control) error {
	if bc.port == nil {
		return errors.New("webui: nil chat hub client port")
	}
	bc.port.HandleHubControl(ctrl.Kind, ctrl.Session, ctrl.Text)
	return nil
}

func (bc *bridgeClient) Close() error {
	if bc.port != nil {
		bc.port.HandleHubClose()
	}
	return nil
}

// ChatImageStore adapts webui's saveUploadedImage (sniff-before-create via
// internal.StoreImage) to chat's ImageStore port.
type ChatImageStore struct{}

// NewChatImageStore creates the production chat image store adapter.
func NewChatImageStore() *ChatImageStore { return &ChatImageStore{} }

// Store validates magic bytes before creating any file and stores at most
// MaxUploadBytes, wrapping errors so errors.Is matches chat.ErrNotImage and
// chat.ErrImageTooLarge via %w.
func (s *ChatImageStore) Store(r io.Reader) (string, int64, error) {
	if r == nil {
		return "", 0, fmt.Errorf("%w: nil reader", chat.ErrNotImage)
	}
	path, size, err := saveUploadedImage(r)
	if err == nil {
		return path, size, nil
	}
	switch {
	case errors.Is(err, errNotImage) || errors.Is(err, internal.ErrNotImage):
		return "", 0, fmt.Errorf("%w: %w", chat.ErrNotImage, err)
	case errors.Is(err, internal.ErrImageTooLarge):
		return "", 0, fmt.Errorf("%w: %w", chat.ErrImageTooLarge, err)
	default:
		return "", 0, fmt.Errorf("save uploaded image: %w", err)
	}
}

// Dir returns the canonical EvalSymlinks-resolved absolute ImageStoreDir path.
func (s *ChatImageStore) Dir() string {
	dir, err := internal.ImageStoreDir()
	if err != nil || dir == "" {
		base, uerr := os.UserCacheDir()
		if uerr != nil || base == "" {
			base = filepath.Join(os.TempDir(), "goa-cache")
		}
		dir = filepath.Join(base, "goa", "images")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return filepath.Clean(dir)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return filepath.Clean(abs)
	}
	return resolved
}
