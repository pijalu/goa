// SPDX-License-Identifier: GPL-3.0-or-later
//
// Regression tests for the uix export failure family (deepseek-v4.1-flash via
// the opencode zen gateway), exports:
//
//	goa-export-20261228-193551 ("all tool outputs blocked"),
//	goa-export-20261228-193709 ("tool call errors not auto-fixed"),
//	goa-export-20261228-194447 ('" "' in thinking),
//	goa-export-20261228-194605 ("tool calls not happening, then suddenly all
//	occur — but the model already stopped").
//
// The parser already recovers truncated DSML; every test here targets a
// SILENT NO-FEEDBACK path around that recovery:
//
//	b1/b2: markup naming a registered tool that the parser cannot fold
//	       (broken string="false" JSON, unclosed invoke) used to end the
//	       round with no notice, no result, nothing;
//	b3:    unnamed orphan DSML fragments (</｜DSML｜ invoke>, <bash>) — the
//	       exact degenerate reasoning_content shape of the 193709 export —
//	       were left in the buffer with no explanation;
//	a*:    rounds cut by the provider output token limit (finish_reason
//	       length, total tokens far below the context window) got no
//	       output-limit guidance, so the model re-derived 24k reasoning
//	       tokens and re-emitted identical calls (193551: nine retries);
//	c1:    stream-loop strikes with buffered complete calls must execute the
//	       calls (not discard them) and leave the corrective note;
//	d1:    calls healed from the THINKING buffer (194605: a 7k-char
//	       reasoning stream carrying the model's whole tool batch, fr=stop)
//	       executed in a sudden post-stop burst with no user notification
//	       and no note telling the model its text-calls DID run.
package agentic

import (
	"context"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/agentic/provider"
)

// uixBrokenJSONDSML is closed-but-unparseable DSML: the string="false"
// parameter carries invalid JSON, so parseDSMLParameters rejects it and no
// call is recovered — yet the invoke block names a registered tool.
const uixBrokenJSONDSML = `<｜DSML｜ invoke name="goal">` +
	`<｜DSML｜ parameter name="action" string="false">{broken</｜DSML｜ parameter>` +
	`</｜DSML｜ invoke>`

// uixUnclosedBrokenDSML is the truncated variant: the stream (output-limit
// cut, per the 193551 export) died before the invoke close, and the partial
// string="false" parameter is invalid JSON, so the incomplete parse fails too.
const uixUnclosedBrokenDSML = `<｜DSML｜ invoke name="goal">` +
	`<｜DSML｜ parameter name="action" string="false">{bro`

// uixOrphanFragments mirrors the degenerate reasoning_content of the 193709
// export: an orphan invoke close plus a stray dialect fragment, no open tag,
// no name — nothing the parser can fold into a call.
const uixOrphanFragments = `</｜DSML｜ invoke> <bash>`

// uixLongDSMLProse is prose documenting the dialect (a false-positive guard
// fixture): real explanatory content long enough that it cannot be a
// truncated call stream.
const uixLongDSMLProse = "The DeepSeek dialect opens an invoke with " +
	`<｜DSML｜ invoke name="tool"> and closes it with </｜DSML｜ invoke>. ` +
	"Each parameter carries a name and an optional string attribute that " +
	"declares whether the value is text or raw JSON. The wrapper element " +
	"groups several invokes into one batch, and models that fall out of " +
	"native function calling emit this shape as plain content instead. " +
	"Recovery therefore has to recognize the canonical spelling, the " +
	"whitespace spelling, and the single-bar variant, while prose like " +
	"this — which merely documents the format — must stay untouched."

// findSystemNote returns the first system-role history message whose content
// contains needle ("" matches any system note).
func findSystemNote(a *Agent, needle string) string {
	for _, m := range a.GetHistory() {
		if m.Role == System && strings.Contains(m.Content, needle) {
			return m.Content
		}
	}
	return ""
}

// systemNotifications returns user-visible system-notification events.
func systemNotifications(obs *mockEventObserver) []string {
	var out []string
	for _, e := range obs.Events() {
		if e.Type == EventContent && e.Metadata["category"] == "system-notification" {
			out = append(out, e.Text)
		}
	}
	return out
}

// syntheticRejection returns the registered protocol rejection for the first
// buffered tool call, if any.
func syntheticRejection(a *Agent) (toolProtocolRejection, bool) {
	if len(a.bufferedToolCalls) == 0 {
		return toolProtocolRejection{}, false
	}
	rej, ok := a.toolProtocolRejections[a.bufferedToolCalls[0].ToolCallID]
	return rej, ok
}

// --- b1: closed-but-unparseable DSML naming a registered tool ---------------

func TestUixClosedUnparseableDSMLYieldsSyntheticErrorResult(t *testing.T) {
	agent, obs := newReportTestAgent(t, exportWhitespaceDSMLTool, true, uixBrokenJSONDSML)
	combined := agent.contentBuf.String()
	agent.reportUnrecoveredTextToolCall(combined, combined, "")

	if warnings := reportProgress(obs); len(warnings) != 1 {
		t.Fatalf("expected 1 progress notice, got %d (%v)", len(warnings), reportProgress(obs))
	}
	rej, ok := syntheticRejection(agent)
	if !ok {
		t.Fatal("no synthetic error tool call was buffered for the dropped call")
	}
	if !strings.Contains(rej.message, exportWhitespaceDSMLTool) {
		t.Errorf("rejection must name the dropped tool: %q", rej.message)
	}
	if !strings.Contains(rej.message, "Re-issue") {
		t.Errorf("rejection must tell the model how to proceed: %q", rej.message)
	}
	if got := agent.contentBuf.String(); strings.Contains(got, "DSML") {
		t.Errorf("markup left in the answer buffer: %q", got)
	}
}

// --- b2: unclosed invoke with an unparseable parameter ----------------------

func TestUixUnclosedDSMLInvokeYieldsSyntheticErrorResult(t *testing.T) {
	agent, obs := newReportTestAgent(t, exportWhitespaceDSMLTool, true, uixUnclosedBrokenDSML)
	combined := agent.contentBuf.String()
	agent.reportUnrecoveredTextToolCall(combined, combined, "")

	if warnings := reportProgress(obs); len(warnings) != 1 {
		t.Fatalf("expected 1 progress notice for the unclosed invoke, got %d (%v)", len(warnings), reportProgress(obs))
	}
	if rej, ok := syntheticRejection(agent); !ok {
		t.Fatal("no synthetic error tool call for the unclosed invoke")
	} else if !strings.Contains(rej.message, exportWhitespaceDSMLTool) {
		t.Errorf("rejection must name the dropped tool: %q", rej.message)
	}
	if guidance := guidanceInHistory(agent); guidance == "" {
		t.Fatal("no re-issue guidance injected into history")
	}
	if got := agent.contentBuf.String(); strings.Contains(got, "DSML") {
		t.Errorf("markup left in the answer buffer: %q", got)
	}
}

// --- b3: unnamed orphan fragments (193709 degenerate reasoning) -------------

func TestUixOrphanDSMLFragmentsAreSurfacedNotSilent(t *testing.T) {
	agent, obs := newReportTestAgent(t, exportWhitespaceDSMLTool, true, uixOrphanFragments)
	combined := agent.contentBuf.String()
	agent.reportUnrecoveredTextToolCall(combined, combined, "")

	if warnings := reportProgress(obs); len(warnings) != 1 {
		t.Fatalf("orphan fragments must surface a notice, got %d warnings (%v)", len(warnings), reportProgress(obs))
	}
	if n := len(agent.bufferedToolCalls); n != 0 {
		t.Errorf("no call identity exists for orphan fragments; got %d synthetic calls", n)
	}
	if note := findSystemNote(agent, "truncated tool-call markup"); note == "" {
		t.Fatal("no ephemeral control note explaining the dropped markup")
	}
	if got := agent.contentBuf.String(); strings.Contains(got, "DSML") {
		t.Errorf("orphan markup left in the answer buffer: %q", got)
	}
}

// --- b4: prose documenting the dialect must stay quiet -----------------------

func TestUixDSMLDocumentationProseStaysQuiet(t *testing.T) {
	agent, obs := newReportTestAgent(t, "terminal", true, uixLongDSMLProse)
	combined := agent.contentBuf.String()
	agent.reportUnrecoveredTextToolCall(combined, combined, "")

	if warnings := reportProgress(obs); len(warnings) != 0 {
		t.Fatalf("documentation prose must not warn, got %d (%v)", len(warnings), reportProgress(obs))
	}
	if n := len(agent.bufferedToolCalls); n != 0 {
		t.Errorf("documentation prose must not synthesize calls, got %d", n)
	}
	if note := findSystemNote(agent, "goa-system"); note != "" {
		t.Errorf("documentation prose must not inject control notes, got %q", note)
	}
	if got := agent.contentBuf.String(); !strings.Contains(got, "DSML") {
		t.Errorf("documentation prose must survive untouched; got %q", got)
	}
}

// --- a1: output-limit cut round with content auto-continues ------------------

func TestUixMaxTokensCutRoundAutoContinues(t *testing.T) {
	agent, _ := newReportTestAgent(t, exportWhitespaceDSMLTool, true, "Done. Everything checks out.")
	agent.mu.Lock()
	agent.lastStopReason = provider.StopReasonMaxTokens
	agent.turnHadToolExecution = true
	agent.mu.Unlock()

	if cont := agent.completeStreamTurn(context.Background()); !cont {
		t.Fatal("a round cut by the output token limit must auto-continue, not end the turn")
	}
	if note := findSystemNote(agent, "output token limit"); note == "" {
		t.Fatal("no ephemeral steer naming the output token limit")
	}
}

// --- a2: thinking-only max_tokens round names the limit ----------------------

func TestUixMaxTokensThinkingOnlyNamesOutputLimit(t *testing.T) {
	agent, _ := newReportTestAgent(t, exportWhitespaceDSMLTool, true, "")
	agent.contentBuf.Reset()
	agent.thinkingBuf.WriteString("step one: analyze the ast. step two: patch the writer.")
	agent.mu.Lock()
	agent.lastStopReason = provider.StopReasonMaxTokens
	agent.mu.Unlock()

	if cont := agent.completeStreamTurn(context.Background()); !cont {
		t.Fatal("thinking-only max_tokens round must auto-continue")
	}
	if note := findSystemNote(agent, "output token limit"); note == "" {
		t.Fatalf("steer note must name the output token limit; got %q", findSystemNote(agent, ""))
	}
}

// --- a3: healed call executed in a max_tokens-cut round ----------------------

func TestUixHealedCallInMaxTokensRoundGetsCompactSteer(t *testing.T) {
	agent, _ := newReportTestAgent(t, exportWhitespaceDSMLTool, true, "")
	agent.contentBuf.Reset()
	agent.thinkingBuf.WriteString(`<｜DSML｜ invoke name="goal">` +
		`<｜DSML｜ parameter name="action" string="true">list</｜DSML｜ parameter>` +
		`</｜DSML｜ invoke>`)
	agent.mu.Lock()
	agent.lastStopReason = provider.StopReasonMaxTokens
	agent.mu.Unlock()

	if cont := agent.completeStreamTurn(context.Background()); !cont {
		t.Fatal("healed call must execute and continue the turn")
	}
	if note := findSystemNote(agent, "output token limit"); note == "" {
		t.Fatal("no compact-re issuance steer after an output-limit-cut round with an executed call")
	}
}

// --- c1: loop strike with buffered complete calls (193709 strikes) -----------

func TestUixLoopStrikeWithBufferedCallsExecutesThem(t *testing.T) {
	agent, obs := newReportTestAgent(t, exportWhitespaceDSMLTool, true, "")
	agent.contentBuf.Reset()
	agent.thinkingBuf.WriteString(`<｜DSML｜ invoke name="goal">` +
		`<｜DSML｜ parameter name="action" string="true">list</｜DSML｜ parameter>` +
		`</｜DSML｜ invoke>`)
	if !agent.tryAutoHealToolCalls() {
		t.Fatal("fixture must buffer a healed call")
	}
	agent.streamLoopDetected = true

	cont, err := agent.handleStreamLoopStrike(context.Background())
	if err != nil {
		t.Fatalf("soft strike must not fail the turn: %v", err)
	}
	if !cont {
		t.Fatal("turn must continue after a soft strike with buffered calls")
	}
	if n := len(agent.history); n == 0 {
		t.Fatal("history empty — buffered call was discarded")
	}
	assertToolResultInHistory(t, agent, exportWhitespaceDSMLTool)
	if note := findSystemNote(agent, "started repeating"); note == "" {
		t.Fatal("corrective ephemeral note missing after the strike")
	}
	assertContentEventEmitted(t, obs, "Stream loop detected")
}

// assertToolResultInHistory asserts that history contains a tool result
// message for toolName.
func assertToolResultInHistory(t *testing.T, a *Agent, toolName string) {
	t.Helper()
	for _, m := range a.GetHistory() {
		if m.Role == ToolRole && m.ToolName == toolName {
			return
		}
	}
	t.Fatal("buffered call's result missing from history after the strike")
}

// assertContentEventEmitted asserts that obs recorded an EventContent event
// containing substr.
func assertContentEventEmitted(t *testing.T, obs *mockEventObserver, substr string) {
	t.Helper()
	for _, e := range obs.Events() {
		if e.Type == EventContent && strings.Contains(e.Text, substr) {
			return
		}
	}
	t.Fatal("user-visible stream-loop warning missing")
}

// --- d1: healing from the thinking buffer is announced -----------------------

func TestUixThinkingDerivedHealNotifiesUserAndModel(t *testing.T) {
	agent, obs := newReportTestAgent(t, exportWhitespaceDSMLTool, true, "")
	agent.contentBuf.Reset()
	agent.thinkingBuf.WriteString(`<｜DSML｜ invoke name="goal">` +
		`<｜DSML｜ parameter name="action" string="true">list</｜DSML｜ parameter>` +
		`</｜DSML｜ invoke>`)

	if cont := agent.completeStreamTurn(context.Background()); !cont {
		t.Fatal("thinking-derived healed call must execute and continue the turn")
	}

	notices := systemNotifications(obs)
	reasoningNotice := false
	for _, n := range notices {
		if strings.Contains(n, "reasoning") {
			reasoningNotice = true
		}
	}
	if !reasoningNotice {
		t.Fatalf("no user notification explaining the reasoning-stream recovery; notices=%v", notices)
	}
	if note := findSystemNote(agent, "native tool_calls"); note == "" {
		t.Fatal("no model steer toward native tool calls after thinking-derived healing")
	}
	if note := findSystemNote(agent, "results follow"); note == "" {
		t.Fatal("steer must tell the model the recovered calls' results follow")
	}
}
