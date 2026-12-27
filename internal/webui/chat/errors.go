package chat

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"unicode/utf8"
)

// ActionError is a typed client-safe error carrying a canonical catalog code and
// HTTP status. Processor and route handlers serialize Code/Message only (never
// raw internal error strings).
type ActionError struct {
	Code         string         `json:"code"`
	Status       int            `json:"status"`
	Message      string         `json:"message"`
	RetryAfterMS int            `json:"-"`
	Extra        map[string]any `json:"-"`
}

func (e *ActionError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Code == "" {
		return e.Message
	}
	return e.Code + ": " + e.Message
}

// Is allows errors.Is to match canonical catalog codes against sentinel errors
// (e.g. an invalid_option *ActionError also matches ErrInvalidResponse).
func (e *ActionError) Is(target error) bool {
	if e == nil || target == nil {
		return false
	}
	for _, m := range sentinelErrorMap {
		if m.target == target && m.code == e.Code {
			return true
		}
	}
	return false
}

// HTTPStatus returns the effective HTTP status (explicit Status, then catalog).
func (e *ActionError) HTTPStatus() int {
	if e == nil {
		return 500
	}
	if e.Status > 0 {
		return e.Status
	}
	return HTTPStatusForCode(e.Code)
}

// WithRetryAfter sets RetryAfterMS and returns e for fluent construction.
func (e *ActionError) WithRetryAfter(ms int) *ActionError {
	e.RetryAfterMS = ms
	return e
}

type errorSpec struct {
	Code    string
	Status  int // HTTP status where applicable; 0 for WS/SSE-only chat.error codes
	Message string
}

// serverErrorCatalog is the closed 55-code server-emitted error catalog (§9.6).
// Client-local codes (ack_timeout, session_rotated) are never included.
var serverErrorCatalog = map[string]errorSpec{
	"unsupported_version":    {"unsupported_version", 400, "unsupported protocol version"},
	"expected_hello":         {"expected_hello", 0, "chat.hello required"},
	"bad_message":            {"bad_message", 400, "malformed message"},
	"binary_not_supported":   {"binary_not_supported", 0, "binary frames are not supported"},
	"protocol_violation":     {"protocol_violation", 0, "protocol violation"},
	"invalid_action_id":      {"invalid_action_id", 400, "missing or invalid action id"},
	"id_conflict":            {"id_conflict", 409, "action id already used with a different payload"},
	"payload_too_large":      {"payload_too_large", 413, "payload too large"},
	"text_too_large":         {"text_too_large", 413, "text exceeds maximum size"},
	"invalid_command":        {"invalid_command", 400, "invalid or disallowed command"},
	"command_busy":           {"command_busy", 409, "another command is still running"},
	"command_loop_busy":      {"command_loop_busy", 503, "command loop busy"},
	"input_required":         {"input_required", 409, "please answer the active prompt first"},
	"invalid_action":         {"invalid_action", 400, "invalid action"},
	"validation_error":       {"validation_error", 400, "validation error"},
	"invalid_option":         {"invalid_option", 400, "invalid option"},
	"invalid_thinking_level": {"invalid_thinking_level", 400, "unsupported thinking level"},
	"invalid_mode":           {"invalid_mode", 400, "invalid mode"},
	"model_switch_failed":    {"model_switch_failed", 500, "model switch failed"},
	"turn_busy":              {"turn_busy", 409, "turn is busy"},
	"no_active_turn":         {"no_active_turn", 409, "no active turn"},
	"queue_full":             {"queue_full", 409, "queue is full"},
	"stale_session":          {"stale_session", 409, "session changed — reconnect"},
	"stale_index":            {"stale_index", 409, "item no longer at that index"},
	"stale_version":          {"stale_version", 409, "interaction changed — reload options"},
	"session_not_found":      {"session_not_found", 404, "session not found"},
	"cannot_delete_active":   {"cannot_delete_active", 409, "cannot delete the active session file"},
	"confirm_required":       {"confirm_required", 400, "confirmation is required"},
	"interaction_not_found":  {"interaction_not_found", 404, "interaction not found"},
	"interaction_expired":    {"interaction_expired", 410, "interaction expired"},
	"already_resolved":       {"already_resolved", 409, "interaction already resolved"},
	"cancel_not_allowed":     {"cancel_not_allowed", 403, "cancel is not allowed for this prompt"},
	"forbidden_interaction":  {"forbidden_interaction", 403, "interaction belongs to another client"},
	"delete_not_allowed":     {"delete_not_allowed", 403, "this item cannot be deleted"},
	"edit_not_allowed":       {"edit_not_allowed", 403, "this item cannot be edited"},
	"too_many_interactions":  {"too_many_interactions", 0, "too many pending interactions"},
	"read_only":              {"read_only", 403, "session is read-only"},
	"client_token_required":  {"client_token_required", 401, "X-Goa-Client-Token required"},
	"client_token_invalid":   {"client_token_invalid", 401, "client token is not attached to a live chat connection"},
	"rate_limited":           {"rate_limited", 429, "rate limit exceeded"},
	"origin_rejected":        {"origin_rejected", 403, "origin rejected"},
	"auth_required":          {"auth_required", 401, "authentication required"},
	"invalid_cursor":         {"invalid_cursor", 400, "invalid cursor"},
	"invalid_attachment":     {"invalid_attachment", 400, "invalid attachment"},
	"attachment_not_found":   {"attachment_not_found", 404, "attachment not found or expired"},
	"unsupported_media_type": {"unsupported_media_type", 415, "unsupported media type"},
	"attachment_too_large":   {"attachment_too_large", 413, "attachment too large"},
	"path_outside_workspace": {"path_outside_workspace", 403, "file preview unavailable outside workspace"},
	"binary_file":            {"binary_file", 415, "binary or non-UTF-8 file cannot be previewed"},
	"not_found":              {"not_found", 404, "not found"},
	"unknown_hotkey":         {"unknown_hotkey", 404, "unknown plugin hotkey"},
	"internal_error":         {"internal_error", 500, "internal action error"},
	"session_ended":          {"session_ended", 503, "session ended"},
	"viewer_limit_reached":   {"viewer_limit_reached", 503, "viewer limit reached"},
	"server_error":           {"server_error", 0, "server error"},
}

// IsServerErrorCode reports whether code is in the 55-code server catalog.
func IsServerErrorCode(code string) bool {
	_, ok := serverErrorCatalog[code]
	return ok
}

// ServerErrorCodes returns all 55 server error codes sorted alphabetically.
func ServerErrorCodes() []string {
	out := make([]string, 0, len(serverErrorCatalog))
	for code := range serverErrorCatalog {
		out = append(out, code)
	}
	sort.Strings(out)
	return out
}

// HTTPStatusForCode maps a catalog code to its HTTP status. WS/SSE-only codes
// (whose catalog HTTP status is 0) map to safe fallbacks for defensive callers.
func HTTPStatusForCode(code string) int {
	spec, ok := serverErrorCatalog[code]
	if !ok {
		return 500
	}
	if spec.Status > 0 {
		return spec.Status
	}
	switch code {
	case "too_many_interactions":
		return 429
	case "server_error":
		return 500
	default:
		return 400
	}
}

// DefaultErrorMessage returns the catalog default human message for code.
func DefaultErrorMessage(code string) string {
	if spec, ok := serverErrorCatalog[code]; ok {
		return spec.Message
	}
	return serverErrorCatalog["internal_error"].Message
}

// NewActionError builds an *ActionError using the catalog HTTP status and default
// message (when msg is empty).
func NewActionError(code, msg string) *ActionError {
	spec, ok := serverErrorCatalog[code]
	if !ok {
		code = "internal_error"
		spec = serverErrorCatalog[code]
		msg = spec.Message
	}
	if msg == "" {
		msg = spec.Message
	}
	return &ActionError{Code: code, Status: spec.Status, Message: cleanMessage(msg)}
}

// cleanMessage bounds wire messages to <= 512 valid UTF-8 bytes.
func cleanMessage(msg string) string {
	if msg == "" {
		return msg
	}
	const maxMsgBytes = 512
	if len(msg) <= maxMsgBytes {
		return msg
	}
	cut := maxMsgBytes
	for cut > 0 && !utf8.RuneStart(msg[cut]) {
		cut--
	}
	return msg[:cut]
}

var (
	// Broker sentinels (§8.2).
	ErrInteractionNotFound  = errors.New("interaction not found")
	ErrInteractionResolved  = errors.New("interaction already resolved")
	ErrInteractionExpired   = errors.New("interaction expired")
	ErrInvalidResponse      = errors.New("invalid interaction response")
	ErrCancelNotAllowed     = errors.New("cancel not allowed for this interaction")
	ErrReadOnly             = errors.New("read-only session")
	ErrActionValidation     = errors.New("invalid action")
	ErrForbiddenInteraction = errors.New("interaction forbidden for caller")
	ErrStaleVersion         = errors.New("stale interaction version")
	ErrTooManyInteractions  = errors.New("too many pending interactions")

	// Image storage sentinels (§9.8).
	ErrNotImage      = errors.New("not a supported image")
	ErrImageTooLarge = errors.New("image too large")
)

// sentinelErrorMap maps broker/context sentinel errors to canonical catalog
// codes in deterministic priority order.
var sentinelErrorMap = []struct {
	target error
	code   string
}{
	{ErrInteractionNotFound, "interaction_not_found"},
	{ErrInteractionExpired, "interaction_expired"},
	{ErrInteractionResolved, "already_resolved"},
	{ErrForbiddenInteraction, "forbidden_interaction"},
	{ErrStaleVersion, "stale_version"},
	{ErrCancelNotAllowed, "cancel_not_allowed"},
	{ErrReadOnly, "read_only"},
	{ErrTooManyInteractions, "too_many_interactions"},
	{ErrInvalidResponse, "invalid_option"},
	{ErrActionValidation, "invalid_action"},
}

// MapError converts any Go error to a canonical failure AckData. Unknown errors
// map to internal_error with a generic message so no paths/secrets leak.
func MapError(err error) AckData {
	if err == nil {
		return AckData{OK: true, Result: jsonRawObjectEmpty()}
	}
	var ae *ActionError
	if errors.As(err, &ae) && ae != nil {
		code := ae.Code
		if !IsServerErrorCode(code) {
			return failureAck("internal_error", serverErrorCatalog["internal_error"].Message, 0, nil)
		}
		msg := ae.Message
		if msg == "" {
			msg = DefaultErrorMessage(code)
		}
		retryMS := ae.RetryAfterMS
		extra := ae.Extra
		return failureAck(code, msg, retryMS, extra)
	}
	for _, m := range sentinelErrorMap {
		if errors.Is(err, m.target) {
			return failureAck(m.code, DefaultErrorMessage(m.code), 0, nil)
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return failureAck("command_loop_busy", DefaultErrorMessage("command_loop_busy"), 0, nil)
	}
	return failureAck("internal_error", serverErrorCatalog["internal_error"].Message, 0, nil)
}

func jsonRawObjectEmpty() json.RawMessage { return json.RawMessage("{}") }

type jsonErrorBody struct {
	Code         string `json:"code"`
	Message      string `json:"message"`
	RetryAfterMS int    `json:"retry_after_ms,omitempty"`
}

// writeJSONError writes the canonical REST error envelope
// {"error":{"code":...,"message":...[, "retry_after_ms":N]}} with exact JSON
// content/cache/nosniff headers and RFC 9110 delta-seconds Retry-After on 429.
// Never uses http.Error.
func writeJSONError(w http.ResponseWriter, status int, code, msg string, retryAfterMS ...int) {
	if msg == "" {
		msg = DefaultErrorMessage(code)
	}
	ms := 0
	if len(retryAfterMS) > 0 && retryAfterMS[0] > 0 {
		ms = retryAfterMS[0]
	}
	body := jsonErrorBody{Code: code, Message: cleanMessage(msg)}
	if ms > 0 {
		body.RetryAfterMS = ms
	}
	if status == http.StatusTooManyRequests {
		if ms > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(maxIntVal(1, (ms+999)/1000)))
		} else if w.Header().Get("Retry-After") == "" {
			w.Header().Set("Retry-After", "1")
		}
	}
	raw, err := json.Marshal(struct {
		Error jsonErrorBody `json:"error"`
	}{Error: body})
	if err != nil {
		raw = []byte(`{"error":{"code":"internal_error","message":"internal error"}}`)
		status = http.StatusInternalServerError
	}
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

// writeJSON writes a successful structured JSON DTO with no-store and nosniff.
func writeJSON(w http.ResponseWriter, status int, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal_error", "internal server error")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func maxIntVal(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func failureAck(code, msg string, retryMS int, extra map[string]any) AckData {
	if !IsServerErrorCode(code) {
		code = "internal_error"
		msg = DefaultErrorMessage(code)
		retryMS = 0
		extra = nil
	}
	if msg == "" {
		msg = DefaultErrorMessage(code)
	}
	ack := AckData{OK: false, Code: code, Message: cleanMessage(msg)}
	switch code {
	case "rate_limited":
		if retryMS <= 0 {
			retryMS = 1000
		}
		ack.Result = mustMarshalJSON(map[string]int{"retry_after_ms": retryMS})
	case "stale_session":
		if cur, ok := extra["current_session_id"]; ok {
			ack.Result = mustMarshalJSON(map[string]any{"current_session_id": cur})
		}
	}
	return ack
}
