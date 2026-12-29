// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import "testing"

// TestComposerSlashRoutesToCommandRun is the regression test for the bug where
// typing a slash command in the WebUI chat composer sent the text to the model
// as an ordinary prompt: `submitComposer` always enqueued `prompt.submit`, so
// `/session` and `/model` reached the agent verbatim. The TUI intercepts any
// leading-'/' submission as a command (internal/app/submithandler.go
// dispatchUserSubmit); the chat composer must do the same through the
// `command.run` action (specs/webui-openwebui-ui.md §6.5 composer, §9.4
// command.run).
func TestComposerSlashRoutesToCommandRun(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t, U = G.ui;
  var input = window.document.getElementById("gchat-input");

  function submitText(text) {
    input.value = text;
    input.setSelectionRange(text.length, text.length);
    input.dispatchEvent(new Event("input", { bubbles: true }));
    return U.submitComposer();
  }

  // 1. Bare command name.
  var aid = submitText("/model");
  if (!aid || typeof aid !== "string") return T.fail("submitComposer must return an action id for a slash command");
  var cmds = T.actionsOf("command.run");
  if (cmds.length !== 1) {
    return T.fail("leading-'/' submission must enqueue command.run, got " + cmds.length +
      " command.run and " + T.actionsOf("prompt.submit").length + " prompt.submit");
  }
  if (cmds[0].bodyData.body.command !== "/model") {
    return T.fail("command.run body must carry the trimmed command, got " + JSON.stringify(cmds[0].bodyData.body));
  }
  if (T.actionsOf("prompt.submit").length !== 0) {
    return T.fail("slash text must never be sent as prompt.submit");
  }
  if (G.getState().optimisticItems.length !== 0) {
    return T.fail("slash command must not add an optimistic user bubble");
  }
  if (input.value !== "") return T.fail("composer must clear after enqueue, got " + JSON.stringify(input.value));
  T.ack(aid, { ok: true, result: { accepted: true } });

  // 2. Command with arguments, surrounded by whitespace (TUI trims first).
  var aid2 = submitText("  /session restore my-work  ");
  if (!aid2) return T.fail("submitComposer must return an action id for a slash command with args");
  cmds = T.actionsOf("command.run");
  if (cmds.length !== 1) return T.fail("expected the second command.run entry, got " + cmds.length);
  if (cmds[0].bodyData.body.command !== "/session restore my-work") {
    return T.fail("command line must be trimmed whole, got " + JSON.stringify(cmds[0].bodyData.body));
  }
  if (input.value !== "") return T.fail("composer must clear after enqueue");
  T.ack(aid2, { ok: true, result: { accepted: true } });

  // 3. Colon-modifier form stays intact.
  var aid3 = submitText("/mode:plan");
  if (!aid3) return T.fail("submitComposer must return an action id for a colon modifier");
  cmds = T.actionsOf("command.run");
  if (cmds.length !== 1 || cmds[0].bodyData.body.command !== "/mode:plan") {
    return T.fail("colon modifier must be forwarded verbatim, got " + JSON.stringify(cmds[0] && cmds[0].bodyData.body));
  }
  return T.ok();
`)
}

// TestComposerSlashPlainTextStillPromptSubmit guards the other half of the
// contract: ordinary prompts (and slash-prefixed text carrying a pending image
// attachment, which is a prompt in the TUI's image-path rule) still go through
// prompt.submit with an optimistic bubble.
func TestComposerSlashPlainTextStillPromptSubmit(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t, U = G.ui;
  var input = window.document.getElementById("gchat-input");

  function submitText(text) {
    input.value = text;
    input.setSelectionRange(text.length, text.length);
    input.dispatchEvent(new Event("input", { bubbles: true }));
    return U.submitComposer();
  }

  // 1. Plain text is a prompt.
  var aid = submitText("explain the session store");
  if (!aid) return T.fail("plain text submit must return an action id");
  var prompts = T.actionsOf("prompt.submit");
  if (prompts.length !== 1 || prompts[0].bodyData.body.text !== "explain the session store") {
    return T.fail("plain text must go through prompt.submit, got " + JSON.stringify(prompts.map(function (e) { return e.bodyData.body; })));
  }
  if (T.actionsOf("command.run").length !== 0) return T.fail("plain text must never enqueue command.run");
  if (G.getState().optimisticItems.length !== 1) return T.fail("plain text must keep its optimistic bubble");
  T.ack(aid, { ok: true, result: { accepted: true, delivered_as: "new_turn" } });

  // 2. Slash text WITH a pending image attachment stays a prompt (TUI parity:
  //    a leading slash-path plus images is a message, not a command).
  var st = G.getState();
  st.pendingAttachments = [{
    localId: "loc_chip_1",
    status: "ready",
    ref: {
      attachment_id: "0123456789abcdef0123456789abcdef",
      url: "/chat/attachments/0123456789abcdef0123456789abcdef",
      name: "upload-test.png",
      mime: "image/png",
      size_bytes: 95
    }
  }];
  U.renderAttachmentChips();
  var aid2 = submitText("/tmp/shot.png describe this");
  if (!aid2) return T.fail("image+text submit must return an action id");
  prompts = T.actionsOf("prompt.submit");
  if (prompts.length !== 1 || prompts[0].bodyData.body.text !== "/tmp/shot.png describe this") {
    return T.fail("image+slash-path text must stay prompt.submit, got " + JSON.stringify(prompts.map(function (e) { return e.bodyData.body; })));
  }
  if (T.actionsOf("command.run").length !== 0) return T.fail("image+slash-path text must not enqueue command.run");
  return T.ok();
`)
}
