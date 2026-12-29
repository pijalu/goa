package chat

import (
	"encoding/json"
	"errors"
	"time"
)

const (
	ProtocolVersion    = 1
	MaxFrameBytes      = 1 << 20   // 1 MiB max inbound WS message / client frame
	MaxChatActionBytes = 1 << 20   // 1 MiB max POST /chat/actions JSON body (per-route cap)
	MaxPromptTextBytes = 256 << 10 // 256 KiB max prompt.submit text bytes
)

// Envelope message types (closed set on the wire).
const (
	TypeChatHello      = "chat.hello"
	TypeChatHelloAck   = "chat.hello_ack"
	TypeChatSnapshot   = "chat.snapshot"
	TypeChatEvents     = "chat.events"
	TypeChatResync     = "chat.resync"
	TypeChatAction     = "chat.action"
	TypeChatAck        = "chat.ack"
	TypeChatError      = "chat.error"
	TypeChatCtrl       = "chat.ctrl"
	TypeSessionRotated = "session.rotated"
	TypeChatBye        = "chat.bye"
)

// Canonical 28 chat.events op names.
const (
	OpMessageUpsert         = "message.upsert"
	OpMessageAppend         = "message.append"
	OpMessageRemove         = "message.remove"
	OpHistoryReset          = "history.reset"
	OpToolUpsert            = "tool.upsert"
	OpToolAppend            = "tool.append"
	OpTurnStarted           = "turn.started"
	OpTurnFinished          = "turn.finished"
	OpGoalUpsert            = "goal.upsert"
	OpOrchestrationUpsert   = "orchestration.upsert"
	OpSteeringChanged       = "steering.changed"
	OpSteerTargetsChanged   = "steer_targets.changed"
	OpFollowupsChanged      = "followups.changed"
	OpModelChanged          = "model.changed"
	OpModeChanged           = "mode.changed"
	OpStatusChanged         = "status.changed"
	OpThemeChanged          = "theme.changed"
	OpSpinnerChanged        = "spinner.changed"
	OpInteractionRequested  = "interaction.requested"
	OpInteractionUpdated    = "interaction.updated"
	OpInteractionResolved   = "interaction.resolved"
	OpComposerPrefill       = "composer.prefill"
	OpComposerRestoreSteer  = "composer.restore_steering"
	OpCompletionInvalidate  = "completion.invalidate"
	OpSessionsChanged       = "sessions.changed"
	OpToolsChanged          = "tools.changed"
	OpUIModal               = "ui.modal"
	OpPluginSegmentsChanged = "plugin_segments.changed"
	OpNotice                = "notice"
)

type Envelope struct {
	V            int             `json:"v"`
	T            string          `json:"t"`
	ID           string          `json:"id,omitempty"`
	Epoch        string          `json:"epoch,omitempty"`
	Seq          *uint64         `json:"seq,omitempty"`
	ServerTimeMS int64           `json:"server_time_unix_ms,omitempty"`
	Ops          []Op            `json:"ops,omitempty"`
	Data         json.RawMessage `json:"data,omitempty"`
}

type Op struct {
	Op             string          `json:"op"`
	TargetClientID string          `json:"target_client_id,omitempty"`
	Data           json.RawMessage `json:"data"`
}

type HelloData struct {
	ClientID      string `json:"client_id,omitempty"` // ci_<32 hex> from sessionStorage
	Since         uint64 `json:"since,omitempty"`
	Epoch         string `json:"epoch,omitempty"`
	ForceSnapshot bool   `json:"force_snapshot,omitempty"`
}

type ResyncData struct {
	Since         uint64 `json:"since,omitempty"`
	Epoch         string `json:"epoch"`
	ForceSnapshot bool   `json:"force_snapshot,omitempty"`
}

type ActionBody struct {
	Kind            string          `json:"kind"`
	ClientRequestID string          `json:"client_request_id,omitempty"`
	Body            json.RawMessage `json:"body"`
}

type HelloAckData struct {
	ProtocolVersion int    `json:"protocol_version"`
	SessionID       string `json:"session_id"`
	Epoch           string `json:"epoch"`
	ServerSeq       uint64 `json:"server_seq"`   // highest committed events seq at catch-up cut
	ClientID        string `json:"client_id"`    // ci_<32 hex> (echoed or server-assigned)
	ClientToken     string `json:"client_token"` // 64 hex secret, connection-local
	Role            string `json:"role"`         // "driver" | "viewer"
	ReadOnly        bool   `json:"read_only"`    // effective read-only for this connection
	Resumed         bool   `json:"resumed"`      // true when delta resume served instead of snapshot
}

type AckData struct {
	OK      bool            `json:"ok"`
	Code    string          `json:"code,omitempty"`
	Message string          `json:"message,omitempty"`
	Dedup   bool            `json:"dedup,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
}

type ErrorData struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Fatal   bool   `json:"fatal,omitempty"`
}

type SessionRotatedData struct {
	OldSessionID string `json:"old_session_id"`
	NewSessionID string `json:"new_session_id"`
	NewEpoch     string `json:"new_epoch"`
	Reason       string `json:"reason"` // "new" | "restore" | "fork" | "external"
}

type ByeData struct {
	Reason string `json:"reason"`
}

// CtrlOpsAllowlist is the closed 3-op allowlist for chat.ctrl payloads.
var CtrlOpsAllowlist = map[string]bool{
	OpStatusChanged:   true,
	OpNotice:          true,
	OpComposerPrefill: true,
}

// NewEventsEnvelope builds a sequenced chat.events envelope carrying ops at seq.
func NewEventsEnvelope(epoch string, seq uint64, ops []Op) Envelope {
	seqVal := seq
	return Envelope{
		V:     ProtocolVersion,
		T:     TypeChatEvents,
		Epoch: epoch,
		Seq:   &seqVal,
		Ops:   cloneOps(ops),
	}
}

// NewSnapshotEnvelope builds a sequenced chat.snapshot envelope at cutSeq with
// snap.Seq = cutSeq and tail-bounded items.
func NewSnapshotEnvelope(epoch string, cutSeq uint64, snap Snapshot) Envelope {
	s := snap.DeepCopy()
	if len(s.Items) > historyTailLimit {
		tail, oldest := snapshotTailWindow(s.Items)
		s.Items = tail
		s.OldestCursor = oldest
	}
	if s.Items == nil {
		s.Items = []ChatItem{}
	}
	s.Epoch = epoch
	s.Seq = cutSeq
	seqVal := cutSeq
	return Envelope{
		V:     ProtocolVersion,
		T:     TypeChatSnapshot,
		Epoch: epoch,
		Seq:   &seqVal,
		Data:  mustMarshalJSON(s),
	}
}

// NewCtrlEnvelope builds an unsequenced chat.ctrl envelope (Seq/ID/Epoch omitted).
// t may be TypeChatCtrl with data an Op, or one of the 3 allowlisted op names with
// data as the inner op payload.
func NewCtrlEnvelope(t string, data any) (Envelope, error) {
	op, err := resolveCtrlOp(t, data)
	if err != nil {
		return Envelope{}, err
	}
	if !CtrlOpsAllowlist[op.Op] {
		return Envelope{}, errors.New("op not allowed in chat.ctrl")
	}
	if len(op.Data) == 0 {
		op.Data = json.RawMessage("{}")
	}
	return Envelope{
		V:    ProtocolVersion,
		T:    TypeChatCtrl,
		Data: mustMarshalJSON(op),
	}, nil
}

func resolveCtrlOp(t string, data any) (Op, error) {
	if t != TypeChatCtrl {
		raw, err := json.Marshal(data)
		if err != nil {
			return Op{}, err
		}
		return Op{Op: t, Data: raw}, nil
	}
	return coerceCtrlOp(data)
}

func coerceCtrlOp(data any) (Op, error) {
	switch d := data.(type) {
	case Op:
		return d, nil
	case *Op:
		if d == nil {
			return Op{}, errors.New("chat.ctrl op must not be nil")
		}
		return *d, nil
	default:
		raw, err := json.Marshal(data)
		if err != nil {
			return Op{}, err
		}
		var op Op
		if err := json.Unmarshal(raw, &op); err != nil {
			return Op{}, err
		}
		return op, nil
	}
}

// MarshalEnvelope marshals env as compact JSON with V = ProtocolVersion and
// ServerTimeMS populated when zero. Default HTML escaping is preserved.
func MarshalEnvelope(env Envelope) ([]byte, error) {
	env.V = ProtocolVersion
	if env.ServerTimeMS == 0 {
		env.ServerTimeMS = time.Now().UnixMilli()
	}
	if env.T == TypeChatEvents && len(env.Ops) == 0 {
		return nil, errors.New("chat.events requires non-empty ops")
	}
	return json.Marshal(env)
}

// MarshalEnvelopeClock marshals env using clock for ServerTimeMS (always set).
func MarshalEnvelopeClock(env Envelope, clock Clock) ([]byte, error) {
	env.V = ProtocolVersion
	if clock != nil {
		env.ServerTimeMS = clock.Now().UnixMilli()
	} else if env.ServerTimeMS == 0 {
		env.ServerTimeMS = time.Now().UnixMilli()
	}
	if env.T == TypeChatEvents && len(env.Ops) == 0 {
		return nil, errors.New("chat.events requires non-empty ops")
	}
	return json.Marshal(env)
}

func mustMarshalJSON(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		// All internal DTO payloads are JSON-marshalable value types; fall back
		// to an empty object rather than panicking on the wire path.
		return json.RawMessage("{}")
	}
	return json.RawMessage(raw)
}

func mustMarshalEnvelope(env Envelope) []byte {
	raw, err := MarshalEnvelope(env)
	if err != nil {
		// Only reachable for empty chat.events ops; emit valid envelope fallback.
		return []byte(`{"v":1,"t":"chat.events","ops":[]}`)
	}
	return raw
}

func cloneOps(ops []Op) []Op {
	out := make([]Op, len(ops))
	for i, op := range ops {
		out[i] = op
		if op.Data != nil {
			cp := make([]byte, len(op.Data))
			copy(cp, op.Data)
			out[i].Data = json.RawMessage(cp)
		}
	}
	return out
}
