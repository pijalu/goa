package chat

import (
	"context"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

type ResponseStatus string

const (
	StatusAnswered  ResponseStatus = "answered"
	StatusCancelled ResponseStatus = "cancelled"
)

// OriginOrphanTTL is continuous client-absence duration after which a still-
// pending ScopeClient interaction promotes to ScopeSession (60 seconds).
const OriginOrphanTTL = 60 * time.Second

const (
	resolvedTombstoneTTL   = 60 * time.Second
	maxPendingInteractions = 256
	maxTombstones          = 1024
)

type Response struct {
	RequestID       string
	Action          string // select|submit_text|confirm|confirm_multi|toggle|done|add|delete|edit|move_up|move_down|cancel
	Value           string
	Text            string
	ActionID        string
	SelectedIDs     []string
	ExpectedVersion int64 // optional pre-check: >0 and != entry.Version returns ErrStaleVersion (0 skips)
}

// Outcome is recorded on the entry at transition time and safe to read after
// Done() closes (or via Handle.Outcome()). Silent=true means no user callback
// should run (supersede / cross-surface silent resolution).
type Outcome struct {
	Status      ResponseStatus
	Reason      string
	Value       string
	Text        string
	ActionID    string
	SelectedIDs []string
	Silent      bool
	// Open is true on non-closing selector emits (entry remains pending and
	// Done() remains open); terminal outcomes have Open=false.
	Open bool
}

type Broker interface {
	Open(ctx context.Context, view InteractionView, target Target) (Handle, error)
	Update(requestID string, fn func(*InteractionView)) error
	Respond(resp Response) (ResponseStatus, error)
	ResolveSilently(requestID, reason string) bool
	CancelScope(scopeID, reason string)
	Pending() []InteractionView
	Close(reason string)
}

type Handle interface {
	RequestID() string
	Done() <-chan struct{}
	Outcome() Outcome
	UpdateView(fn func(*InteractionView)) error
}

type BrokerConfig struct {
	Clock          Clock
	Outputs        OpPublisher
	Runner         CommandLoopRunner
	PolicyFactory  SelectorPolicyFactory
	HasLiveClient  func(clientID string) bool
	OnOpenOverflow func(message string)
}

type brokerEntry struct {
	ctx    context.Context
	view   InteractionView
	target Target
	scope  Scope
	policy SelectorPolicy
	order  uint64

	done     chan struct{}
	doneOnce sync.Once
	outcome  atomic.Pointer[Outcome]
	cb       func(Outcome)

	lastResult  map[string]any
	orphanSince time.Time
}

type tombstone struct {
	expired bool
	reason  string
	at      time.Time
	result  map[string]any
}

type brokerHandle struct {
	b     *InteractionBroker
	reqID string
	e     *brokerEntry
}

func (h *brokerHandle) RequestID() string     { return h.reqID }
func (h *brokerHandle) Done() <-chan struct{} { return h.e.done }
func (h *brokerHandle) Outcome() Outcome {
	if p := h.e.outcome.Load(); p != nil {
		return cloneOutcome(*p)
	}
	return Outcome{}
}

func (h *brokerHandle) UpdateView(fn func(*InteractionView)) error {
	return h.b.Update(h.reqID, fn)
}

type callbackTask struct {
	cb func(Outcome)
	oc Outcome
}

type brokerPost struct {
	ops       []Op
	closeDone []*brokerEntry
	callbacks []callbackTask
}

func (p *brokerPost) append(other brokerPost) {
	p.ops = append(p.ops, other.ops...)
	p.closeDone = append(p.closeDone, other.closeDone...)
	p.callbacks = append(p.callbacks, other.callbacks...)
}

type closeSpec struct {
	outcome      Outcome
	wireReason   string
	wireValue    string
	answeredBy   string
	restoreDraft bool
	result       map[string]any
	expired      bool
}

// InteractionBroker is the concrete lifecycle manager behind Broker. It also
// exposes RespondFor, SupersedeScope, Sweep, UpdateWithMode and OnOutcome to
// concrete callers (chatActions, coordinator, server).
type InteractionBroker struct {
	mu             sync.Mutex
	clock          Clock
	outputs        OpPublisher
	runner         CommandLoopRunner
	policyFactory  SelectorPolicyFactory
	hasLiveClient  func(clientID string) bool
	onOpenOverflow func(message string)

	pending    map[string]*brokerEntry
	tombstones map[string]tombstone
	tombOrder  []string
	nextOrder  uint64
	closed     bool
}

var _ Broker = (*InteractionBroker)(nil)

func NewBroker(cfg BrokerConfig) *InteractionBroker {
	return &InteractionBroker{
		clock:          clockOrReal(cfg.Clock),
		outputs:        cfg.Outputs,
		runner:         cfg.Runner,
		policyFactory:  cfg.PolicyFactory,
		hasLiveClient:  cfg.HasLiveClient,
		onOpenOverflow: cfg.OnOpenOverflow,
		pending:        make(map[string]*brokerEntry),
		tombstones:     make(map[string]tombstone),
	}
}

func (b *InteractionBroker) resolvePolicy(view InteractionView) SelectorPolicy {
	return policyForView(b.policyFactory, view)
}

func (b *InteractionBroker) emitOps(ops []Op) {
	if len(ops) > 0 && b.outputs != nil {
		b.outputs.Emit(ops)
	}
}

func (b *InteractionBroker) applyRunner(fn func()) {
	if b.runner != nil {
		b.runner.Apply(fn)
		return
	}
	fn()
}

func runCallbackSafely(cb func(Outcome), oc Outcome) {
	if cb == nil {
		return
	}
	defer func() { _ = recover() }()
	cb(oc)
}

// runPost executes ONLY after broker.mu is released: emit ops, close done
// channels (unblocking waiters), then schedule callbacks via runner.Apply.
func (b *InteractionBroker) runPost(post brokerPost) {
	b.emitOps(post.ops)
	for _, e := range post.closeDone {
		e.doneOnce.Do(func() { close(e.done) })
	}
	for _, task := range post.callbacks {
		if task.cb == nil {
			continue
		}
		cb, oc := task.cb, cloneOutcome(task.oc)
		b.applyRunner(func() { runCallbackSafely(cb, oc) })
	}
}

func (b *InteractionBroker) commitCloseLocked(e *brokerEntry, spec closeSpec) brokerPost {
	oc := spec.outcome
	oc.SelectedIDs = cloneSlice(oc.SelectedIDs)
	if oc.Reason == "" {
		oc.Reason = spec.wireReason
	}
	ocCopy := oc
	e.outcome.Store(&ocCopy)
	delete(b.pending, e.view.RequestID)

	result := spec.result
	if result == nil {
		result = map[string]any{"resolved": true, "request_id": e.view.RequestID}
	}
	e.lastResult = result
	b.addTombstoneLocked(e.view.RequestID, tombstone{
		expired: spec.expired,
		reason:  spec.wireReason,
		at:      b.clock.Now(),
		result:  result,
	})

	payload := struct {
		RequestID    string `json:"request_id"`
		Reason       string `json:"reason"`
		AnsweredBy   string `json:"answered_by,omitempty"`
		Value        string `json:"value,omitempty"`
		RestoreDraft bool   `json:"restore_draft,omitempty"`
	}{
		RequestID:    e.view.RequestID,
		Reason:       spec.wireReason,
		AnsweredBy:   spec.answeredBy,
		Value:        spec.wireValue,
		RestoreDraft: spec.restoreDraft,
	}
	post := brokerPost{
		ops:       []Op{buildInteractionOp(OpInteractionResolved, payload)},
		closeDone: []*brokerEntry{e},
	}
	if !oc.Silent && e.cb != nil {
		post.callbacks = append(post.callbacks, callbackTask{cb: e.cb, oc: ocCopy})
	}
	return post
}

func (b *InteractionBroker) commitTimeoutLocked(e *brokerEntry) brokerPost {
	return b.commitCloseLocked(e, closeSpec{
		outcome:    Outcome{Status: StatusCancelled, Reason: "timeout"},
		wireReason: "timeout",
		expired:    true,
		result:     map[string]any{"resolved": false},
	})
}

// Open registers a pending interaction and emits untargeted interaction.requested.
func (b *InteractionBroker) Open(ctx context.Context, view InteractionView, target Target) (Handle, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	b.sweep()

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, NewActionError("session_ended", DefaultErrorMessage("session_ended"))
	}
	if len(b.pending) >= maxPendingInteractions {
		onOverflow := b.onOpenOverflow
		b.mu.Unlock()
		if onOverflow != nil {
			onOverflow("too many pending interactions")
		}
		return nil, ErrTooManyInteractions
	}
	if target.Scope == ScopeClient && !validClientID(target.ClientID) {
		b.mu.Unlock()
		return nil, NewActionError("validation_error", "target ClientID must match ci_<32 hex> for ScopeClient")
	}

	v, scope := normalizeOpenView(view, target, b.clock.Now())
	if v.RequestID == "" {
		v.RequestID = b.mintRequestIDLocked()
	} else if _, exists := b.pending[v.RequestID]; exists {
		b.mu.Unlock()
		return nil, NewActionError("invalid_action", "request_id already pending")
	}

	e := &brokerEntry{
		ctx:    ctx,
		view:   v,
		target: target,
		scope:  scope,
		order:  b.nextOrder,
		done:   make(chan struct{}),
		cb:     outcomeCallbackFromContext(ctx),
	}
	b.nextOrder++
	e.policy = b.resolvePolicy(v)
	b.pending[v.RequestID] = e
	h := &brokerHandle{b: b, reqID: v.RequestID, e: e}
	b.mu.Unlock()

	reqOp := buildInteractionOp(OpInteractionRequested, struct {
		Interaction InteractionView `json:"interaction"`
	}{Interaction: v.DeepCopy()})
	b.emitOps([]Op{reqOp})

	if ctx.Done() != nil {
		go b.watchEntryContext(v.RequestID, ctx, e.done)
	}
	return h, nil
}

func normalizeOpenView(view InteractionView, target Target, now time.Time) (InteractionView, Scope) {
	v := view.DeepCopy()
	if v.Version < 1 {
		v.Version = 1
	}
	v.ServerTimeUnixMS = now.UnixMilli()
	if target.Scope == ScopeClient {
		v.Scope = ScopeNameClient
		v.OriginClientID = target.ClientID
		return v, ScopeClient
	}
	v.Scope = ScopeNameSession
	return v, ScopeSession
}

func (b *InteractionBroker) mintRequestIDLocked() string {
	for {
		id := newRequestID()
		if _, exists := b.pending[id]; !exists {
			return id
		}
	}
}

func (b *InteractionBroker) watchEntryContext(requestID string, ctx context.Context, done <-chan struct{}) {
	select {
	case <-ctx.Done():
		b.expirePending(requestID)
	case <-done:
	}
}

// expirePending transitions a still-pending entry due to context cancellation
// with an expired tombstone (idempotent against concurrent answers).
func (b *InteractionBroker) expirePending(requestID string) {
	b.mu.Lock()
	e, ok := b.pending[requestID]
	if !ok {
		b.mu.Unlock()
		return
	}
	post := b.commitTimeoutLocked(e)
	b.mu.Unlock()
	b.runPost(post)
}

func (b *InteractionBroker) expireDeadlineEntries() {
	b.mu.Lock()
	now := b.clock.Now()
	entries := b.sortedPendingLocked()
	var post brokerPost
	for _, e := range entries {
		if b.pending[e.view.RequestID] != e {
			continue
		}
		if e.view.DeadlineUnixMS > 0 && now.UnixMilli() >= e.view.DeadlineUnixMS {
			post.append(b.commitTimeoutLocked(e))
		}
	}
	b.mu.Unlock()
	b.runPost(post)
}

func (b *InteractionBroker) sortedPendingLocked() []*brokerEntry {
	out := make([]*brokerEntry, 0, len(b.pending))
	for _, e := range b.pending {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].order < out[j].order })
	return out
}

// Update applies fn to a copy of the current view with optimistic version check
// (fn runs outside broker.mu) and emits interaction.updated with bumped version.
func (b *InteractionBroker) Update(requestID string, fn func(*InteractionView)) error {
	return b.UpdateWithMode(requestID, "update", fn)
}

// UpdateWithMode is like Update but sets interaction.updated `mode` ("set" or
// "update"; empty defaults to "update").
func (b *InteractionBroker) UpdateWithMode(requestID, mode string, fn func(*InteractionView)) error {
	if fn == nil {
		return ErrInvalidResponse
	}
	b.sweep()
	for attempt := 0; attempt < 32; attempt++ {
		b.mu.Lock()
		e, ok := b.pending[requestID]
		if !ok {
			b.mu.Unlock()
			return ErrInteractionNotFound
		}
		base := e.view.DeepCopy()
		seenVersion := e.view.Version
		b.mu.Unlock()

		fn(&base)

		b.mu.Lock()
		cur, stillOK := b.pending[requestID]
		if !stillOK {
			b.mu.Unlock()
			return ErrInteractionNotFound
		}
		if cur.view.Version != seenVersion {
			b.mu.Unlock()
			continue
		}
		v := base.DeepCopy()
		v.RequestID = requestID
		v.Version = cur.view.Version + 1
		v.Scope = cur.view.Scope
		v.OriginClientID = cur.view.OriginClientID
		v.ServerTimeUnixMS = b.clock.Now().UnixMilli()
		cur.view = v
		cur.policy = b.resolvePolicy(v)
		payload := struct {
			Interaction InteractionView `json:"interaction"`
			Mode        string          `json:"mode,omitempty"`
		}{Interaction: v.DeepCopy()}
		payload.Mode = "update"
		if mode == "set" {
			payload.Mode = "set"
		}
		b.mu.Unlock()

		b.emitOps([]Op{buildInteractionOp(OpInteractionUpdated, payload)})
		return nil
	}
	return NewActionError("stale_version", DefaultErrorMessage("stale_version"))
}

func (b *InteractionBroker) Pending() []InteractionView {
	b.sweep()
	b.mu.Lock()
	defer b.mu.Unlock()
	entries := b.sortedPendingLocked()
	out := make([]InteractionView, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.view.DeepCopy())
	}
	return out
}

func (b *InteractionBroker) Respond(resp Response) (ResponseStatus, error) {
	return b.respond(BrokerCaller{}, true, resp)
}

func (b *InteractionBroker) RespondFor(caller BrokerCaller, resp Response) (ResponseStatus, error) {
	return b.respond(caller, false, resp)
}

func (b *InteractionBroker) respond(caller BrokerCaller, trusted bool, resp Response) (ResponseStatus, error) {
	b.expireDeadlineEntries()
	b.mu.Lock()
	status, post, err := b.respondLocked(caller, trusted, resp)
	b.mu.Unlock()
	b.runPost(post)
	return status, err
}

// respondLocked enforces the exact 7-step gate order under b.mu (§9.4).
func (b *InteractionBroker) respondLocked(caller BrokerCaller, trusted bool, resp Response) (ResponseStatus, brokerPost, error) {
	// (1) pending existence / tombstone / deadline / ctx expiry.
	e, post1, err := b.gate1EntryLocked(resp.RequestID, b.clock.Now())
	if err != nil {
		return "", post1, err
	}
	// (2)-(4) caller read-only, driver, ScopeClient identity.
	if err := checkCallerGates(caller, trusted, e); err != nil {
		return "", brokerPost{}, err
	}
	// (5) expected version pre-check (non-resolving).
	if resp.ExpectedVersion > 0 && resp.ExpectedVersion != e.view.Version {
		return "", brokerPost{}, ErrStaleVersion
	}
	// (6) per-kind validation (non-closing on failure).
	va, err := validateInteractionAction(e, resp)
	if err != nil {
		return "", brokerPost{}, err
	}
	// (7) commit transition (or non-closing emit) under lock.
	status, post := b.commitValidatedRespondLocked(e, va, caller)
	return status, post, nil
}

func (b *InteractionBroker) gate1EntryLocked(requestID string, now time.Time) (*brokerEntry, brokerPost, error) {
	e, ok := b.pending[requestID]
	if !ok {
		return nil, brokerPost{}, b.tombstoneErrorLocked(requestID, now)
	}
	if e.view.DeadlineUnixMS > 0 && now.UnixMilli() >= e.view.DeadlineUnixMS ||
		(e.ctx != nil && e.ctx.Err() != nil) {
		return nil, b.commitTimeoutLocked(e), ErrInteractionExpired
	}
	return e, brokerPost{}, nil
}

func (b *InteractionBroker) commitValidatedRespondLocked(e *brokerEntry, va *validatedAction, caller BrokerCaller) (ResponseStatus, brokerPost) {
	if !va.closing {
		e.lastResult = va.result
		post := brokerPost{}
		if e.cb != nil {
			oc := va.outcome
			oc.Open = true
			post.callbacks = append(post.callbacks, callbackTask{cb: e.cb, oc: oc})
		}
		return va.status, post
	}
	wireValue := ""
	if va.action == "select" && !e.view.Sensitive {
		wireValue = va.outcome.Value
	}
	post := b.commitCloseLocked(e, closeSpec{
		outcome:      va.outcome,
		wireReason:   va.wireReason,
		wireValue:    wireValue,
		answeredBy:   caller.ClientID,
		restoreDraft: va.restoreDraft,
		result:       map[string]any{"resolved": true, "request_id": e.view.RequestID},
		expired:      false,
	})
	return va.status, post
}

func checkCallerGates(caller BrokerCaller, trusted bool, e *brokerEntry) error {
	if trusted {
		return nil
	}
	if caller.ReadOnly {
		return ErrReadOnly
	}
	if !caller.IsDriver {
		return ErrReadOnly
	}
	if e.view.Scope == ScopeNameClient {
		if caller.ClientID == "" || caller.ClientID != e.view.OriginClientID {
			return ErrForbiddenInteraction
		}
	}
	return nil
}

func (b *InteractionBroker) tombstoneErrorLocked(requestID string, now time.Time) error {
	t, ok := b.lookupTombstoneLocked(requestID, now)
	if !ok {
		return ErrInteractionNotFound
	}
	if t.expired {
		return ErrInteractionExpired
	}
	return ErrInteractionResolved
}

// LastActionResult returns the ack result map recorded by the most recent
// Respond/RespondFor on requestID (works for both still-open and closed entries).
func (b *InteractionBroker) LastActionResult(requestID string) map[string]any {
	b.mu.Lock()
	defer b.mu.Unlock()
	if e, ok := b.pending[requestID]; ok && e.lastResult != nil {
		return cloneAnyMap(e.lastResult)
	}
	if t, ok := b.tombstones[requestID]; ok && t.result != nil {
		return cloneAnyMap(t.result)
	}
	return map[string]any{"resolved": true, "request_id": requestID}
}

// OnOutcome registers (or replaces) the outcome callback for a pending entry.
// Callbacks always run outside broker.mu via Runner.Apply (or inline when Runner
// is nil), at most once per closing transition (and per non-closing selector emit
// with Open=true). Setting nil disables broker-side callbacks.
func (b *InteractionBroker) OnOutcome(requestID string, fn func(Outcome)) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	e, ok := b.pending[requestID]
	if !ok {
		return false
	}
	e.cb = fn
	return true
}

// SetOutcomeCallback sets fn on a Handle created by this broker.
func SetOutcomeCallback(h Handle, fn func(Outcome)) bool {
	bh, ok := h.(*brokerHandle)
	if !ok || bh.b == nil {
		return false
	}
	return bh.b.OnOutcome(bh.reqID, fn)
}

type outcomeCallbackCtxKey struct{}

func WithOutcomeCallback(ctx context.Context, fn func(Outcome)) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, outcomeCallbackCtxKey{}, fn)
}

func outcomeCallbackFromContext(ctx context.Context) func(Outcome) {
	if ctx == nil {
		return nil
	}
	fn, _ := ctx.Value(outcomeCallbackCtxKey{}).(func(Outcome))
	return fn
}

func (b *InteractionBroker) ResolveSilently(requestID, reason string) bool {
	if reason == "" {
		reason = "resolved_elsewhere"
	}
	wireReason := normalizeResolvedWireReason(reason, "resolved_elsewhere")
	b.mu.Lock()
	e, ok := b.pending[requestID]
	if !ok {
		b.mu.Unlock()
		return false
	}
	post := b.commitCloseLocked(e, closeSpec{
		outcome:    Outcome{Status: StatusCancelled, Reason: reason, Silent: true},
		wireReason: wireReason,
		expired:    false,
		result:     map[string]any{"resolved": false},
	})
	b.mu.Unlock()
	b.runPost(post)
	return true
}

func (b *InteractionBroker) SupersedeScope(scopeID string) int {
	b.mu.Lock()
	entries := b.matchingScopeLocked(scopeID)
	var post brokerPost
	for _, e := range entries {
		if b.pending[e.view.RequestID] != e {
			continue
		}
		post.append(b.commitCloseLocked(e, closeSpec{
			outcome:      Outcome{Status: StatusCancelled, Reason: "superseded", Silent: true},
			wireReason:   "superseded",
			restoreDraft: e.view.Kind == "composer_prompt",
			expired:      false,
			result:       map[string]any{"resolved": false},
		}))
	}
	n := len(post.closeDone)
	b.mu.Unlock()
	b.runPost(post)
	return n
}

func (b *InteractionBroker) CancelScope(scopeID, reason string) {
	if reason == "" {
		reason = "cancelled"
	}
	wireReason := normalizeResolvedWireReason(reason, "cancelled")
	silent := reason == "superseded"
	b.mu.Lock()
	entries := b.matchingScopeLocked(scopeID)
	var post brokerPost
	for _, e := range entries {
		if b.pending[e.view.RequestID] != e {
			continue
		}
		post.append(b.commitCloseLocked(e, closeSpec{
			outcome:    Outcome{Status: StatusCancelled, Reason: reason, Silent: silent},
			wireReason: wireReason,
			expired:    false,
			result:     map[string]any{"resolved": false},
		}))
	}
	b.mu.Unlock()
	b.runPost(post)
}

func (b *InteractionBroker) Close(reason string) {
	if reason == "" {
		reason = "shutdown"
	}
	wireReason := normalizeResolvedWireReason(reason, "shutdown")
	b.mu.Lock()
	entries := b.sortedPendingLocked()
	b.closed = true
	var post brokerPost
	for _, e := range entries {
		if b.pending[e.view.RequestID] != e {
			continue
		}
		post.append(b.commitCloseLocked(e, closeSpec{
			outcome:    Outcome{Status: StatusCancelled, Reason: reason},
			wireReason: wireReason,
			expired:    false,
			result:     map[string]any{"resolved": false},
		}))
	}
	b.mu.Unlock()
	b.runPost(post)
}

func (b *InteractionBroker) matchingScopeLocked(scopeID string) []*brokerEntry {
	if scopeID == "" {
		return nil
	}
	out := make([]*brokerEntry, 0)
	for _, e := range b.sortedPendingLocked() {
		if entryMatchesScope(e, scopeID) {
			out = append(out, e)
		}
	}
	return out
}

func entryMatchesScope(e *brokerEntry, scopeID string) bool {
	if scopeID == "*" {
		return true
	}
	if scopeID == "" {
		return false
	}
	for _, key := range entryScopeKeys(e) {
		if key != "" && key == scopeID {
			return true
		}
	}
	return false
}

func entryScopeKeys(e *brokerEntry) []string {
	keys := []string{e.view.RequestID, e.view.Scope}
	if e.view.OriginClientID != "" {
		keys = append(keys, e.view.OriginClientID, "client:"+e.view.OriginClientID)
	}
	return append(keys,
		e.target.ClientID, e.view.PluginID, e.view.Variant, e.view.ToolCallID)
}

func normalizeResolvedWireReason(reason, fallback string) string {
	switch reason {
	case "answered", "cancelled", "skipped", "timeout", "superseded", "shutdown", "resolved_elsewhere", "session_changed":
		return reason
	}
	return fallback
}

func (b *InteractionBroker) addTombstoneLocked(id string, t tombstone) {
	if _, exists := b.tombstones[id]; !exists {
		b.tombOrder = append(b.tombOrder, id)
	}
	b.tombstones[id] = t
	b.pruneTombstonesLocked(b.clock.Now())
}

func (b *InteractionBroker) pruneTombstonesLocked(now time.Time) {
	// Drop TTL-expired tombstones.
	for id, t := range b.tombstones {
		if now.Sub(t.at) > resolvedTombstoneTTL {
			delete(b.tombstones, id)
		}
	}
	// Compact order and enforce FIFO cap of 1024.
	kept := make([]string, 0, len(b.tombOrder))
	seen := make(map[string]bool, len(b.tombOrder))
	for _, id := range b.tombOrder {
		if _, ok := b.tombstones[id]; ok && !seen[id] {
			seen[id] = true
			kept = append(kept, id)
		}
	}
	for len(kept) > maxTombstones {
		old := kept[0]
		kept = kept[1:]
		delete(b.tombstones, old)
	}
	b.tombOrder = kept
}

func (b *InteractionBroker) lookupTombstoneLocked(id string, now time.Time) (tombstone, bool) {
	t, ok := b.tombstones[id]
	if !ok {
		return tombstone{}, false
	}
	if now.Sub(t.at) > resolvedTombstoneTTL {
		delete(b.tombstones, id)
		return tombstone{}, false
	}
	return t, true
}

// Sweep runs orphan promotion and deadline expiry. HasLiveClient is always
// evaluated outside broker.mu so projector.mu and broker.mu never nest.
func (b *InteractionBroker) Sweep() {
	b.expireDeadlineEntries()
	b.sweepOrphans()
}

func (b *InteractionBroker) sweep() {
	b.expireDeadlineEntries()
	b.sweepOrphans()
}

func (b *InteractionBroker) sweepOrphans() {
	if b.hasLiveClient == nil {
		return
	}
	// Phase 1: snapshot distinct origin client IDs under b.mu, then release.
	b.mu.Lock()
	cids := b.unpromotedOriginClientIDsLocked()
	b.mu.Unlock()
	if len(cids) == 0 {
		return
	}

	// Phase 2: evaluate HasLiveClient outside broker.mu (locks released).
	live := make(map[string]bool, len(cids))
	for _, cid := range cids {
		live[cid] = b.hasLiveClient(cid)
	}

	// Phase 3: apply continuous-absence tracking and promotions under b.mu.
	b.mu.Lock()
	now := b.clock.Now()
	entries := b.sortedPendingLocked()
	var ops []Op
	for _, e := range entries {
		if b.promoteIfOrphanLocked(e, live, now) {
			ops = append(ops, buildInteractionOp(OpInteractionUpdated, struct {
				Interaction InteractionView `json:"interaction"`
				Mode        string          `json:"mode,omitempty"`
			}{e.view.DeepCopy(), "update"}))
		}
	}
	b.mu.Unlock()
	b.emitOps(ops)
}

func (b *InteractionBroker) unpromotedOriginClientIDsLocked() []string {
	cidSet := make(map[string]bool)
	for _, e := range b.pending {
		if e.view.Scope == ScopeNameClient && e.view.OriginClientID != "" {
			cidSet[e.view.OriginClientID] = true
		}
	}
	cids := make([]string, 0, len(cidSet))
	for cid := range cidSet {
		cids = append(cids, cid)
	}
	return cids
}

func (b *InteractionBroker) promoteIfOrphanLocked(e *brokerEntry, live map[string]bool, now time.Time) bool {
	if b.pending[e.view.RequestID] != e || e.view.Scope != ScopeNameClient || e.view.OriginClientID == "" {
		return false
	}
	if live[e.view.OriginClientID] {
		e.orphanSince = time.Time{}
		return false
	}
	if e.orphanSince.IsZero() {
		e.orphanSince = now
		return false
	}
	if now.Sub(e.orphanSince) < OriginOrphanTTL {
		return false
	}
	b.promoteEntryLocked(e, now)
	return true
}

func (b *InteractionBroker) promoteEntryLocked(e *brokerEntry, now time.Time) {
	e.view.Scope = ScopeNameSession
	e.scope = ScopeSession
	e.view.Version++
	e.view.ServerTimeUnixMS = now.UnixMilli()
	e.orphanSince = time.Time{}
	e.policy = b.resolvePolicy(e.view)
}

func cloneOutcome(o Outcome) Outcome {
	c := o
	c.SelectedIDs = cloneSlice(o.SelectedIDs)
	return c
}

func cloneAnyMap(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
