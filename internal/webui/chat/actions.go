package chat

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"log"
	"math"
	"runtime/debug"
	"sort"
	"sync"
	"time"
)

type PromptRequest struct {
	Text              string   `json:"text"`
	Mode              string   `json:"mode,omitempty"`
	AttachmentIDs     []string `json:"attachment_ids,omitempty"`
	SteerTarget       string   `json:"steer_target,omitempty"`
	ExpectedSessionID string   `json:"expected_session_id,omitempty"`
	Confirm           bool     `json:"confirm,omitempty"`
}

type CancelRequest struct {
	Reason         string `json:"reason,omitempty"`
	ExpectedTurnID string `json:"expected_turn_id,omitempty"`
}

type CommandRequest struct {
	Command string `json:"command"`
	Args    string `json:"args,omitempty"`
}

type ModelSelectRequest struct {
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model"`
}

type ThinkingRequest struct {
	Level string `json:"level"`
}

type ModeRequest struct {
	Mode     string `json:"mode"`
	Autonomy string `json:"autonomy,omitempty"`
}

// ToolSetRequest is the tool.set body: the configurable tool name and the
// requested enabled state. Enabled is a pointer so a missing/!boolean field is
// distinguishable from an explicit false and can be rejected as malformed.
type ToolSetRequest struct {
	Name    string `json:"name"`
	Enabled *bool  `json:"enabled"`
}

type SessionNewRequest struct {
	ExpectedSessionID string `json:"expected_session_id"`
	Confirm           bool   `json:"confirm"`
}

type SessionLoadRequest struct {
	Name              string `json:"name"`
	ExpectedSessionID string `json:"expected_session_id"`
	Confirm           bool   `json:"confirm"`
}

type SessionDeleteRequest struct {
	Name string `json:"name"`
}

type SteerRequest struct {
	Op               string `json:"op"` // remove|send_now|followup_remove|followup_send_now (set by Processor from kind, client body "op" ignored)
	Index            int    `json:"index"`
	ReturnToComposer bool   `json:"return_to_composer,omitempty"`
}

type OrchestrationCancelRequest struct {
	RunID string `json:"run_id"`
}

type PluginHotkeyRequest struct {
	KeyName string `json:"key_name"`
}

type InteractionResponse struct {
	RequestID       string   `json:"request_id"`
	Action          string   `json:"action"`
	Value           string   `json:"value,omitempty"`
	Text            string   `json:"text,omitempty"`
	ActionID        string   `json:"action_id,omitempty"`
	SelectedIDs     []string `json:"selected_ids,omitempty"`
	ExpectedVersion int64    `json:"expected_version,omitempty"`
}

// BrokerCaller carries the answering caller's identity and capabilities.
type BrokerCaller struct {
	ClientID string
	IsDriver bool
	ReadOnly bool
}

type ctxKey int

const (
	ctxKeyBrokerCaller ctxKey = iota
	ctxKeyClientRequestID
	ctxKeyActionResult
	ctxKeyActionID
)

func WithBrokerCaller(ctx context.Context, bc BrokerCaller) context.Context {
	return context.WithValue(ctx, ctxKeyBrokerCaller, bc)
}

// BrokerCallerFromContext returns the caller or fail-closed {ReadOnly:true} when absent.
func BrokerCallerFromContext(ctx context.Context) BrokerCaller {
	if ctx != nil {
		if bc, ok := ctx.Value(ctxKeyBrokerCaller).(BrokerCaller); ok {
			return bc
		}
	}
	return BrokerCaller{ReadOnly: true}
}

func WithClientRequestID(ctx context.Context, crid string) context.Context {
	return context.WithValue(ctx, ctxKeyClientRequestID, crid)
}

// WithActionID attaches the originating chat.action Envelope.ID to ctx so
// handlers (e.g. turn.cancel restore_token) can echo the exact action ID.
func WithActionID(ctx context.Context, actionID string) context.Context {
	return context.WithValue(ctx, ctxKeyActionID, actionID)
}

// ActionIDFromContext returns the Envelope.ID set by Processor, or "".
func ActionIDFromContext(ctx context.Context) string {
	if ctx != nil {
		if s, ok := ctx.Value(ctxKeyActionID).(string); ok {
			return s
		}
	}
	return ""
}

func ClientRequestIDFromContext(ctx context.Context) string {
	if ctx != nil {
		if s, ok := ctx.Value(ctxKeyClientRequestID).(string); ok {
			return s
		}
	}
	return ""
}

type resultBox struct {
	mu  sync.Mutex
	val any
	set bool
}

func WithActionResultSink(ctx context.Context) context.Context {
	return context.WithValue(ctx, ctxKeyActionResult, &resultBox{})
}

// SetActionResult stores v on the per-invocation result sink (first write wins).
func SetActionResult(ctx context.Context, v any) bool {
	if ctx == nil {
		return false
	}
	box, ok := ctx.Value(ctxKeyActionResult).(*resultBox)
	if !ok || box == nil {
		return false
	}
	box.mu.Lock()
	defer box.mu.Unlock()
	if box.set {
		return false
	}
	box.val = v
	box.set = true
	return true
}

func ActionResultFromContext(ctx context.Context) (any, bool) {
	if ctx == nil {
		return nil, false
	}
	box, ok := ctx.Value(ctxKeyActionResult).(*resultBox)
	if !ok || box == nil {
		return nil, false
	}
	box.mu.Lock()
	defer box.mu.Unlock()
	return box.val, box.set
}

type actionKindSpec struct {
	kind    string
	burst   float64 // 0 = bucket exempt
	refill  float64 // tokens per second
	steerOp string  // non-empty for steering/followup kinds: Op forced server-side
	exec    func(a SessionActions, ctx context.Context, raw json.RawMessage) error
}

func decodeKindBody(raw json.RawMessage, v any) error {
	if err := json.Unmarshal(raw, v); err != nil {
		return NewActionError("validation_error", "invalid action body")
	}
	return nil
}

func steerExec(op string) func(SessionActions, context.Context, json.RawMessage) error {
	return func(a SessionActions, ctx context.Context, raw json.RawMessage) error {
		var req SteerRequest
		if err := decodeKindBody(raw, &req); err != nil {
			return err
		}
		// Security: server forces Op from kind, ignoring client body.op.
		req.Op = op
		return a.SteerAction(ctx, req)
	}
}

func simpleExec[T any](call func(SessionActions, context.Context, T) error) func(SessionActions, context.Context, json.RawMessage) error {
	return func(a SessionActions, ctx context.Context, raw json.RawMessage) error {
		var req T
		if err := decodeKindBody(raw, &req); err != nil {
			return err
		}
		return call(a, ctx, req)
	}
}

// actionKindTable is the closed 18-kind Processor dispatch table (built once).
var actionKindTable = map[string]actionKindSpec{
	"prompt.submit": {
		kind: "prompt.submit", burst: 10, refill: 2,
		exec: simpleExec(func(a SessionActions, ctx context.Context, r PromptRequest) error { return a.SubmitPrompt(ctx, r) }),
	},
	"turn.cancel": {
		kind: "turn.cancel", burst: 20, refill: 10,
		exec: simpleExec(func(a SessionActions, ctx context.Context, r CancelRequest) error { return a.CancelTurn(ctx, r) }),
	},
	"command.run": {
		kind: "command.run", burst: 10, refill: 5,
		exec: simpleExec(func(a SessionActions, ctx context.Context, r CommandRequest) error { return a.RunCommand(ctx, r) }),
	},
	"interaction.respond": {
		kind: "interaction.respond", burst: 20, refill: 10,
		exec: simpleExec(func(a SessionActions, ctx context.Context, r InteractionResponse) error {
			return a.RespondInteraction(ctx, r)
		}),
	},
	"model.select": {
		kind: "model.select", burst: 10, refill: 2,
		exec: simpleExec(func(a SessionActions, ctx context.Context, r ModelSelectRequest) error { return a.SelectModel(ctx, r) }),
	},
	"thinking.set": {
		kind: "thinking.set", burst: 10, refill: 2,
		exec: simpleExec(func(a SessionActions, ctx context.Context, r ThinkingRequest) error { return a.SetThinking(ctx, r) }),
	},
	"mode.set": {
		kind: "mode.set", burst: 10, refill: 2,
		exec: simpleExec(func(a SessionActions, ctx context.Context, r ModeRequest) error { return a.SetMode(ctx, r) }),
	},
	"tool.set": {
		kind: "tool.set", burst: 10, refill: 2,
		exec: simpleExec(func(a SessionActions, ctx context.Context, r ToolSetRequest) error { return a.SetTool(ctx, r) }),
	},
	"session.new": {
		kind: "session.new", burst: 3, refill: 0.5,
		exec: simpleExec(func(a SessionActions, ctx context.Context, r SessionNewRequest) error { return a.NewSession(ctx, r) }),
	},
	"session.load": {
		kind: "session.load", burst: 3, refill: 0.5,
		exec: simpleExec(func(a SessionActions, ctx context.Context, r SessionLoadRequest) error { return a.LoadSession(ctx, r) }),
	},
	"session.delete": {
		kind: "session.delete", burst: 5, refill: 1,
		exec: simpleExec(func(a SessionActions, ctx context.Context, r SessionDeleteRequest) error {
			return a.DeleteSession(ctx, r)
		}),
	},
	"steering.remove": {
		kind: "steering.remove", burst: 20, refill: 10, steerOp: "remove",
		exec: steerExec("remove"),
	},
	"steering.send_now": {
		kind: "steering.send_now", burst: 20, refill: 10, steerOp: "send_now",
		exec: steerExec("send_now"),
	},
	"followup.remove": {
		kind: "followup.remove", burst: 20, refill: 10, steerOp: "followup_remove",
		exec: steerExec("followup_remove"),
	},
	"followup.send_now": {
		kind: "followup.send_now", burst: 20, refill: 10, steerOp: "followup_send_now",
		exec: steerExec("followup_send_now"),
	},
	"orchestration.cancel": {
		kind: "orchestration.cancel", burst: 20, refill: 10,
		exec: simpleExec(func(a SessionActions, ctx context.Context, r OrchestrationCancelRequest) error {
			return a.CancelOrchestration(ctx, r)
		}),
	},
	"plugin.hotkey": {
		kind: "plugin.hotkey", burst: 20, refill: 10,
		exec: simpleExec(func(a SessionActions, ctx context.Context, r PluginHotkeyRequest) error {
			return a.InvokePluginHotkey(ctx, r)
		}),
	},
	"ping": {
		kind: "ping", burst: 0, refill: 0, exec: nil,
	},
}

// AllowedActionKinds returns the 18 closed action kinds sorted alphabetically.
func AllowedActionKinds() []string {
	out := make([]string, 0, len(actionKindTable))
	for k := range actionKindTable {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

type tokenBucket struct {
	tokens float64
	last   time.Time
}

type idemEntry struct {
	bodyHash  [32]byte
	done      chan struct{}
	res       AckData
	completed bool
	createdAt time.Time
}

// ActionCaller carries connection/request gate facts resolved by transport or
// route (never from untrusted body fields).
type ActionCaller struct {
	ClientID  string
	IsDriver  bool
	ReadOnly  bool
	IsHTTP    bool
	SessionID string // query ?s= on HTTP
	Live      func() bool
}

type ProcessorConfig struct {
	Clock     Clock
	Actions   SessionActions
	Broker    *InteractionBroker // optional fallback for interaction.respond
	Projector *Projector         // optional, supplies ping cutSeq
	SessionID func() string      // live SessionID()
	Metrics   *Metrics
	Logger    *log.Logger
}

// Processor executes chat.action envelopes with gates, per-kind token buckets,
// per-client action-ID idempotency, and session-scoped prompt CRID dedup.
type Processor struct {
	clock     Clock
	actions   SessionActions
	broker    *InteractionBroker
	proj      *Projector
	sessionID func() string
	metrics   *Metrics
	logger    *log.Logger

	mu        sync.Mutex // leaf lock — never held across SessionActions/Projector/Broker calls
	idem      map[string]map[string]*idemEntry
	idemOrder map[string][]string
	inflight  map[string]int
	crid      map[string]*idemEntry
	cridOrder []string
	buckets   map[string]map[string]*tokenBucket
}

func NewProcessor(cfg ProcessorConfig) *Processor {
	logger := cfg.Logger
	if logger == nil {
		logger = log.New(io.Discard, "webui/chat: ", log.LstdFlags)
	}
	return &Processor{
		clock:     clockOrReal(cfg.Clock),
		actions:   cfg.Actions,
		broker:    cfg.Broker,
		proj:      cfg.Projector,
		sessionID: cfg.SessionID,
		metrics:   cfg.Metrics,
		logger:    logger,
		idem:      make(map[string]map[string]*idemEntry),
		idemOrder: make(map[string][]string),
		inflight:  make(map[string]int),
		crid:      make(map[string]*idemEntry),
		buckets:   make(map[string]map[string]*tokenBucket),
	}
}

// ObserveRejected records a pre-Execute semaphore overflow rejection (actions_total
// only; never histogram, never idemp).
func (p *Processor) ObserveRejected(kind string) {
	p.metrics.IncAction(kind, "error")
}

// Execute runs one chat.action envelope and returns its AckData and whether an
// ack should be sent (send=false only for abandoned concurrent inflight waits).
func (p *Processor) Execute(ctx context.Context, env Envelope, caller ActionCaller) (ack AckData, send bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	start := time.Now()
	metricKind := admittedMetricKind(env)
	if metricKind != "" && p.metrics != nil {
		defer func() {
			p.metrics.ObserveAction(metricKind, ack.OK, time.Since(start))
		}()
	}
	body, shapeErr := validateEnvelopeShape(env)
	if shapeErr != nil {
		return MapError(shapeErr), true
	}
	if body.Kind == "ping" {
		return p.executePing(body), true
	}
	return p.executeMutating(ctx, env, body, caller)
}

func admittedMetricKind(env Envelope) string {
	if env.V != ProtocolVersion || env.T != TypeChatAction || !actionIDRe.MatchString(env.ID) {
		return ""
	}
	var body ActionBody
	if json.Unmarshal(env.Data, &body) != nil {
		return ""
	}
	if _, ok := actionKindTable[body.Kind]; !ok {
		return ""
	}
	return body.Kind
}

func validateEnvelopeShape(env Envelope) (ActionBody, *ActionError) {
	if env.V != ProtocolVersion {
		return ActionBody{}, NewActionError("unsupported_version", "")
	}
	if env.T != TypeChatAction {
		return ActionBody{}, NewActionError("invalid_action", "envelope type must be chat.action")
	}
	if !actionIDRe.MatchString(env.ID) {
		return ActionBody{}, NewActionError("invalid_action_id", "")
	}
	trim := bytes.TrimSpace(env.Data)
	if len(trim) == 0 || trim[0] != '{' {
		return ActionBody{}, NewActionError("bad_message", "data must be a JSON object")
	}
	var body ActionBody
	if err := json.Unmarshal(env.Data, &body); err != nil {
		return ActionBody{}, NewActionError("bad_message", "invalid ActionBody JSON")
	}
	if _, ok := actionKindTable[body.Kind]; !ok {
		return ActionBody{}, NewActionError("invalid_action", "unknown action kind")
	}
	btrim := bytes.TrimSpace(body.Body)
	if len(btrim) == 0 {
		body.Body = json.RawMessage("{}")
	} else if btrim[0] != '{' {
		return ActionBody{}, NewActionError("invalid_action", "body must be a JSON object")
	}
	if body.ClientRequestID != "" && !clientReqIDRe.MatchString(body.ClientRequestID) {
		return ActionBody{}, NewActionError("invalid_action", "invalid client_request_id format")
	}
	return body, nil
}

func (p *Processor) liveSessionID() string {
	if p.sessionID != nil {
		return p.sessionID()
	}
	if p.proj != nil {
		return p.proj.LiveSessionID()
	}
	return ""
}

func (p *Processor) executePing(body ActionBody) AckData {
	var seq uint64
	if p.proj != nil {
		seq = p.proj.CutSeq()
	}
	res := map[string]any{
		"pong":                true,
		"server_time_unix_ms": p.clock.Now().UnixMilli(),
		"session_id":          p.liveSessionID(),
		"seq":                 seq,
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body.Body, &fields); err == nil {
		if raw, ok := fields["client_time_ms"]; ok {
			t := bytes.TrimSpace(raw)
			if len(t) > 0 && (t[0] == '-' || (t[0] >= '0' && t[0] <= '9')) {
				var num json.Number
				if json.Unmarshal(t, &num) == nil {
					res["client_time_ms"] = num
				}
			}
		}
	}
	return AckData{OK: true, Result: mustMarshalJSON(res)}
}

func staleSessionActionError(live string) *ActionError {
	return &ActionError{
		Code:    "stale_session",
		Status:  409,
		Message: DefaultErrorMessage("stale_session"),
		Extra:   map[string]any{"current_session_id": live},
	}
}

func (p *Processor) checkSessionGate(kind string, rawBody json.RawMessage, caller ActionCaller) *ActionError {
	live := p.liveSessionID()
	if caller.IsHTTP && (caller.SessionID == "" || caller.SessionID != live) {
		return staleSessionActionError(live)
	}
	switch kind {
	case "session.new", "session.load":
		var r struct {
			ExpectedSessionID string `json:"expected_session_id"`
		}
		if json.Unmarshal(rawBody, &r) != nil {
			return NewActionError("invalid_action", "invalid session request body")
		}
		if r.ExpectedSessionID == "" || r.ExpectedSessionID != live {
			return staleSessionActionError(live)
		}
	case "prompt.submit":
		var r struct {
			ExpectedSessionID string `json:"expected_session_id"`
		}
		if json.Unmarshal(rawBody, &r) != nil {
			return NewActionError("invalid_action", "invalid prompt.submit body")
		}
		if r.ExpectedSessionID != "" && r.ExpectedSessionID != live {
			return staleSessionActionError(live)
		}
	}
	return nil
}

func (p *Processor) executeMutating(ctx context.Context, env Envelope, body ActionBody, caller ActionCaller) (AckData, bool) {
	// Gate 2a: connection liveness.
	if caller.Live != nil && !caller.Live() {
		return MapError(NewActionError("client_token_invalid", "")), true
	}
	// Gate 2b: session / expected_session_id.
	if err := p.checkSessionGate(body.Kind, body.Body, caller); err != nil {
		return MapError(err), true
	}
	// Gate 2c: driver + read-only.
	if caller.ReadOnly || !caller.IsDriver {
		return MapError(ErrReadOnly), true
	}
	// Gate 2d: per-kind token bucket (uncached on failure).
	if retryMS, ok := p.takeKindBucket(caller.ClientID, body.Kind); !ok {
		return failureAck("rate_limited", DefaultErrorMessage("rate_limited"), retryMS, nil), true
	}
	hash := computeBodyHash(body.Kind, body.ClientRequestID, body.Body)
	dec, entry := p.idemLookupOrReserve(caller.ClientID, env.ID, hash)
	switch dec {
	case idemConflict:
		return MapError(NewActionError("id_conflict", "")), true
	case idemInflightCap:
		return failureAck("rate_limited", DefaultErrorMessage("rate_limited"), 250, nil), true
	case idemHitCompleted:
		r := entry.res
		r.Dedup = true
		return r, true
	case idemHitInflight:
		return p.waitIdemInflight(ctx, entry)
	}

	committed := false
	defer func() {
		if !committed {
			p.finishIdem(caller.ClientID, env.ID, entry, failureAck("internal_error", DefaultErrorMessage("internal_error"), 0, nil))
		}
	}()
	res := p.runProtected(func() AckData { return p.runReserved(ctx, env.ID, body, caller) })
	p.finishIdem(caller.ClientID, env.ID, entry, res)
	committed = true
	return res, true
}

type idemDecision int

const (
	idemReserved idemDecision = iota
	idemHitCompleted
	idemHitInflight
	idemConflict
	idemInflightCap
)

func computeBodyHash(kind, crid string, rawBody json.RawMessage) [32]byte {
	var buf bytes.Buffer
	if err := json.Compact(&buf, rawBody); err != nil {
		buf.Write(rawBody)
	}
	prefix := []byte(kind + "\n" + crid + "\n")
	sumInput := make([]byte, 0, len(prefix)+buf.Len())
	sumInput = append(sumInput, prefix...)
	sumInput = append(sumInput, buf.Bytes()...)
	return sha256.Sum256(sumInput)
}

func (p *Processor) idemLookupOrReserve(clientID, id string, hash [32]byte) (idemDecision, *idemEntry) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.clock.Now()
	cm := p.idem[clientID]
	p.pruneClientIdemLocked(clientID, cm, now)
	if cm != nil {
		if e, ok := cm[id]; ok {
			if e.bodyHash != hash {
				return idemConflict, nil
			}
			if e.completed {
				return idemHitCompleted, e
			}
			return idemHitInflight, e
		}
	}
	if p.inflight[clientID] >= 32 {
		return idemInflightCap, nil
	}
	p.pruneGlobalIdemBucketsLocked(now)
	if p.idem[clientID] == nil {
		p.idem[clientID] = make(map[string]*idemEntry)
	}
	e := &idemEntry{bodyHash: hash, done: make(chan struct{}), createdAt: now}
	p.idem[clientID][id] = e
	p.inflight[clientID]++
	return idemReserved, e
}

func (p *Processor) pruneClientIdemLocked(clientID string, cm map[string]*idemEntry, now time.Time) {
	if len(cm) == 0 {
		return
	}
	changed := false
	for id, e := range cm {
		if e.completed && now.Sub(e.createdAt) > 10*time.Minute {
			delete(cm, id)
			changed = true
		}
	}
	if changed {
		order := p.idemOrder[clientID]
		kept := make([]string, 0, len(order))
		for _, id := range order {
			if e, ok := cm[id]; ok && e.completed {
				kept = append(kept, id)
			}
		}
		p.idemOrder[clientID] = kept
	}
	if len(p.idemOrder[clientID]) == 0 {
		delete(p.idemOrder, clientID)
	}
}

func (p *Processor) pruneGlobalIdemBucketsLocked(now time.Time) {
	if len(p.idem) < 256 {
		return
	}
	for cid, cm := range p.idem {
		if p.inflight[cid] > 0 {
			continue
		}
		young := false
		for _, e := range cm {
			if now.Sub(e.createdAt) <= 10*time.Minute {
				young = true
				break
			}
		}
		if !young {
			delete(p.idem, cid)
			delete(p.idemOrder, cid)
			delete(p.buckets, cid)
		}
	}
}

func (p *Processor) waitIdemInflight(ctx context.Context, e *idemEntry) (AckData, bool) {
	select {
	case <-e.done:
		if e.completed {
			r := e.res
			r.Dedup = true
			return r, true
		}
		return failureAck("rate_limited", "concurrent action was rate limited", 250, nil), true
	case <-ctx.Done():
		return AckData{}, false
	case <-p.clock.After(30 * time.Second):
		return AckData{}, false
	}
}

func (p *Processor) finishIdem(clientID, id string, e *idemEntry, res AckData) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.inflight[clientID] > 1 {
		p.inflight[clientID]--
	} else {
		delete(p.inflight, clientID)
	}
	now := p.clock.Now()
	if res.OK || (res.Code != "rate_limited" && res.Code != "command_loop_busy") {
		stored := cloneAckData(res)
		stored.Dedup = false
		e.res = stored
		e.completed = true
		e.createdAt = now
		p.idemOrder[clientID] = append(p.idemOrder[clientID], id)
		p.trimIdemOrderLocked(clientID)
	} else {
		if cur, ok := p.idem[clientID][id]; ok && cur == e {
			delete(p.idem[clientID], id)
		}
	}
	close(e.done)
}

func cloneAckData(a AckData) AckData {
	out := a
	if a.Result != nil {
		cp := make([]byte, len(a.Result))
		copy(cp, a.Result)
		out.Result = json.RawMessage(cp)
	}
	return out
}

func (p *Processor) trimIdemOrderLocked(clientID string) {
	order := p.idemOrder[clientID]
	cm := p.idem[clientID]
	for len(order) > 256 {
		oldID := order[0]
		order[0] = ""
		order = order[1:]
		if old, ok := cm[oldID]; ok && old.completed {
			delete(cm, oldID)
		}
	}
	p.idemOrder[clientID] = order
}

func (p *Processor) takeKindBucket(clientID, kind string) (retryMS int, ok bool) {
	spec, exists := actionKindTable[kind]
	if !exists || spec.burst <= 0 {
		return 0, true
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.clock.Now()
	if len(p.buckets) > 256 {
		p.pruneStaleBucketsLocked(now)
	}
	cm := p.buckets[clientID]
	if cm == nil {
		cm = make(map[string]*tokenBucket)
		p.buckets[clientID] = cm
	}
	tb := cm[kind]
	if tb == nil {
		tb = &tokenBucket{tokens: spec.burst, last: now}
		cm[kind] = tb
	}
	elapsed := now.Sub(tb.last).Seconds()
	if elapsed < 0 {
		elapsed = 0
	}
	tb.tokens = math.Min(spec.burst, tb.tokens+elapsed*spec.refill)
	tb.last = now
	if tb.tokens >= 1 {
		tb.tokens--
		return 0, true
	}
	waitSec := (1.0 - tb.tokens) / spec.refill
	ms := int(math.Ceil(waitSec * 1000))
	if ms < 1 {
		ms = 1
	}
	return ms, false
}

func (p *Processor) pruneStaleBucketsLocked(now time.Time) {
	for cid, cm := range p.buckets {
		idle := true
		for _, tb := range cm {
			if now.Sub(tb.last) <= 10*time.Minute {
				idle = false
				break
			}
		}
		if idle {
			delete(p.buckets, cid)
		}
	}
}

func (p *Processor) runProtected(fn func() AckData) (res AckData) {
	defer func() {
		if r := recover(); r != nil {
			p.logger.Printf("panic in chat.action: %v\n%s", r, debug.Stack())
			res = failureAck("internal_error", DefaultErrorMessage("internal_error"), 0, nil)
		}
	}()
	return fn()
}

func (p *Processor) runReserved(ctx context.Context, actionID string, body ActionBody, caller ActionCaller) AckData {
	if caller.Live != nil && !caller.Live() {
		return MapError(NewActionError("client_token_invalid", ""))
	}
	sctx := WithActionResultSink(ctx)
	sctx = WithActionID(sctx, actionID)
	sctx = WithBrokerCaller(sctx, BrokerCaller{ClientID: caller.ClientID, IsDriver: caller.IsDriver, ReadOnly: caller.ReadOnly})
	sctx = WithClientRequestID(sctx, body.ClientRequestID)
	call := func() AckData { return p.invokeKind(sctx, body.Kind, body.Body) }
	if body.Kind == "prompt.submit" && body.ClientRequestID != "" {
		return p.runWithCRID(sctx, body.ClientRequestID, call)
	}
	return call()
}

func (p *Processor) invokeKind(ctx context.Context, kind string, rawBody json.RawMessage) AckData {
	spec := actionKindTable[kind]
	if kind == "interaction.respond" && p.actions == nil && p.broker != nil {
		return p.invokeBrokerRespond(ctx, rawBody)
	}
	if p.actions == nil || spec.exec == nil {
		return failureAck("internal_error", DefaultErrorMessage("internal_error"), 0, nil)
	}
	if err := spec.exec(p.actions, ctx, rawBody); err != nil {
		return MapError(err)
	}
	if v, ok := ActionResultFromContext(ctx); ok {
		if raw, err := json.Marshal(v); err == nil {
			return AckData{OK: true, Result: json.RawMessage(raw)}
		}
	}
	return AckData{OK: true, Result: jsonRawObjectEmpty()}
}

func (p *Processor) invokeBrokerRespond(ctx context.Context, rawBody json.RawMessage) AckData {
	var req InteractionResponse
	if err := decodeKindBody(rawBody, &req); err != nil {
		return MapError(err)
	}
	caller := BrokerCallerFromContext(ctx)
	status, err := p.broker.RespondFor(caller, responseFromInteraction(req))
	if err != nil {
		return MapError(err)
	}
	_ = status
	resMap := p.broker.LastActionResult(req.RequestID)
	SetActionResult(ctx, resMap)
	return AckData{OK: true, Result: mustMarshalJSON(resMap)}
}

func responseFromInteraction(r InteractionResponse) Response {
	return Response(r)
}

func (p *Processor) runWithCRID(ctx context.Context, crid string, fn func() AckData) AckData {
	key := p.liveSessionID() + "\x00" + crid
	now := p.clock.Now()

	p.mu.Lock()
	p.pruneCRIDLocked(now)
	if ce, ok := p.crid[key]; ok {
		p.mu.Unlock()
		return p.waitCRID(ctx, ce)
	}
	ce := &idemEntry{done: make(chan struct{}), createdAt: now}
	p.crid[key] = ce
	p.mu.Unlock()

	// Run under runProtected so a panicking SubmitPrompt never leaves an
	// unclosed crid inflight entry behind in p.crid.
	res := p.runProtected(fn)

	p.mu.Lock()
	ce.res = cloneAckData(res)
	ce.res.Dedup = false
	if res.OK {
		ce.completed = true
		ce.createdAt = p.clock.Now()
		p.cridOrder = append(p.cridOrder, key)
	} else {
		if cur, ok := p.crid[key]; ok && cur == ce {
			delete(p.crid, key)
		}
	}
	p.trimCRIDOrderLocked()
	close(ce.done)
	p.mu.Unlock()
	return res
}

func (p *Processor) waitCRID(ctx context.Context, ce *idemEntry) AckData {
	select {
	case <-ce.done:
		r := ce.res
		r.Dedup = true
		return r
	case <-ctx.Done():
		return failureAck("command_loop_busy", "prompt submission cancelled", 0, nil)
	case <-p.clock.After(10 * time.Second):
		return failureAck("command_loop_busy", "prompt submission timed out", 0, nil)
	}
}

func (p *Processor) pruneCRIDLocked(now time.Time) {
	for key, ce := range p.crid {
		if ce.completed && now.Sub(ce.createdAt) > 10*time.Minute {
			delete(p.crid, key)
		}
	}
	p.trimCRIDOrderLocked()
}

func (p *Processor) trimCRIDOrderLocked() {
	// Compact keys no longer pointing at completed map entries.
	kept := make([]string, 0, len(p.cridOrder))
	for _, key := range p.cridOrder {
		if ce, ok := p.crid[key]; ok && ce.completed {
			kept = append(kept, key)
		}
	}
	for len(kept) > 512 {
		oldKey := kept[0]
		kept = kept[1:]
		if ce, ok := p.crid[oldKey]; ok && ce.completed {
			delete(p.crid, oldKey)
		}
	}
	p.cridOrder = kept
}
