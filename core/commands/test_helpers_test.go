// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"context"
	"fmt"
	"github.com/pijalu/goa/internal/testenv"
	"strings"
	"sync"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic"
	agenticprovider "github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/skills"
	"github.com/pijalu/goa/tui"
)

// testCmdModel returns a minimal valid model for command tests.
func testCmdModel() agenticprovider.Model {
	return agenticprovider.Model{
		ID:         "test-model",
		Name:       "test-model",
		Api:        agenticprovider.ApiOpenAICompletions,
		Provider:   agenticprovider.ProviderCustom,
		InputTypes: []string{"text"},
		BaseURL:    "http://localhost:9999/v1/chat/completions",
	}
}

// fakeOutputWriter collects Writef calls for test inspection.
type fakeOutputWriter struct {
	lines []string
}

func newWriter() *fakeOutputWriter { return &fakeOutputWriter{} }
func (f *fakeOutputWriter) Writef(format string, args ...interface{}) {
	f.lines = append(f.lines, fmt.Sprintf(format, args...))
}
func (f *fakeOutputWriter) Text() string    { return strings.Join(f.lines, "\n") }
func (f *fakeOutputWriter) Lines() []string { return f.lines }

// fakeSessionRecorder implements core.SessionRecorder for testing.
type fakeSessionRecorder struct {
	history     []core.TurnRecord
	currentTurn *core.TurnRecord        // non-nil simulates an in-progress turn
	completions []core.CompletionRecord // per-API-call completion log
}

func (f *fakeSessionRecorder) TurnHistory() []core.TurnRecord { return f.history }
func (f *fakeSessionRecorder) CompletionHistory() []core.CompletionRecord {
	return f.completions
}
func (f *fakeSessionRecorder) LastTurn() *core.TurnRecord {
	if len(f.history) == 0 {
		return nil
	}
	return &f.history[len(f.history)-1]
}
func (f *fakeSessionRecorder) CurrentTurn() *core.TurnRecord { return f.currentTurn }

// fakeSystemPromptProvider implements core.SystemPromptProvider for testing.
type fakeSystemPromptProvider struct {
	prompt string
}

func (f *fakeSystemPromptProvider) SystemPrompt() string { return f.prompt }

// recordingProviderManager records SetActive calls and mirrors
// testProviderManager behavior for ResolveActiveModel.
type recordingProviderManager struct {
	testProviderManager
	setProvider string
	setModel    string
}

func (p *recordingProviderManager) SetActive(providerID, model string) error {
	p.setProvider = providerID
	p.setModel = model
	p.model = model
	return nil
}

// fakeEventSink implements core.EventSink for testing.
type fakeEventSink struct {
	mu              sync.Mutex
	flashes         []string
	interAgent      []interAgentCall
	clearCalled     bool
	interruptCalled bool
	replayed        []agentic.OutputEvent
}

func (f *fakeEventSink) Flash(text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.flashes = append(f.flashes, text)
}

func (f *fakeEventSink) FooterRefresh() {}
func (f *fakeEventSink) StopRequest()   {}

func (f *fakeEventSink) ClearChat() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clearCalled = true
}

func (f *fakeEventSink) NewSession() {}
func (f *fakeEventSink) InterruptAgent() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.interruptCalled = true
}
func (f *fakeEventSink) InterAgent(from, to, content string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.interAgent = append(f.interAgent, interAgentCall{from: from, to: to, content: content})
}

// InterAgentCalls returns the recorded InterAgent messages.
func (f *fakeEventSink) InterAgentCalls() []interAgentCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]interAgentCall, len(f.interAgent))
	copy(out, f.interAgent)
	return out
}

type interAgentCall struct {
	from, to, content string
}

func (f *fakeEventSink) ReplayAgentEvent(ev agentic.OutputEvent) {
	if ev.Metadata == nil {
		ev.Metadata = map[string]string{}
	}
	ev.Metadata["replay"] = "true"
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replayed = append(f.replayed, ev)
}

func (f *fakeEventSink) Flashes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.flashes))
	copy(out, f.flashes)
	return out
}

func (f *fakeEventSink) ClearCalled() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.clearCalled
}

func (f *fakeEventSink) InterruptCalled() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.interruptCalled
}

func (f *fakeEventSink) Replayed() []agentic.OutputEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]agentic.OutputEvent, len(f.replayed))
	copy(out, f.replayed)
	return out
}

// fakeSelector implements core.Selector for testing.
type fakeSelector struct {
	chosen string
	ok     bool
}

func newSelector(chosen string, ok bool) *fakeSelector { return &fakeSelector{chosen, ok} }
func (f *fakeSelector) SelectOption(title string, options []tui.SelectorItem, current string, onSelected func(selected string, ok bool)) {
	if onSelected != nil {
		onSelected(f.chosen, f.ok)
	}
}

// fakeSessionStore implements core.SessionStoreAPI for testing.
type fakeSessionStore struct {
	sessions  []core.SessionInfo
	events    map[string][]agentic.OutputEvent
	err       error
	startedID string
}

func newSessionStore(sessions []core.SessionInfo) *fakeSessionStore {
	return &fakeSessionStore{sessions: sessions, events: make(map[string][]agentic.OutputEvent)}
}
func (f *fakeSessionStore) ListSessions() ([]core.SessionInfo, error) { return f.sessions, f.err }
func (f *fakeSessionStore) LoadSession(name string) ([]agentic.OutputEvent, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.events[name], nil
}
func (f *fakeSessionStore) SaveCurrent(name string) error               { return f.err }
func (f *fakeSessionStore) DeleteSession(name string) error             { return f.err }
func (f *fakeSessionStore) ImportSession(name, sourcePath string) error { return f.err }
func (f *fakeSessionStore) SessionID() string                           { return f.startedID }
func (f *fakeSessionStore) CurrentSessionPath() string                  { return "" }
func (f *fakeSessionStore) StartSessionWithID(id string) string {
	f.startedID = id
	return id
}

// StartedID returns the last ID passed to StartSessionWithID ("" if never).
func (f *fakeSessionStore) StartedID() string { return f.startedID }
func (f *fakeSessionStore) AddEvents(name string, events []agentic.OutputEvent) {
	f.events[name] = events
}

// fakeSkillSubAgentRunner records calls and returns a configured result.
type fakeSkillSubAgentRunner struct {
	result string
	err    error
	calls  []fakeSkillSubAgentCall
}

type fakeSkillSubAgentCall struct {
	systemPrompt string
	task         string
	allowedTools []string
}

func (f *fakeSkillSubAgentRunner) Run(ctx context.Context, systemPrompt, task string, allowedTools []string) (string, error) {
	f.calls = append(f.calls, fakeSkillSubAgentCall{systemPrompt: systemPrompt, task: task, allowedTools: allowedTools})
	return f.result, f.err
}

// Ensure fakeSkillSubAgentRunner implements core.SkillSubAgentRunner.
var _ core.SkillSubAgentRunner = (*fakeSkillSubAgentRunner)(nil)

// skillTestContext builds a minimal core.Context for testing skill commands.
// It uses the given output buffer and starts with an empty turn history so
// that inline skills are loaded into the system prompt rather than submitted
// as user messages.
func skillTestContext(t *testing.T, buf *strings.Builder) core.Context {
	t.Helper()
	// Isolate from the real user home: these flows persist config changes,
	// and a test must never read or write the user's actual ~/.goa.
	home := t.TempDir()
	testenv.Home(t, home)
	t.Setenv("USERPROFILE", home)
	cfg := &config.Config{}
	ss := core.NewSessionState(internal.ModeState{Major: internal.MajorCoder, Autonomy: internal.AutonomyYolo})
	tuiEvents := event.MakeBus(10, 10, 10, 10)
	return core.Context{
		Config:       cfg,
		OutputBuffer: buf,
		AgentManager: core.NewAgentManager(cfg, nil, nil, ss, tuiEvents, ""),
	}
}

// skillTestContextWithHistory builds a core.Context where the conversation has
// already started, so inline skills are submitted as user messages.
func skillTestContextWithHistory(t *testing.T, buf *strings.Builder) core.Context {
	ctx := skillTestContext(t, buf)
	// Set last user input to signal that the conversation has started.
	if am := ctx.AgentManager; am != nil {
		am.SetLastUserInputForTest("hello")
	}
	return ctx
}

// fakeSkillRegistry implements core.SkillRegistry for testing.
type fakeSkillRegistry struct {
	skills map[string]*skills.Skill
}

func newSkillRegistry(skills map[string]*skills.Skill) *fakeSkillRegistry {
	return &fakeSkillRegistry{skills: skills}
}
func (f *fakeSkillRegistry) Get(name string) (*skills.Skill, bool) {
	s, ok := f.skills[name]
	return s, ok
}
func (f *fakeSkillRegistry) List() []skills.SkillSummary {
	var out []skills.SkillSummary
	for _, s := range f.skills {
		out = append(out, skills.SkillSummary{
			Name:        s.Meta.Name,
			Description: s.Meta.Description,
			Inline:      s.Meta.Inline,
			Category:    s.Meta.Category,
			Sticky:      s.IsSticky(),
			Source:      s.Source,
			// Invocation policy mirrors the loaded skill; test fixtures
			// default both to true via testSkill.
			ModelInvocable: s.Meta.ModelInvocable,
			UserInvocable:  s.Meta.UserInvocable,
		})
	}
	return out
}
func (f *fakeSkillRegistry) IsInline(name string) bool {
	s, ok := f.skills[name]
	return ok && s.Meta.Inline
}

func (f *fakeSkillRegistry) SubSkills(name string) []*skills.Skill {
	return nil
}

func (f *fakeSkillRegistry) ImportedSkills(name string) []*skills.Skill {
	return nil
}

func (f *fakeSkillRegistry) HasSubSkills(name string) bool {
	return false
}

// fakeDocsProvider implements core.DocsProvider for testing.
type fakeDocsProvider struct {
	list    []core.DocInfo
	findErr error
	getErr  error
}

func (f *fakeDocsProvider) List() ([]core.DocInfo, error)   { return f.list, f.findErr }
func (f *fakeDocsProvider) Get(name string) (string, error) { return "content for " + name, f.getErr }
func (f *fakeDocsProvider) FindDocFile(query string) (core.DocInfo, error) {
	for _, d := range f.list {
		if d.Name == query {
			return d, nil
		}
	}
	return core.DocInfo{}, f.findErr
}

// newRegistryKeepingEverySkill returns a registry whose contents never change:
// Get keeps reporting every skill, so a toggle that asks to disable one cannot
// become live (the "no in-session reload" case) and a disable-looking success
// would be a lie.
func newRegistryKeepingEverySkill(skills map[string]*skills.Skill) *fakeSkillRegistry {
	return &fakeSkillRegistry{skills: skills}
}

// toggleableSkillRegistry models a registry that CAN apply a toggle in place:
// Remove drops the skill so a later Get misses, mirroring what ReloadSkills
// produces when a skill is disabled.
type toggleableSkillRegistry struct {
	*fakeSkillRegistry
}

func newToggleableSkillRegistry(skills map[string]*skills.Skill) *toggleableSkillRegistry {
	return &toggleableSkillRegistry{fakeSkillRegistry: newSkillRegistry(skills)}
}

// skillRemover is implemented by registries whose contents can be dropped, so a
// stub reload handler does not need to know the concrete registry type.
type skillRemover interface{ removeAllSkills() }

// removeAllSkills empties the fake registry (used by stubReloadHandler to model
// the effect of a real re-scan after a skill is disabled).
func (f *fakeSkillRegistry) removeAllSkills() {
	for name := range f.skills {
		delete(f.skills, name)
	}
}

// stubReloadHandler applies a toggle to the registry it was given: disabling
// drops its contents, enabling leaves them. It is the minimal ReloadHandler a
// menu toggle needs to become live.
type stubReloadHandler struct {
	reg      core.SkillRegistry
	removing bool
}

func (h *stubReloadHandler) ReloadSkills() (int, error) {
	if h.removing {
		if r, ok := h.reg.(skillRemover); ok {
			r.removeAllSkills()
		}
	}
	if h.reg != nil {
		return len(h.reg.List()), nil
	}
	return 0, nil
}

func (h *stubReloadHandler) ReloadContext() (int, error) { return 0, nil }
func (h *stubReloadHandler) ReloadPlugins() error        { return nil }
