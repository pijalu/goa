// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/internal/background"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/tui"
)

// A host-originated notice (background-process completion) is rendered as a
// system line in every delivery shape — never as a user bubble, which would
// read as text the human typed.
func TestHandleUserOrSystemContent_NoticeRendersAsSystemLine(t *testing.T) {
	cases := []struct {
		name string
		ev   agentic.OutputEvent
	}{
		{"notice turn (idle)", agentic.OutputEvent{
			Type: agentic.EventContent, Role: agentic.User, Text: "[bg_exec] proc-1 exited",
			Metadata: map[string]string{"category": "system-notification"},
		}},
		{"woven mid-turn", agentic.OutputEvent{
			Type: agentic.EventContent, Role: agentic.User, Text: "[bg_exec] proc-1 exited",
			Metadata: map[string]string{"steering_drained": "true", "category": "system-notification"},
		}},
		{"replayed from a stored session", agentic.OutputEvent{
			Type: agentic.EventContent, Role: agentic.User, Text: "[bg_exec] proc-1 exited",
			Metadata: map[string]string{"replay": "true", "category": "system-notification"},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := &App{}
			a.subs = &subsystems{chat: tui.NewChatViewport()}
			ev := tc.ev
			a.handleUserOrSystemContent(&ev)
			last, ok := a.subs.chat.RemoveLast([]tui.ConsoleItemType{tui.ConsoleSystemMessage, tui.ConsoleUserMessage})
			if !ok {
				t.Fatal("nothing rendered for the notice")
			}
			if last.Data.Type != tui.ConsoleSystemMessage {
				t.Errorf("rendered as %v, want a system line", last.Data.Type)
			}
			if !strings.Contains(last.Data.Text, "proc-1 exited") {
				t.Errorf("rendered text = %q", last.Data.Text)
			}
		})
	}
}

// Live typed input (no tag, not replay) stays suppressed — the submit
// handler already rendered it.
func TestHandleUserOrSystemContent_PlainLiveUserStillSuppressed(t *testing.T) {
	a := &App{}
	a.subs = &subsystems{chat: tui.NewChatViewport()}
	ev := agentic.OutputEvent{Type: agentic.EventContent, Role: agentic.User, Text: "typed"}
	a.handleUserOrSystemContent(&ev)
	if _, ok := a.subs.chat.RemoveLast([]tui.ConsoleItemType{tui.ConsoleSystemMessage, tui.ConsoleUserMessage}); ok {
		t.Fatal("live typed input was rendered twice")
	}
}

// noticeStreamProvider answers every stream with text at once.
type noticeStreamProvider struct {
	api provider.Api
}

func (p *noticeStreamProvider) API() provider.Api { return p.api }

func (p *noticeStreamProvider) Stream(model provider.Model, ctx provider.Context, opts provider.StreamOptions) (*provider.AssistantMessageEventStream, error) {
	result := provider.NewAssistantMessageEventStream(64)
	go func() {
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextStart, ContentIndex: 0})
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextDelta, ContentIndex: 0, Delta: "ok"})
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextEnd, ContentIndex: 0})
		result.End(&provider.AssistantMessage{
			Content:    []provider.ContentBlock{{Type: provider.ContentBlockText, Text: "ok"}},
			StopReason: provider.StopReasonEndTurn,
		})
	}()
	return result, nil
}

func (p *noticeStreamProvider) StreamSimple(model provider.Model, ctx provider.Context, opts provider.SimpleStreamOptions) (*provider.AssistantMessageEventStream, error) {
	return p.Stream(model, ctx, provider.StreamOptions{})
}

// noticeTestRig is an idle agent bound to a manager, ready for Notify.
type noticeTestRig struct {
	agent *agentic.Agent
	am    *core.AgentManager
}

func newNoticeTestRig(t *testing.T, api provider.Api) *noticeTestRig {
	t.Helper()
	p := &noticeStreamProvider{api: api}
	provider.RegisterApiProvider(p)
	agent := agentic.NewAgent(agentic.Config{
		Model:        provider.Model{ID: "m", Name: "m", Api: p.API(), Provider: provider.ProviderCustom, InputTypes: []string{"text"}},
		SystemPrompt: "sys",
		Logger:       agentic.NewLogger(agentic.Error),
	})
	// Drain the output channel so Run never blocks on emission (fire and
	// forget: Output is never closed).
	go func() {
		for range agent.Output {
		}
	}()
	am := core.NewAgentManager(&config.Config{}, nil, nil, nil, event.MakeBus(10, 10, 10, 10), "")
	am.SetActiveAgentForTest(agent)
	am.SetSteeringQueue(core.NewSteeringQueue())
	return &noticeTestRig{agent: agent, am: am}
}

// bgNotices returns the [bg_exec] notices in history, in order.
func (r *noticeTestRig) bgNotices() []agentic.Message {
	var out []agentic.Message
	for _, m := range r.agent.GetHistory() {
		if m.Role == agentic.User && strings.HasPrefix(m.Content, "[bg_exec]") {
			out = append(out, m)
		}
	}
	return out
}

// waitForNotices polls until at least n notices have landed and the turn
// they started has ended.
func (r *noticeTestRig) waitForNotices(t *testing.T, n int) []agentic.Message {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got := r.bgNotices()
		if len(got) >= n && !r.am.IsRunning() {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("wanted %d [bg_exec] notices, got %d", n, len(r.bgNotices()))
	return nil
}

// End to end wiring: a process started with notify that exits on its own
// reaches the idle agent as a tagged notice turn; a process that is stopped
// does not.
func TestWireBackgroundNotifications_EndToEnd(t *testing.T) {
	rig := newNoticeTestRig(t, provider.Api("test-bg-notify-e2e"))
	defer rig.agent.Stop()
	mgr, _ := background.NewManager("")
	wireBackgroundNotifications(rig.am, mgr)

	if _, err := mgr.StartWithNotify("exit 0", "", nil, true); err != nil {
		t.Fatalf("StartWithNotify: %v", err)
	}
	// Stopped task: no notice.
	stopped, err := mgr.StartWithNotify("sleep 30", "", nil, true)
	if err != nil {
		t.Fatalf("StartWithNotify (stopped): %v", err)
	}
	_, _ = mgr.Stop(stopped.ID, 100*time.Millisecond)

	notices := rig.waitForNotices(t, 1)
	if len(notices) != 1 {
		t.Errorf("got %d [bg_exec] notices, want 1 (stopped processes must not notify)", len(notices))
	}
	got := notices[0]
	if !strings.Contains(got.Content, "exit code 0") || !strings.Contains(got.Content, "Background process") {
		t.Errorf("notice = %q", got.Content)
	}
	if got.Metadata["category"] != "system-notification" {
		t.Errorf("notice lacks the system-notification tag: %v", got.Metadata)
	}
}
