<!--
SPDX-License-Identifier: GPL-3.0-or-later

Copyright (C) 2026 Pierre Poissinger
-->

# Review: `specs/image-generation-plan.md`

Review of the image-generation spec against the tree as it is today (commit
`73cd835b`) and against the provider configuration this machine actually runs.
Scope: correctness of every repo claim, completeness of the protocol layer, and
the e2e/live test story — including the requirement that the tool be validated
through the **existing provider config**, not only through mocks.

Verdict: the design is sound and the four-layer split holds. Two items block a
useful implementation: **no protocol in the spec can serve the only
image-capable provider in the current config** (F1), and the **e2e section is a
sketch, not a plan** (F4/F5). Everything else is correction, not redesign.

---

## 1. Method

1. Read the spec end to end (1992 lines, §1-§21).
2. Checked every path/line/symbol in §1.5 and §4 against the tree
   (`grep`/`ls`), and every config claim against `config/`.
3. Probed the *live* configuration on this machine (`~/.goa/config.yaml`) for
   image-capable providers, read-only where possible.
4. Read the real e2e harness (`e2e/run_all.sh`, `e2e/lib.sh`,
   `e2e/mockllm/server.py`, `e2e/t1_orchestration.sh`) to see what "add an e2e
   scenario" actually costs.

## 2. Verified facts (evidence)

### 2.1 The tree

| Claim in spec | Status | Evidence |
|---|---|---|
| `tools/imagegen/` absent | confirmed absent | `ls tools/imagegen` → no such dir |
| `internal/agentic/provider/images/` absent | confirmed absent | `ls` → no such dir |
| `schema/image.go` exists with `MaxImageBytes` etc. | correct | `internal/agentic/provider/schema/image.go`, `image_test.go` |
| `ToolResult.Images []string` | correct | `internal/agentic/tool.go:21-24` |
| `Tool` interface, `BaseTool`, `IsRetryable` | correct (line drift) | `tool.go:45`, `:110`, `:115` |
| `RegisterApiProvider` | correct (line drift) | `provider/registry.go:49` (spec says `:47`) |
| `PathPolicy.Decide` | correct | `internal/perms/path_policy.go:38` |
| `extractToolPaths`, `IsProtectedPath` | correct (line drift) | `path_policy.go:141`, `:93` |
| `toolaccess.Access`, `Conflict` | correct | `internal/toolaccess/toolaccess.go:14`, `:38` |
| `output_types` metadata field | **does not exist** | `grep -rn output_types config/ internal/` → nothing |
| `api.json` carries no image-output models | **confirmed 0** | scanned all providers/models: 0 with `modalities.output` containing `image` |
| `model_overrides.yaml` has no image-output entries | confirmed | only `input_types: [text, image]` (vision input) |
| Deferred marker mechanism | correct, wrong location | deferred methods live centrally in `tools/deferred.go`, not per-tool files |

### 2.2 Provider config (`~/.goa/config.yaml`)

`ProviderConfig` (`config/config_types.go:213`) fields are `id`, `name`,
`endpoint`, `api_key`, `timeout`, `max_retries`, `headers`, `user_agent`,
`preferred`, `provider`, `api`, `base_url`, `transport`, `cache_retention`.
**`endpoint` is the primary key; `base_url` only overrides it.** The spec's
§5.3 example config uses `base_url:` exclusively, which reads as if `endpoint`
did not exist (F2).

Configured providers: lmstudio, deepseek, opencode-go, kimi-code, zai, poolside,
opencode, openrouter, openai-codex, nvidia, inferx, vercel.

Which of them can generate images, checked live:

| Provider | Image generation | Evidence |
|---|---|---|
| **openrouter** | **yes, 67 models** | `GET /api/v1/images/models` → `data[67]`; `GET /api/v1/models` → 12 with `architecture.output_modalities` containing `image` |
| zai | no | `GET /api/z.ai/{coding,api}/paas/v4/models` → 13 GLM text models, no image model |
| deepseek / kimi / poolside / inferx / lmstudio | no known image output | text-only catalogs; lmstudio is local |
| nvidia / vercel | not configured with a usable key / endpoint (`vercel: endpoint: ""`, `api_key: ""`) | config inspection |
| openai-codex | entitlement-based; no `images` API surface in the Codex backend | spec §1.3 |

So the **only** existing provider that can serve `generate_image` is
`openrouter`. That single fact drives F1 and the whole live-test plan.

OpenRouter's image API, read from its live docs and probed against the key:

- `POST https://openrouter.ai/api/v1/images` (JSON) — *not*
  `/images/generations`.
- Request: `{model, prompt, response_format?: "url"|"b64_json", n?,
  aspect_ratio?, resolution? ("1K"|"2K"|"4K"), quality?, output_format?,
  background?, seed?, input_references?: [...], provider?: {...}}`.
- Response: `{created, data:[{url|b64_json, media_type}], expires_at?,
  usage?:{prompt_tokens, completion_tokens, cost}}`.
- Capabilities per model: `GET /api/v1/images/models` →
  `supported_parameters` descriptors (`enum`/`range`/`boolean`);
  `GET /api/v1/images/models/{id}/endpoints` → per-endpoint
  `supported_parameters`, `allowed_passthrough_parameters`, and
  `pricing[{billable:"output_image", unit:"image"|"megapixel"|"token",
  cost_usd, variant}]`.
- Signed `url` outputs expire (24 h, `expires_at`), so a url response must be
  downloaded immediately; `media_type` is authoritative when present.
- Verified pricing spread (per output image): `$0.007`
  (`recraft/recraft-v4.1-flash-v2`), `$0.03`
  (`google/gemini-2.5-flash-image`, `openai/gpt-5.4-image-2`), up to `$0.13`
  (`openai/gpt-image-2` per its docs example). Several entries advertise `$0`
  per image (promo) — not to be relied on.
- `input_references` (0–14 per model) is OpenRouter's edit/reference channel —
  the same concept as OpenAI's `image[]`, different wire name.
- **Spend limit is a distinct failure.** With the reference key, `POST /images`
  returned HTTP 403 body `{"error":{"message":"Key limit exceeded (total
  limit). … $0.00 of $0.00 used; does not reset.","code":403,"metadata":{…}}}`.
  The credential authenticates fine (all GETs succeed); the *key* is capped at
  $0. Map this to a dedicated `quota` kind, never `auth` — the fix the user
  needs is raising a key limit, not re-entering the key.

### 2.3 The e2e harness

`e2e/run_all.sh` builds `goa` + `e2e/ptydrive`, warms three **LM Studio** models
(`qwen/qwen3.5-9b`, `qwythos-9b-v2`, `google/gemma-4-e4b`), then loops
`t1_orchestration t2_companion t3_goals_companion t4_all`. Scenarios drive the
real TUI through `ptydrive` against the local LLM; `e2e/mockllm/server.py` is a
single-file Python HTTP server with one `do_GET`/`do_POST` pair that
impersonates the chat-completions stream. Adding a scenario therefore means
(a) a new `e2e/<name>.sh`, (b) adding it to the `for t in …` list in
`run_all.sh`, and (c) `mockllm` learning the image route plus a canned
`generate_image` tool call.

---

## 3. Findings

Severity: **B** = blocks a working implementation, **M** = will cause rework or
a broken user experience, **L** = correction/documentation.

### F1 — BLOCKER: no protocol can serve the only image-capable configured provider

The spec ships four protocols: `openai-images` (`/images/generations`, `size`),
`google-images` (`:generateContent`), `google-imagen` (`:predict`),
`openai-responses-images` (hosted tool). OpenRouter is none of them: different
path (`/images`), different knobs (`aspect_ratio` + `resolution` tiers +
`input_references`), different response envelope (`data[].url|b64_json` +
`media_type` + `usage.cost`).

§5.3's claim that "every additional host is configuration, because the
protocols take `base_url` and pass unknown native options through" is false for
this host: the *path*, the *parameter names*, and the *response shape* all
differ; `native:` pass-through cannot relocate a path.

Fix: add protocol **`openrouter-images`** (spec §7.9, new, in this review's
companion edit) and ship it in Phase 1 alongside `openai-images` — it is the
protocol the machine's own config can exercise, so it is also what makes the
live test possible before any other host is available.

### F2 — M: config examples use a key the schema does not require

`base_url` exists but only *overrides* `endpoint`; a user copying §5.3 writes
`base_url` where the rest of the docs (and every existing provider block) use
`endpoint`. Also `api:` is required for an image provider (it is the protocol
selector) but the spec's example block shows it only in prose. Fix: §5.3
example uses `endpoint:` and states that `api:` is mandatory for an image
provider while `endpoint`/`base_url`/`api_key`/`headers`/`timeout` reuse the
existing vocabulary.

### F3 — M: "on by default" is true but useless on this machine without one config line

Empty `models:` + auto-detection cannot open the gate here: `api.json` has zero
image-output models (verified), so auto-detection has no source except curated
`output_types` entries that do not exist yet. With the current config the tool
stays hidden until the user writes:

```yaml
tools:
  image_generation:
    models:
      - openrouter/google/gemini-2.5-flash-image
```

That is the correct, safe behavior — but §6.2/§17 must say plainly that on a
text-only catalog the tool is off until the allowlist is written, and the docs
must show the OpenRouter line as the worked example (it is the only one that
works out of the box here). Also add curated `output_types: [image]` entries to
`model_overrides.yaml` for the OpenRouter image models so auto-detection has a
real source.

### F4 — M: the e2e section is a sketch

§16.9 describes the *intent* ("mockllm gains a canned tool call plus a mock
HTTP image endpoint; a scripted scenario asserts …") but not the mechanics the
harness actually imposes. A plan that an implementer can execute needs: the
scenario file name, the config it writes, how the mock image endpoint is
served, what the pty transcript is asserted against, how the scenario is kept
out of the `t1..t4` suites, and the exact `run_all.sh` edit. §16.9 in the spec
is now rewritten with that content (companion edit) — see §4 below for the
summary.

### F5 — M: the live test cannot be driven by the env vars the spec names

§16.8 proposes `GOA_TEST_IMAGE_PROVIDER` / `GOA_TEST_IMAGE_MODEL` / key. That
bypasses the config loader — the very code path (§5.1 cascade, §6 gate) that
most needs live validation — and it cannot express `endpoint`, `api`, or
headers. Fix: the live test must load a real `config.Config` (a temp project
`.goa/config.yaml` with a `providers:` + `models:` + `tools.image_generation`
block, or the user's own `~/.goa/config.yaml`) and drive the *tool* through the
same registry the app builds. Gate: `GOA_IMAGE_LIVE=1` (default skip), spend
cap `GOA_IMAGE_LIVE_MAX_USD` (default `0.05`), model from the allowlist.

### F6 — L: §1.5 line numbers drift on first touch

`tool.go:46`→`:45`, `provider/registry.go:47`→`:49`, `path_policy.go:140`→`:141`,
`tools/tool_search.go:57-62`→the deferred set is derived in
`ToolSearchTool.deferredNames()`. Line numbers in a spec rot; cite symbols.

### F7 — L: `Deferred()` belongs in `tools/deferred.go`

The spec (§4, §6.5) implies a per-tool method file. In the tree every deferred
marker is a one-liner in the central `tools/deferred.go` with a comment
explaining why the tool earns the deferral. Add `generate_image` there.

### F8 — M: `output_types` is a real config change, not just metadata

Verified absent from `ModelConfig`, `config.Model`, deepcopy, merge and
validation. Phase 2 must extend: `ModelConfig`/`Model` struct, the merge in
`config/loader_merge.go`, `config/config_deepcopy.go`, validation (allowed
values `text`/`image`), `modelsdev.go` mapping, and `model_overrides.yaml`
curation — plus a test that a deepcopy of a config with `output_types` does not
alias the slice.

### F9 — M: `n` bounds must come from capabilities, not only from config

`max_outputs` (1..4) is a user bound; the protocol bound differs per model
(OpenRouter `n: {min:1, max:6}` for some, unsupported for others; Gemini
rejects `n>1`; OpenAI caps at 10). §9/§11.2 must clamp to
`min(max_outputs, Capabilities.MaxN)` and fail with `unsupported_option` naming
both numbers *before* spending.

### F10 — M: URL outputs must be downloaded inside the same call

Both `openai-images` (`data[].url`) and `openrouter-images` (`data[].url`,
`expires_at`) return signed URLs. The tool must fetch immediately (the spec
says so for OpenAI) — make it protocol-agnostic in `images/shared.go`, treat
`media_type` as authoritative when present, sniff only as fallback, and map a
fetch failure to `network` (retryable) rather than `no_image`.

### F11 — L: cost reporting should prefer provider-reported cost

`image_cost_usd` is a static guess. OpenRouter returns `usage.cost`; OpenAI
returns token usage from which cost is computable. §14 should read
provider-reported cost first, then `image_cost_usd`, then omit the cost clause
entirely rather than print `$0.00`.

### F12 — L: response `revised_prompt` handling is under-specified for non-OpenAI hosts

§7.5 maps `revised_prompt` for the hosted Responses protocol; OpenRouter returns
`media_type` but no revised prompt. Keep `ImageResponse.RevisedPrompt` optional
and make the result text never mention it (it already must not).

### F13 — B: a spend-capped key must not look like an auth failure

Verified: `POST /images` with the reference key returns HTTP **403** and
`{"error":{"message":"Key limit exceeded (total limit). Manage it using …
$0.00 of $0.00 used; does not reset. Limit: Per-API key limit.","code":403,
"metadata":{…}}}`, while every `GET` on the same key succeeds. A taxonomy that
maps 403 to `auth` (the natural reading of §7.8) tells the user to re-enter a
key that is already correct and hides the real fix. Add an `insufficient_quota`
(alias `quota`) kind, triggered by 402/403 whose message carries
limit/quota/credit language, with the provider's own message and the console
URL. It is never retryable, and it must be checked **before** the retry seam
(§7.7) so a capped key cannot burn two attempts.

Consequence for §16.8: the reference environment cannot run the paid tier today
(`$0.00` key limit). The live test must preflight — one cheap capability probe,
or an explicit `GOA_IMAGE_LIVE=1` opt-in plus this failure's exact message — and
**skip**, not fail, when the key is capped. The free discovery/pricing path
(`e2e/imagegen_probe.sh`) does work and is the fallback verification.

### F14 — M: the Responses hosted-tool path cannot ride the existing `openai-codex` account today

Question that decides whether an "OpenAI" route exists without a new API key:
can the tool use the Codex OAuth account?

- The machine has **no `api.openai.com` provider**. Its only OpenAI entry is
  `openai-codex` (`endpoint: https://chatgpt.com/backend-api`, `api_key: ""`,
  credentials in `~/.goa/auth.json` as an opaque OAuth blob).
- That base serves chat through `{endpoint}/codex/responses` with `originator`
  and `chatgpt-account-id` headers (`provider/runtime.go`, `hooks/auth.go`), i.e.
  the Responses protocol — the same place §7.5's hosted `image_generation` tool
  would live.
- But `convertResponsesTools` (`protocol/openai_responses.go:329`) hardcodes
  `"type": "function"` for every entry, so a hosted tool item cannot be sent at
  all today. §7.5 is therefore *new protocol work* (`openai-responses-images`),
  not configuration, and it additionally depends on the ChatGPT plan being
  entitled to image generation — unverified, and unverifiable without spending
  the account's quota.

Consequence: an OpenAI image model is reachable **today** only through a
provider that speaks an image API. The reference key does — OpenRouter lists 7
OpenAI image models (`openai/gpt-image-2`, `openai/gpt-image-2.5-flare`,
`openai/gpt-image-2.6-sunburst`, `openai/gpt-5-image`, `openai/gpt-5.4-image-2`,
…), all exposing `aspect_ratio`, `background`, `input_references`,
`output_compression`, `output_format`, `quality`. Their pricing is quoted per
**token** (`output_image`, `unit: token`, `$0.00003`), not per image, so §7.9's
"per-image price only when `unit == image`" rule applies and the cost line must
fall back to `usage.cost` from the response.

---

## 4. e2e test plan (the missing piece)

Two tiers, deliberately separated: **T-mock** runs in CI and in
`e2e/run_all.sh`; **T-live** runs on demand against the existing provider config
and is where "does the real wire protocol work" is answered.

### 4.1 T-mock — deterministic e2e (`e2e/t5_imagegen.sh`)

Purpose: prove the *loop* — model calls `generate_image`, tool writes a file,
TUI renders it, next turn can re-read it. No network, no spend.

1. `e2e/mockllm/server.py` gains:
   - `POST /v1/images` returning `{"created":…,"data":[{"b64_json":"<1×1 PNG
     base64>"}],"usage":{"cost":0}}` (a real, decodable PNG so
     `SniffImageMime` and `FitImage` are exercised), plus an
     `X-Mock-Image-Mode: url` variant returning `{"data":[{"url":
     "http://127.0.0.1:<port>/img/one.png","media_type":"image/png"}]}` and a
     `GET /img/one.png` route serving the same bytes.
   - A canned first response whose content is a `generate_image` tool call
     (`{"prompt":"a red cube","path":"img/cube.png"}`), and a second response
     that emits `read include_image` for the returned path; a third that ends
     the turn. This mirrors how the existing scenarios script tool use.
2. `e2e/t5_imagegen.sh` (source `lib.sh`, own `E2E_ROOT` subdir):
   - writes a project `PROJ/.goa/config.yaml` with
     `providers: [{id: mockimg, api: openai-images, endpoint:
     http://127.0.0.1:<mockport>/v1, api_key: mock}]` and
     `tools.image_generation.{enabled: true, models: [mockimg/mock-image-1]}`,
     i.e. it exercises the **real config loader + gate**, not a test harness
     backdoor;
   - starts `mockllm` with the image routes, runs `ptydrive` against
     `goa` in `$PROJ`, prompts "generate a red cube image and show it";
   - asserts: transcript contains the `generate_image` call block and a
     non-empty result line; `$PROJ/img/cube.png` exists and starts with the PNG
     magic; the file is inside the jail; a second prompt "read it back" yields
     an image attachment (vision model) or the deterministic placeholder
     (text-only), asserted on the transcript not the pixels; no ANSI leakage
     (reuse `e2e/clipimg.sh` helpers).
   - exit non-zero on any assertion, writing `results.tsv` rows like the other
     scenarios.
3. `run_all.sh`: add `t5_imagegen` to the `for t in …` list. Keep `t1..t4`
   untouched (the spec's requirement) — this is an additive loop entry plus one
   new file.

### 4.2 T-live — real provider, existing config (`e2e/t6_imagegen_live.sh`, opt-in)

Purpose: prove the wire protocol against a real host using the config this
machine already has. Default **skipped**; runs with `GOA_E2E_LIVE=1`.

- Provider: `openrouter` (the only image-capable entry in
  `~/.goa/config.yaml`; see §2.2). Protocol under test:
  `openrouter-images`.
- Model: `google/gemini-2.5-flash-image` (`$0.03`/image, supports
  `input_references` so the edit path is exercised too). Cheaper alternates
  recorded for the runbook: `recraft/recraft-v4.1-flash-v2` (`$0.007`),
  `bytedance-seed/seedream-5-0-pro` (`$0.003`); `$0`-priced entries exist but
  are promos and must not be assumed free.
- Two calls total, hard-capped by `GOA_IMAGE_LIVE_MAX_USD` (default `0.05`,
  refuse to run above it):
  1. create: `{prompt: "a flat red square, 512x512, no text"}` → assert base64
     or signed-url download decodes as PNG/JPEG, file written under
     `generated-images/`, `ToolResult.Images` lists it, result text carries
     model + dimensions + size.
  2. edit: same model with `input_references: [<the file from call 1>]` and
     "make it blue" → assert a second distinct file, no rewrite of the first.
- The scenario writes `PROJ/.goa/config.yaml` with the OpenRouter provider
  block (`endpoint: https://openrouter.ai/api/v1`, `api_key: ${OPENROUTER_API_KEY}`)
  and `tools.image_generation.models: [openrouter/google/gemini-2.5-flash-image]`,
  so the gate, the allowlist resolution and the cost line are all exercised.
- Failure taxonomy assertions: force a 400 (empty prompt) → `invalid_request`,
  and an out-of-allowlist model → `model_not_allowed`, both without spend.

### 4.3 T-probe — provider contract smoke (runs today, no tool needed)

`e2e/imagegen_probe.sh` (**implemented and verified by this review**): reads the
key from `~/.goa/config.yaml` or `$OPENROUTER_API_KEY`, then

- default (free): `GET /api/v1/images/models` and assert ≥1 image model,
  printing the sampled models' real per-image price from
  `/api/v1/images/models/{id}/endpoints`;
- with `GOA_IMAGE_SPEND=1`: `POST /api/v1/images` once for the configured
  model, assert `data[0].b64_json|url` decodes to a PNG/JPEG and print
  `usage.cost`.

Verified runs: free path PASS (67 models; `recraft/recraft-v4.1-flash-v2`
`$0.007`, `black-forest-labs/flux-3-1-image` `$0.0075`, `bytedance-seed/seedream-5-5`
`$0.02`); paid path exits `3` with the key-limit message (F13). This is the
harness-independent proof that the existing provider config can serve image
generation, and it stays useful after implementation as the "which model do I put
in the allowlist" tool.

---

## 5. Spec corrections applied

Companion edits to `specs/image-generation-plan.md`:

0. §7.9 error table + §16.8 guard: `insufficient_quota` kind for the verified
   403 key-limit response, and a skip (not fail) when the key is spend-capped
   (F13).
0b. §7.5: `openai-codex` cannot carry the hosted `image_generation` tool today
   (function-only tool encoder) and entitlement is unverified, so an OpenAI
   image model is reachable only through a provider with a real image API
   (F14).
1. §1.5: line numbers → symbols (F6).
2. §5.3: `endpoint:` in the example; `api:` marked mandatory for image
   providers; note that `base_url` only overrides `endpoint` (F2); state that
   with a text-only catalog the gate stays closed until the allowlist is
   written (F3).
3. §7.9 (new): `openrouter-images` protocol — path, body, capability
   descriptors, response envelope, pricing source, url expiry (F1, F10).
4. §16.8/§16.9 rewritten: the two tiers above with exact commands, assertions
   and the `run_all.sh` edit (F4, F5).
5. §18: Phase 1 ships `openrouter-images` too; Phase 2 curates `output_types`
   for the OpenRouter image models; Phase 7 owns both e2e tiers.
6. §19: risks for signed-URL expiry, per-model `n` bounds, promo pricing.
7. §21.7 (new): OpenRouter request/response sample.

## 6. Residual risks

- **Cost during validation.** A live create+edit with
  `google/gemini-2.5-flash-image` costs ≈ `$0.06`. The scenario is opt-in and
  capped, but a user running it on `openai/gpt-image-2`-class models would pay
  ~`$0.26`. The cap is the guard, not the model choice.
- **Promo pricing.** Several OpenRouter image models currently advertise
  `$0`/image. Do not encode "free" anywhere; treat it as unknown.
- **Provider churn.** OpenRouter's image API is new (`/images`, capability
  descriptors). Pin the wire contract in golden-body tests so a shape change
  fails loudly in CI instead of silently returning `no_image`.
- **The reference key cannot spend.** Verified `$0.00` per-key limit → 403. The
  paid tier cannot run on this machine until the key limit is raised; the free
  discovery/pricing path and the T-mock tier remain fully verifiable.
