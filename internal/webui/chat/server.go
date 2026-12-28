package chat

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// Options configures a chat Server (§9.8). Only stdlib + gorilla types cross
// this boundary; all host behavior comes through port interfaces.
type Options struct {
	Hub                HubBridge
	Actions            SessionActions
	Projector          *Projector
	Broker             Broker
	Clock              Clock
	Logger             *log.Logger
	SessionID          func() string
	KnownSession       func(string) bool
	ProjectRoot        string
	ServerReadOnly     bool
	ImageStore         ImageStore
	Catalog            SessionCatalog
	SnapshotBranches   func(ctx context.Context) []BranchNode
	Runner             CommandLoopRunner
	OnFirstClient      func() error
	RequireAuth        bool
	TrustedProxyHost   string
	Theme              func() ThemePayload
	HelloTimeout       time.Duration
	WriteTimeout       time.Duration
	PingInterval       time.Duration
	MaxQueueBytes      int
	MaxQueueItems      int
	EventLogMaxEntries int
	EventLogMaxBytes   int
}

// RotationSeed is the commandLoop-built baseline view for a session rotation
// (spec §9.9 Step A). Items holds the full retained list; wire snapshot is cut
// to historyTailLimit at marshal time.
type RotationSeed struct {
	Items           []ChatItem
	Status          StatusView
	Model           ModelView
	AvailableModels []ModelOption
	Tools           []ToolOption
	ThinkingLevels  []string
	Mode            string
	Autonomy        string
	Major           string
	AutonomyLevel   string
	Majors          []MajorOption
	ActiveGoal      *GoalCard
	Steering        []SteeringItem
	Followups       []SteeringItem
	SteerTargets    []AgentInfo
	Sessions        []SessionEntryMeta
	Branches        []BranchNode
	PluginHotkeys   []string
	PluginSegments  []PluginSegmentView
	Theme           ThemePayload
	Spinner         *SpinnerView
}

// Server is the chat connection and route server. It satisfies webui's
// ChatSurface structurally and implements AttachmentResolver and MetricsSource.
type Server struct {
	opts      Options
	proj      *Projector
	broker    Broker
	hubBridge HubBridge
	clock     Clock
	logger    *log.Logger
	metrics   *Metrics
	processor *Processor
	upgrader  websocket.Upgrader

	table            []chatRoute
	projectRoot      string
	imageStoreDir    string
	trustedProxyHost string
	helloTimeout     time.Duration
	writeTimeout     time.Duration
	maxQueueBytes    int
	maxQueueItems    int

	// Owned by proj.mu (same lock instance as projector.mu).
	conns  map[*chatConn]struct{}
	tokens map[string]*chatConn

	liveConns          atomic.Int64
	liveDrivers        atomic.Int64
	statusReadOnlyFlag atomic.Bool
	sessionGen         atomic.Uint64
	closing            atomic.Bool
	stopCh             chan struct{}

	hubRotCh      chan struct{}
	hubRotPending atomic.Bool

	// Retryable activation gate (leaf lock — never nested with other locks).
	actMu            sync.Mutex
	activated        bool
	activateInFlight chan struct{}
	activateErr      error

	// Global HTTP bucket + per-IP/per-clientID token buckets (one leaf lock).
	ipRateMu       sync.Mutex
	httpTokens     float64
	httpLastRefill time.Time
	ipRates        map[string]*tokenBucket
	uploadRates    map[string]*tokenBucket

	completionSem     chan struct{}
	sessionPreviewSem chan struct{}
	wsWorkers         chan struct{}
	resyncWorkers     chan struct{}

	// Attachment registry (leaf lock attMu — never nests with any lock).
	attMu            sync.Mutex
	attachments      map[string]attachmentEntry
	pathToRef        map[string]string
	attJanitorCursor int

	// Pager snapshot cache (leaf lock pagerMu).
	pagerMu    sync.Mutex
	pagerSnaps map[string]pagerSnapEntry
	pagerSeq   uint64

	hooksMu    sync.RWMutex
	seedFn     func() RotationSeed
	rotateHint atomic.Pointer[string]

	// ksMu guards opts.KnownSession reads and SetKnownSession replacement.
	ksMu sync.RWMutex
}

var (
	errActivationTimeout = errors.New("chat first-client activation timed out")
)

// NewServer validates required ports, canonicalizes roots, wires the projector
// fanout/metrics/status hooks, builds the explicit route table (never ServeMux),
// and starts pump/janitor goroutines bound to s.stopCh.
func NewServer(opts Options) (*Server, error) {
	if err := validateServerOptions(opts); err != nil {
		return nil, err
	}
	root, err := canonicalProjectRoot(opts.ProjectRoot)
	if err != nil {
		return nil, err
	}
	s := newServerBase(opts, root)
	if opts.ImageStore != nil {
		dir, err := resolveImageStoreDir(opts.ImageStore.Dir())
		if err != nil {
			return nil, err
		}
		s.imageStoreDir = dir
	}

	s.initProjectorAndProcessor(opts)
	s.table = buildRouteTable(s)

	go s.hubRotPump()
	go s.attachmentJanitorLoop()
	go s.pagerJanitorLoop()
	go s.brokerSweepLoop()
	return s, nil
}

func validateServerOptions(opts Options) error {
	switch {
	case opts.Hub == nil:
		return errors.New("chat: Options.Hub is required")
	case opts.Projector == nil:
		return errors.New("chat: Options.Projector is required")
	case opts.Actions == nil:
		return errors.New("chat: Options.Actions is required")
	case opts.Broker == nil:
		return errors.New("chat: Options.Broker is required")
	case opts.SessionID == nil:
		return errors.New("chat: Options.SessionID is required")
	case opts.Runner == nil:
		return errors.New("chat: Options.Runner is required")
	}
	return nil
}

func canonicalProjectRoot(raw string) (string, error) {
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", fmt.Errorf("chat: project root abs: %w", err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("chat: project root resolve: %w", err)
	}
	return resolved, nil
}

func resolveImageStoreDir(raw string) (string, error) {
	resolved, err := filepath.EvalSymlinks(raw)
	if err == nil {
		return filepath.Clean(resolved), nil
	}
	abs, absErr := filepath.Abs(raw)
	if absErr != nil {
		return "", fmt.Errorf("chat: image store dir: %w", absErr)
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return "", fmt.Errorf("chat: create image store dir: %w", err)
	}
	resolved, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("chat: resolve image store dir: %w", err)
	}
	return filepath.Clean(resolved), nil
}

func newServerBase(opts Options, root string) *Server {
	clock := clockOrReal(opts.Clock)
	logger := opts.Logger
	if logger == nil {
		logger = log.New(os.Stderr, "webui/chat: ", log.LstdFlags)
	}
	helloTO := opts.HelloTimeout
	if helloTO <= 0 {
		helloTO = defaultHelloTimeout
	}
	writeTO := opts.WriteTimeout
	if writeTO <= 0 {
		writeTO = defaultWriteTimeout
	}
	maxQB := opts.MaxQueueBytes
	if maxQB <= 0 {
		maxQB = maxClientQueueBytes
	}
	maxQI := opts.MaxQueueItems
	if maxQI <= 0 {
		maxQI = maxClientQueueItems
	}
	s := &Server{
		opts:              opts,
		proj:              opts.Projector,
		broker:            opts.Broker,
		hubBridge:         opts.Hub,
		clock:             clock,
		logger:            logger,
		projectRoot:       root,
		trustedProxyHost:  opts.TrustedProxyHost,
		helloTimeout:      helloTO,
		writeTimeout:      writeTO,
		maxQueueBytes:     maxQB,
		maxQueueItems:     maxQI,
		conns:             make(map[*chatConn]struct{}),
		tokens:            make(map[string]*chatConn),
		stopCh:            make(chan struct{}),
		hubRotCh:          make(chan struct{}, 1),
		ipRates:           make(map[string]*tokenBucket),
		uploadRates:       make(map[string]*tokenBucket),
		completionSem:     make(chan struct{}, 16),
		sessionPreviewSem: make(chan struct{}, 2),
		wsWorkers:         make(chan struct{}, 64),
		resyncWorkers:     make(chan struct{}, 16),
		attachments:       make(map[string]attachmentEntry),
		pathToRef:         make(map[string]string),
		pagerSnaps:        make(map[string]pagerSnapEntry),
	}
	s.upgrader = websocket.Upgrader{
		ReadBufferSize:    4096,
		WriteBufferSize:   4096,
		EnableCompression: false,
		CheckOrigin:       s.strictOriginCheck,
	}
	return s
}

func (s *Server) initProjectorAndProcessor(opts Options) {
	s.metrics = newMetrics(s)
	s.statusReadOnlyFlag.Store(opts.ServerReadOnly)
	var ib *InteractionBroker
	if b, ok := s.broker.(*InteractionBroker); ok {
		ib = b
	}
	s.processor = NewProcessor(ProcessorConfig{
		Clock:     s.clock,
		Actions:   opts.Actions,
		Broker:    ib,
		Projector: s.proj,
		SessionID: s.liveSessionID,
		Metrics:   s.metrics,
		Logger:    s.logger,
	})
	s.proj.attachFanout(s.fanoutBatch, func(v any) {
		if c, ok := v.(*chatConn); ok && c != nil {
			s.detachConn(c, "slow_client")
		}
	})
	s.proj.attachStatusReadOnlyHook(func(ro bool) { s.statusReadOnlyFlag.Store(ro) })
	s.proj.attachMetrics(s.metrics)
	s.proj.setEventLogLimits(opts.EventLogMaxEntries, opts.EventLogMaxBytes)

	theme := s.themePayload()
	s.proj.mu.Lock()
	s.proj.state.Theme = mergedServerTheme(theme, s.proj.state.Theme)
	if s.proj.state.SessionID == "" {
		s.proj.state.SessionID = s.liveSessionID()
	}
	s.proj.state.Epoch = s.proj.epoch
	s.statusReadOnlyFlag.Store(s.proj.state.Status.ReadOnly || opts.ServerReadOnly)
	s.proj.mu.Unlock()
}

// Projector returns the shared semantic projector (for chatTap / paging).
func (s *Server) Projector() *Projector { return s.proj }

// Metrics returns the server's lock-free metrics registry.
func (s *Server) Metrics() *Metrics { return s.metrics }

// Clients returns the count of handshaked, registered chat connections.
func (s *Server) Clients() int { return int(s.liveConns.Load()) }

// MetricLiveConns / MetricLiveDrivers / MetricPendingInteractions implement
// MetricsSource scrape gauges without taking any chat lock.
func (s *Server) MetricLiveConns() int64   { return s.liveConns.Load() }
func (s *Server) MetricLiveDrivers() int64 { return s.liveDrivers.Load() }
func (s *Server) MetricPendingInteractions() int {
	if s.broker == nil {
		return 0
	}
	return len(s.broker.Pending())
}

func (s *Server) isClosing() bool { return s.closing.Load() }

func (s *Server) liveSessionID() string {
	if s.opts.SessionID != nil {
		return s.opts.SessionID()
	}
	return ""
}

func (s *Server) knownSession(sid string) bool {
	if sid == "" {
		return true
	}
	s.ksMu.RLock()
	fn := s.opts.KnownSession
	s.ksMu.RUnlock()
	if fn != nil {
		return fn(sid)
	}
	return sid == s.liveSessionID()
}

// SetKnownSession replaces the session-ID gate used on WS/SSE attach. It lets the
// embedding webui.Server share its live+retired session bookkeeping with chat
// handshakes so a pre-rotation tab can attach and receive session.rotated.
func (s *Server) SetKnownSession(fn func(string) bool) {
	if s == nil {
		return
	}
	s.ksMu.Lock()
	s.opts.KnownSession = fn
	s.ksMu.Unlock()
}

func (s *Server) themePayload() ThemePayload {
	theme := defaultThemePayload()
	if s.opts.Theme != nil {
		theme = mergedServerTheme(theme, s.opts.Theme())
	}
	return theme
}

func (s *Server) logPanic(scope string, r any) {
	if s.logger != nil {
		s.logger.Printf("chat %s panic: %v\n%s", scope, r, debug.Stack())
	}
}

// SetChatTapHooks installs the commandLoop rotation seed provider used by
// rotateOnLoop Step A (chatTap in internal/app wires this).
func (s *Server) SetChatTapHooks(seedFn func() RotationSeed) {
	s.hooksMu.Lock()
	s.seedFn = seedFn
	s.hooksMu.Unlock()
}

// SetSessionSeedProvider is an alias of SetChatTapHooks.
func (s *Server) SetSessionSeedProvider(fn func() RotationSeed) { s.SetChatTapHooks(fn) }

// HasLiveClient reports whether any live handshaked chat connection has the
// given non-secret clientID (checked under projector.mu only — never broker.mu).
func (s *Server) HasLiveClient(clientID string) bool {
	if clientID == "" {
		return false
	}
	s.proj.mu.Lock()
	defer s.proj.mu.Unlock()
	for c := range s.conns {
		if c.clientID == clientID {
			select {
			case <-c.closed:
			default:
				return true
			}
		}
	}
	return false
}

// isLiveConn reports s.conns membership plus not closed.
func (s *Server) isLiveConn(c *chatConn) bool {
	if c == nil {
		return false
	}
	s.proj.mu.Lock()
	_, ok := s.conns[c]
	s.proj.mu.Unlock()
	if !ok {
		return false
	}
	select {
	case <-c.closed:
		return false
	default:
		return true
	}
}

// fanoutBatch runs with projector.mu HELD (called by Projector.emitBatchLocked).
// It only acquires leaf c.qmu locks via tryEnqueue and returns slow connections
// to be detached AFTER projector.mu is released.
func (s *Server) fanoutBatch(seq uint64, raw []byte) []any {
	var slow []any
	for c := range s.conns {
		if !c.enqueueFromSequencer(seq, raw) {
			slow = append(slow, c)
		}
	}
	return slow
}

func (s *Server) targetConnsLocked(targetClientID string) []*chatConn {
	out := make([]*chatConn, 0, len(s.conns))
	for c := range s.conns {
		if targetClientID == "" || c.clientID == targetClientID {
			out = append(out, c)
		}
	}
	return out
}

// EnqueueCtrlToClient delivers an already-marshaled unsequenced envelope on
// ctrlQ of matching clientID tabs ("" = all tabs) outside projector.mu.
func (s *Server) EnqueueCtrlToClient(targetClientID string, raw []byte) {
	s.proj.mu.Lock()
	targets := s.targetConnsLocked(targetClientID)
	s.proj.mu.Unlock()
	for _, c := range targets {
		if !c.enqueueCtrl(raw) {
			s.detachConn(c, "slow_client")
		}
	}
}

// BroadcastChatError broadcasts a non-fatal chat.error envelope on ctrlQ.
func (s *Server) BroadcastChatError(code, message string) {
	raw := marshalErrorRaw(code, cleanMessage(cleanPlainText(message, 512)), false)
	s.EnqueueCtrlToClient("", raw)
}

// NotifyTooManyInteractions emits non-fatal chat.error{too_many_interactions}.
func (s *Server) NotifyTooManyInteractions(message string) {
	if message == "" {
		message = "too many pending interactions"
	}
	s.BroadcastChatError("too_many_interactions", message)
}

// connFromToken resolves X-Goa-Client-Token to a live chatConn (401 codes).
func (s *Server) connFromToken(r *http.Request) (*chatConn, *ActionError) {
	tok := ""
	if r != nil {
		tok = r.Header.Get("X-Goa-Client-Token")
	}
	if tok == "" {
		return nil, &ActionError{Code: "client_token_required", Status: 401, Message: "X-Goa-Client-Token required"}
	}
	invalid := &ActionError{Code: "client_token_invalid", Status: 401, Message: "client token is not attached to a live chat connection"}
	s.proj.mu.Lock()
	c := s.tokens[tok]
	live := false
	if c != nil {
		_, live = s.conns[c]
	}
	s.proj.mu.Unlock()
	if c == nil || !live {
		return nil, invalid
	}
	select {
	case <-c.closed:
		return nil, invalid
	default:
	}
	return c, nil
}

// detachConn runs the exact 5-step idempotent teardown (spec §9.10):
// 1 initiateClose, 2 remove from conns/tokens under projector.mu, 3 metrics
// outside locks, 4 Hub release via hubDetachOnce outside locks, 5 close transport.
func (s *Server) detachConn(c *chatConn, reason string) {
	if c == nil {
		return
	}
	c.detachOnce.Do(func() { s.detachConnOnce(c, reason) })
}

func (s *Server) detachConnOnce(c *chatConn, reason string) {
	c.initiateClose(closeCodeForReason(reason), reason, nil)
	s.proj.mu.Lock()
	_, wasPresent := s.conns[c]
	if wasPresent {
		delete(s.conns, c)
	}
	if s.tokens[c.token] == c {
		delete(s.tokens, c.token)
	}
	if wasPresent {
		s.liveConns.Add(-1)
		if c.modeName() == "driver" {
			s.liveDrivers.Add(-1)
		}
	}
	s.proj.mu.Unlock()

	if wasPresent {
		if reason == "slow_client" {
			s.metrics.IncSlowClient()
		}
		s.metrics.IncDisconnect(reason)
	}

	c.hubDetachOnce.Do(func() {
		if c.hubDetach != nil {
			c.hubDetach()
		}
	})
	c.closeTransportNow()
}

// Close runs the CAS-idempotent shutdown sequence (spec §9.9 lines 2950-2955).
func (s *Server) Close(reason string) {
	if !s.closing.CompareAndSwap(false, true) {
		return
	}
	close(s.stopCh)
	s.broker.Close("shutdown")

	s.proj.mu.Lock()
	conns := make([]*chatConn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.proj.mu.Unlock()

	byeReason := "session ended"
	if reason != "" {
		byeReason = reason
	}
	byeRaw := marshalByeRaw(byeReason)
	for _, c := range conns {
		c.initiateClose(1000, "session ended", byeRaw)
	}

	deadline := time.Now().Add(500 * time.Millisecond)
	for _, c := range conns {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			break
		}
		select {
		case <-c.writerDone:
		case <-time.After(remaining):
		}
	}
	for _, c := range conns {
		s.detachConn(c, "session ended")
	}
}

// ensureProjectorReady runs retryable single-flight initial seeding (§9.8 step 4).
func (s *Server) ensureProjectorReady(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	budget := 2 * time.Second
	timer := time.NewTimer(budget)
	defer timer.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.actMu.Lock()
		if s.activated {
			s.actMu.Unlock()
			return nil
		}
		if ch := s.activateInFlight; ch != nil {
			s.actMu.Unlock()
			select {
			case <-ch:
				continue
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
				return errActivationTimeout
			}
		}
		ch := make(chan struct{})
		s.activateInFlight = ch
		s.actMu.Unlock()

		err := s.runFirstClientSeed(ctx, timer)
		s.actMu.Lock()
		if err == nil {
			s.activated = true
			s.activateErr = nil
		} else {
			s.activateErr = err
		}
		close(ch)
		s.activateInFlight = nil
		s.actMu.Unlock()
		return err
	}
}

func (s *Server) runFirstClientSeed(ctx context.Context, budgetTimer *time.Timer) error {
	if s.opts.OnFirstClient == nil {
		return nil
	}
	errCh := make(chan error, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				s.logPanic("OnFirstClient", r)
				errCh <- errors.New("first client seed panic")
			}
		}()
		s.opts.Runner.ApplySync(func() {
			if ctx.Err() != nil {
				errCh <- ctx.Err()
				return
			}
			errCh <- s.opts.OnFirstClient()
		})
	}()
	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-budgetTimer.C:
		return errActivationTimeout
	}
}

// bumpSessionGenOnLoop increments sessionGen on commandLoop and rotates.
func (s *Server) bumpSessionGenOnLoop(hintReason string) {
	s.sessionGen.Add(1)
	if hintReason != "" {
		h := hintReason
		s.rotateHint.Store(&h)
	}
	s.rotateOnLoop(hintReason)
}

// BumpSessionGenOnLoop exported form for chatTap running on commandLoop.
func (s *Server) BumpSessionGenOnLoop(hintReason string) { s.bumpSessionGenOnLoop(hintReason) }

// NotifySessionGenerationChanged bumps sessionGen and schedules rotateOnLoop on
// commandLoop via Runner.Apply (inline when already on commandLoop).
func (s *Server) NotifySessionGenerationChanged(hintReason string) {
	s.sessionGen.Add(1)
	if hintReason != "" {
		h := hintReason
		s.rotateHint.Store(&h)
	}
	if s.opts.Runner == nil {
		s.rotateOnLoop(hintReason)
		return
	}
	s.opts.Runner.Apply(func() {
		if !s.isClosing() {
			s.rotateOnLoop(hintReason)
		}
	})
}

// RotateOnLoop exported wrapper for direct commandLoop callers.
func (s *Server) RotateOnLoop(hintReason string) { s.rotateOnLoop(hintReason) }

func classifyReason(hintReason string) string {
	switch hintReason {
	case "new", "restore", "fork":
		return hintReason
	default:
		return "external"
	}
}

func (s *Server) hubRotPump() {
	for {
		select {
		case <-s.stopCh:
			return
		case <-s.hubRotCh:
			s.hubRotPending.Store(false)
			if s.isClosing() || s.opts.Runner == nil {
				continue
			}
			s.opts.Runner.Apply(func() {
				if !s.isClosing() {
					s.rotateOnLoop("external")
				}
			})
		}
	}
}

func (s *Server) brokerSweepLoop() {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-s.stopCh:
			return
		case <-t.C:
			if b, ok := s.broker.(*InteractionBroker); ok {
				b.Sweep()
			}
		}
	}
}

// rotateOnLoop performs session rotation on commandLoop (§9.9):
// dedup by sessionGen/sessionID -> Step A cancel+seed outside projector.mu ->
// Step B atomic new epoch + shared rotation snapshot under projector.mu.
func (s *Server) rotateOnLoop(hintReason string) {
	if s.isClosing() {
		return
	}
	p := s.proj
	liveSID := s.liveSessionID()
	p.mu.Lock()
	gen := s.sessionGen.Load()
	if gen == p.rotatedGen && p.state.SessionID == liveSID {
		p.mu.Unlock()
		return
	}
	p.rotatedGen = gen
	p.mu.Unlock()

	// Step A — outside projector.mu on commandLoop.
	s.broker.CancelScope("*", "session_changed")
	postCancelPending := nonNilSlice(s.broker.Pending())
	seed := s.buildRotationSeed()
	theme := s.themePayload()

	// Step B — one shared rotation snapshot marshaled once for all conns.
	p.mu.Lock()
	conns := s.applyRotationLocked(hintReason, liveSID, theme, seed, postCancelPending)
	p.mu.Unlock()

	for _, c := range conns {
		c.signalWake()
	}
	s.metrics.IncSnapshot("session_rotated")
}

func (s *Server) buildRotationSeed() RotationSeed {
	s.hooksMu.RLock()
	fn := s.seedFn
	s.hooksMu.RUnlock()
	if fn != nil {
		seed := fn()
		if seed.Branches == nil && s.opts.SnapshotBranches != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			seed.Branches = s.opts.SnapshotBranches(ctx)
			cancel()
		}
		if seed.Theme.Mode == "" && seed.Theme.ThemeName == "" && len(seed.Theme.Vars) == 0 {
			seed.Theme = s.themePayload()
		}
		return seed
	}
	p := s.proj
	p.mu.Lock()
	st := p.state.DeepCopy()
	p.mu.Unlock()
	seed := RotationSeed{
		Items:           st.Items,
		Status:          st.Status,
		Model:           st.Model,
		AvailableModels: st.AvailableModels,
		Tools:           st.Tools,
		ThinkingLevels:  st.ThinkingLevels,
		Mode:            st.Mode,
		Autonomy:        st.Autonomy,
		Major:           st.Major,
		AutonomyLevel:   st.AutonomyLevel,
		Majors:          st.Majors,
		ActiveGoal:      st.ActiveGoal,
		Steering:        st.Steering,
		Followups:       st.Followups,
		SteerTargets:    st.SteerTargets,
		Sessions:        st.Sessions,
		Branches:        st.Branches,
		PluginSegments:  st.PluginSegments,
		PluginHotkeys:   st.PluginHotkeys,
		Theme:           st.Theme,
		Spinner:         st.Spinner,
	}
	return seed
}

func (s *Server) applyRotationLocked(hintReason, liveSID string, theme ThemePayload, seed RotationSeed, pending []InteractionView) []*chatConn {
	p := s.proj
	newEpochStr := newEpoch()
	oldSessionID := p.state.SessionID
	newSessionID := s.opts.SessionID()
	if newSessionID == "" {
		newSessionID = oldSessionID
	}
	st := seed.Status

	p.state.Items = nonNilSlice(cloneChatItems(seed.Items))
	p.state.Status = st
	p.state.Model = seed.Model
	p.state.AvailableModels = nonNilSlice(seed.AvailableModels)
	p.state.Tools = NormalizeToolOptions(seed.Tools)
	p.state.ThinkingLevels = nonNilSlice(seed.ThinkingLevels)
	p.state.Mode = seed.Mode
	if p.state.Mode == "" {
		p.state.Mode = "normal"
	}
	p.state.Autonomy = seed.Autonomy
	if p.state.Autonomy == "" {
		p.state.Autonomy = "manual"
	}
	p.state.Major = seed.Major
	if p.state.Major == "" {
		p.state.Major = "coder"
	}
	p.state.AutonomyLevel = seed.AutonomyLevel
	if p.state.AutonomyLevel == "" {
		p.state.AutonomyLevel = "confirm"
	}
	p.state.Spinner = seed.Spinner.Normalize()
	p.state.Majors = nonNilSlice(seed.Majors)
	p.state.ActiveGoal = cloneGoalPtr(seed.ActiveGoal)
	p.state.Steering = nonNilSlice(seed.Steering)
	p.state.Followups = nonNilSlice(seed.Followups)
	p.state.SteerTargets = nonNilSlice(seed.SteerTargets)
	p.state.Sessions = nonNilSlice(seed.Sessions)
	p.state.Branches = nonNilSlice(seed.Branches)
	if seed.PluginSegments != nil {
		p.state.PluginSegments = cloneSlice(seed.PluginSegments)
	}
	if seed.PluginHotkeys != nil {
		p.state.PluginHotkeys = nonNilSlice(seed.PluginHotkeys)
	}
	p.state.Theme = mergedServerTheme(theme, seed.Theme)
	p.state.SessionID = newSessionID
	p.state.Epoch = newEpochStr
	p.state.PendingInteractions = nonNilSlice(pending)
	p.state.RecentModals = nil
	p.epoch = newEpochStr
	p.seq = 0
	p.state.Seq = 0
	p.eventLog.reset()
	_, oldest := snapshotTailWindow(p.state.Items)
	p.state.OldestCursor = oldest
	s.rebuildRotationIndexesLocked(p)
	s.statusReadOnlyFlag.Store(st.ReadOnly || s.opts.ServerReadOnly)

	stCopy := p.state
	env := NewSnapshotEnvelope(newEpochStr, 0, stCopy)
	snapshotRaw := mustMarshalEnvelopeClock(env, s.clock)
	rotatedRaw := mustMarshalEnvelopeClock(Envelope{
		V:     ProtocolVersion,
		T:     TypeSessionRotated,
		Epoch: newEpochStr,
		Data: mustMarshalJSON(SessionRotatedData{
			OldSessionID: oldSessionID,
			NewSessionID: newSessionID,
			NewEpoch:     newEpochStr,
			Reason:       classifyReason(hintReason),
		}),
	}, s.clock)

	rotItem := queueItem{seq: 0, raw: rotatedRaw, rotated: true}
	snapItem := queueItem{seq: 0, raw: snapshotRaw, isSnapshot: true}
	conns := make([]*chatConn, 0, len(s.conns))
	for c := range s.conns {
		c.qmu.Lock()
		c.replaceQueueLocked([]queueItem{rotItem, snapItem}, 0, false)
		c.qmu.Unlock()
		c.epoch = newEpochStr
		conns = append(conns, c)
	}
	_ = liveSID
	return conns
}

func (s *Server) rebuildRotationIndexesLocked(p *Projector) {
	p.rebuildItemIndexLocked()
	full := make(map[string]string)
	trunc := make(map[string]bool)
	p.goalCards = make(map[string]GoalCard)
	p.orchestrationCards = make(map[string]OrchestrationCard)
	for _, it := range p.state.Items {
		if it.Tool != nil {
			if !it.Tool.OutputTruncated {
				full[it.ID] = it.Tool.Output
			} else {
				trunc[it.ID] = true
			}
		}
		if it.Goal != nil {
			p.goalCards[it.Goal.GoalID] = it.Goal.DeepCopy()
		}
		if it.Orchestration != nil {
			p.orchestrationCards[it.Orchestration.RunID] = it.Orchestration.DeepCopy()
		}
	}
	if p.state.ActiveGoal != nil {
		p.goalCards[p.state.ActiveGoal.GoalID] = p.state.ActiveGoal.DeepCopy()
	}
	p.toolFullOutput = full
	p.toolTruncated = trunc
}
