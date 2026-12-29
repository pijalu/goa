# Composer slash commands sent to the model

**Observed.** Typing `/session` (or any `/…`) in the chat composer submitted a
prompt to the model instead of running a goa command.

**Expected.** A trimmed line starting with `/` and carrying no pending image
attachment runs as a command (`command.run`), matching the TUI.

**Review.** Already fixed in commit `16bb4da4`
(`isSlashCommandLine`/`submitSlashCommand`, `chat-ui.js:2388-2410`, unit test
`internal/webui/chat_composer_slash_test.go`). The report predates that build.
Gap: no headless-browser test proves a slash line never reaches the model.

**Fix plan.** No product change; add e2e coverage.

**Tests.** E2E: type `/session` in the live composer, assert the mock LLM received
no completion request containing the slash text, and that a plain follow-up prompt
is still submitted as a prompt.

**Validation.** `go test -count=1 -tags=e2e -timeout 300s ./e2e/chatplane`.

**Resolution.** No product change. Added
`TestComposerSlashSessionNeverReachesModel`
(`e2e/chatplane/composer_slash_realbrowser_test.go`): it types `/session:list`
into `#gchat-input` with real keyboard input, presses Enter like a user (looping
so a first Enter may accept the slash-completion popup), then asserts (1) the
mock LLM saw zero completion requests and zero logged user prompts in the window,
(2) the command really ran — its `> /session:list` echo and its session-list
output land in the transcript as `system` items, (3) no user/optimistic turn
carries the slash line, and (4) a following plain prompt is submitted, answered
(`DEFAULT-MOCK-OK`) and is the only prompt the model received, with no completion
request in the whole window carrying the slash text.

Test-support changes: `e2e/mockllm/server.py` gained the opt-in
`MOCK_LLM_LOG_USERS=1` flag, appending one `USER <json user-text>` line per
completion request so a test can prove what text the model was actually handed;
`e2e/chatplane/harness.go` enables it and adds `mockLLM.logSize()` /
`logSince()` / `loggedUserTexts()` to read a call window out of the request log.

Mutation check: making `isSlashCommandLine` return `false` in
`internal/webui/assets/chat-ui.js` makes the new test fail with
`agent received 1 completion request(s) after "/session:list", want 0
(prompts=["/session:list …"])`; the original line passes.

Validation: `go vet -tags=e2e ./e2e/chatplane`,
`go test -count=1 -tags=e2e -timeout 300s ./e2e/chatplane` (ok, 174.9s),
`go test -count=1 -run TestComposerSlash ./internal/webui/` (ok),
`python3 e2e/mockllm/test_server.py` (10 tests OK).
