package chat

import (
	"context"
	"io"
	"time"
)

// Clock abstracts time.Now and timer channels so tests drive TTLs and token
// buckets deterministically without time.Sleep.
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

type realClock struct{}

func (realClock) Now() time.Time                         { return time.Now() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

func clockOrReal(c Clock) Clock {
	if c == nil {
		return realClock{}
	}
	return c
}

type CommandLoopRunner interface {
	Apply(fn func())     // posts fn to commandLoop (or runs inline when loop not running)
	ApplySync(fn func()) // blocks caller until fn ran on commandLoop (reentrant inline safe)
}

type HubClientPort interface {
	HandleHubControl(kind, session, text string) // kind: error|read_only|bye|session_rotated
	HandleHubClose()
}

type HubBridge interface {
	// AttachChat attaches a bridgeClient to Hub on PlaneChat. Called outside projector.mu.
	AttachChat(c HubClientPort) (detach func(), mode string, refused bool)
}

type ImageStore interface {
	Store(r io.Reader) (path string, size int64, err error) // sniffs magic + caps size
	Dir() string
}

type SessionCatalog interface {
	PreviewSession(ctx context.Context, name string, limit int) (SessionPreviewResult, error)
}

type HistoryPager interface {
	PageHistory(ctx context.Context, req HistoryPageRequest) (HistoryPageResult, error)
}

// OpPublisher receives ordered op batches (satisfied by *Projector). Implementations
// must never be called while holding broker.mu or Processor.mu.
type OpPublisher interface {
	Emit(ops []Op)
}

type ResolvedAttachment struct {
	Ref  AttachmentRef `json:"ref"`
	Path string        `json:"-"` // filesystem path NEVER serialized onto wire
}

type AttachmentResolver interface {
	ResolveForPrompt(ids []string, liveSessionID string) ([]ResolvedAttachment, error)
	RefForStoredImagePath(path string) (AttachmentRef, bool)
}

// SessionActions is implemented by internal/app chatActions. 14 methods return
// error only (populating results via SetActionResult) and PageHistory/Complete
// serve REST reads.
type SessionActions interface {
	SubmitPrompt(ctx context.Context, req PromptRequest) error
	CancelTurn(ctx context.Context, req CancelRequest) error
	SteerAction(ctx context.Context, req SteerRequest) error // Op: remove|send_now|followup_remove|followup_send_now; Index; ReturnToComposer
	CancelOrchestration(ctx context.Context, req OrchestrationCancelRequest) error
	InvokePluginHotkey(ctx context.Context, req PluginHotkeyRequest) error
	RunCommand(ctx context.Context, req CommandRequest) error
	SelectModel(ctx context.Context, req ModelSelectRequest) error
	SetThinking(ctx context.Context, req ThinkingRequest) error
	SetMode(ctx context.Context, req ModeRequest) error
	SetTool(ctx context.Context, req ToolSetRequest) error
	NewSession(ctx context.Context, req SessionNewRequest) error
	LoadSession(ctx context.Context, req SessionLoadRequest) error
	DeleteSession(ctx context.Context, req SessionDeleteRequest) error
	RespondInteraction(ctx context.Context, req InteractionResponse) error
	PageHistory(ctx context.Context, req HistoryPageRequest) (HistoryPageResult, error)
	Complete(ctx context.Context, req CompletionRequest) (CompletionResponse, error)
}
