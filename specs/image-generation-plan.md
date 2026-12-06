<!--
SPDX-License-Identifier: GPL-3.0-or-later

Copyright (C) 2026 Pierre Poissinger
-->

# Spec: Image Generation Tool (`generate_image`)

## Status

**Implemented and shipped** on `feature/image-generation`. This document is the
implementation plan and the record of what was built; where the two diverged,
the corrections below win over the text.

Reviewed against the tree and against the live provider configuration; findings
F1–F22 and their corrections are tracked in
[`image-generation-plan.review.md`](image-generation-plan.review.md).

Revisions from that review (two passes):

1. `openrouter-images` (§7.9) is a first-class protocol shipped in Phase 1,
   because it is the only protocol the reference configuration can serve.
2. **Second pass (`../kimi-code`, `../pi`):** a *second* OpenRouter route
   (`openrouter-chat-images`, §7.10) is required — the strongest image models in
   this config are chat-served. Image requests are **at-most-once** (§7.7).
   Capability descriptors became data (`ParamSpec`, §7.1). The Codex hosted-tool
   contract is now measured, not inferred (§7.5), and its encoder fix is in scope
   (Phase 5b). kimi-code is ruled out with evidence (§1.6, §20).
3. **Requester rule, now a hard constraint:** if **any** provider can serve
   images the tool is enabled and **any** model may call it; the user controls
   the *model set* through `models` / `disabled_models` / `auto_detect`
   (§6, §10).

## Summary

Goa gains a first-class `generate_image` tool: a model-facing tool that turns a
prompt (plus optional reference/edit images) into a raster image file on disk,
using a dedicated image-generation wire protocol that is *separate* from the
chat completion stream path.

The design is derived from five reviewed implementations:

| Source | Path in repo | What we take |
| --- | --- | --- |
| opencode | `packages/core/src/tool/plugin/image-generate.ts` (420 lines), `packages/ai/src/image.ts`, `packages/ai/src/protocols/openai-images.ts`, `google-images.ts` | Tool contract (prompt / images / model / path), background-job UX, protocol router shape, size-tier math, permission ladder |
| codex | `codex-rs/core/src/tools/spec_plan.rs:885` (`image_generation_available`), `codex-rs/ext/image-generation/` | Capability gating stack (feature flag → entitlement → provider capability → model modality), artifact path layout, "image already displayed" output hint |
| ZCode | `apps/zcode-cli/packages/design-plugin/…` + `docs/design/design-builtin-plugin.md:33` (the `image-generation` plugin itself is not in the tree) | Minimal parameter surface (`prompt`, `reference_image`, `output_path`), tool-writes-the-file ownership, no size/seed/mask knobs, honest failure reporting |
| pi (`../pi`) | `packages/ai/src/api/openrouter-images.ts`, `openrouter-chat-images.ts`, `pi-image.ts`, `images-api-registry.ts`, `packages/ai/src/types.ts:927` | The **two-route** OpenRouter split (§7.10), API-keyed registry with per-API modules, image models as a distinct catalog type, `aspect_ratio` + resolution-tier vocabulary, at-most-once billing, media-type strictness (§1.7) |
| kimi-code (`../kimi-code`) | `packages/agent-core-v2/src/features/providerCatalog/` | Nothing — audited and **ruled out**: no image output, 404 on `/images/generations` (§1.6, §20) |

Where these disagree, this spec picks one behavior and states why (§2.4). The
dominant constraints are Goa-specific: append-only conversation
history, an existing image-attachment pipeline
(`internal/agentic/provider/schema/image.go`), and an existing permission
engine (`internal/perms/`).

## Goals

- One tool, one coherent contract: `generate_image` creates an image *or*
  edits/references supplied images, and writes one file per generated image.
- A clean protocol layer: image generation is a second `ApiProvider`-style
  registry with its own interface, not a special case inside `Stream()`.
- Capability-gated registration: on by default, advertised whenever **any**
  configured provider can serve images (declared image `api:`, or a recognised
  host family) **and** its credentials resolve — never on the strength of the
  active chat model, and never on the strength of a model list — with one global
  switch (`tools.image_generation.enabled`) to turn it off.
- Discoverable without bloating every request: the tool is deferred and the
  model pulls it in through `tool_search`.
- Reuse Goa's existing image attachment path so a vision model can *see* the
  image it just produced without a second tool call, and text-only models get
  a deterministic placeholder.
- Path/permission handling indistinguishable from `write`: jail, protected
  dirs, `ask` in confirm modes, approval persistence, `toolaccess.Access`
  serialization against concurrent writers.
- Deterministic tests: no live network anywhere in the unit suite; protocol
  codecs tested against recorded bodies.
- Documentation that matches the code: tool docs (embedded Markdown), config
  reference, provider reference, user guide.

## Non-Goals

- Streaming partial image previews (OpenAI `partial_images`). Goa's TUI has no
  inline pixel rendering (Kitty graphics negotiation in `tui/terminal.go:174`
  is keyboard-only), so previews would be invisible state. Recorded as future
  work in §20.
- A background job queue for generations. Goa's agent loop is turn-scoped and
  cancellation-driven; opencode's `Job.Service` exists because it has a
  durable background workload subsystem. We use `ctx` cancellation + progress
  events instead (§15).
- The ZCode *server-proxied* Seedream route (`zcode-server` ToolHub with
  Coding-Plan entitlement, error code `3001`). It requires an account product
  Goa does not have. The protocol layer is designed so this becomes a fifth
  `ImageProvider` implementation later (§7.6, §20).
- Video/audio generation models (`seedance`, `minimax-video`, …) — opencode
  ships those protocols; out of scope here.
- Inpainting masks in the tool schema (OpenAI `/images/edits` masks are a
  protocol capability; exposing them to the model is a later phase, §20).

---

## 1. Prior-art review

### 1.1 opencode — `generate_image` tool

`packages/core/src/tool/plugin/image-generate.ts` defines the whole contract:

- **Name and shape**: `generate_image`; input `{prompt, images?, model?, path?}`
  (`Input` schema, lines ~63-84); output is a plain string.
- **Limits**: `MAX_INPUT_BYTES = 20 * 1024 * 1024`; `DOWNLOAD_TIMEOUT = 30s`;
  `GENERATE_TIMEOUT = 30min`; accepted input MIME types are
  `image/png|jpeg|webp|gif`; output extension is chosen from the *detected*
  output format (`EXTENSIONS`), never from the requested filename.
- **Model resolution** (`resolveModel`): a configured default image model is
  preferred but treated as a *preference* — if it is unavailable, lacks the
  requested variant, or cannot accept input images, the tool falls back to the
  session provider's image model and appends a human-readable note to the
  result. Explicit `providerID/modelID#variant` input is validated against the
  live catalog with actionable failure messages.
- **Tool availability**: registered only while `models.available(["image"])` is
  non-empty, re-evaluated on the `model.updated` event; the tool transform is
  reloaded, not the process (`ctx.tool.reload()`).
- **Permissions** (`permission.assert` calls): `webfetch` for any `http(s)`
  reference (so denying web access covers image URLs), `generate_image` for the
  call itself, `edit` for the target path, and `external_directory` re-checked
  *after* the generation completes because a background job can outlive the
  approval context.
- **UX**: the paid call runs in the background and the tool returns a job
  notice with an explicit "do not poll / sleep / check the file" instruction;
  completion arrives as a synthetic message.
- **File ownership**: the tool resolves the stem
  (`$tmp/images/<sessionID>/image_<id>` by default), replaces the extension
  with the detected format, re-checks deny rules before the write, and asks
  before replacing a *different* existing file.

Tests: `packages/core/test/tool-image-generate.test.ts` (643 lines) covers
fallback notes, variant validation, path/extension replacement, download limits
and permission ordering.

### 1.2 opencode — image wire protocols

- `packages/ai/src/image.ts`: normalized `ImageRequest {model, prompt, images?,
  n?, aspect?, resolution?, native?}` → `ImageResponse {images, usage?,
  providerMetadata?}`; events `image-partial` / `image` / `finish`; call surface
  `request/generate/stream/start/status/result/cancel`. `resolution` is a size
  tier (`1K`, `2K`, `4K`), `aspect` a ratio string.
- `packages/ai/src/protocols/openai-images.ts`: `DEFAULT_BASE_URL
  https://api.openai.com/v1`, `PATH /images/generations`, `EDIT_PATH
  /images/edits`. Native options `size` ("auto" | "WIDTHxHEIGHT"),
  `outputFormat`, `quality`, `background`, `moderation`,
  `outputCompression`, `partialImages`, `mask`. Response
  `data[].b64_json|url` plus echoed render `Settings` and token `usage`.
  Three input modes: `edits` (multipart `image[]` + `mask`, reserved form
  fields cannot be overridden), `json-edits` (JSON with data URLs, for hosts
  rejecting multipart), `references` (`input_references` on
  `/images/generations` for gateways without an edits endpoint).
- Model-aware size mapping (`sizes()` + `protocols/utils/image-sizing.ts`):
  DALL·E 2 → 256/512/1024 squares; DALL·E 3 → 1024², 1792×1024, 1024×1792;
  `gpt-image-1`/`chatgpt-image` → the 1024²/1536×1024/1024×1536 set;
  `gpt-image-2+` → free size with `multiple 16, maxEdge 3840,
  minPixels 655360, maxPixels 8294400, maxRatio 3`; unknown ids → `{multiple:
  16}`. `fit()` snaps to multiple, `nearest()` picks the closest listed size.
- `packages/ai/src/protocols/google-images.ts`: `DEFAULT_BASE_URL
  https://generativelanguage.googleapis.com/v1beta`, path
  `/models/{model}:generateContent`, body
  `{contents:[{role:"user",parts:[{text}, …inlineData]}],
  generationConfig:{responseModalities:["IMAGE"], imageConfig:{aspectRatio,
  imageSize}, thinkingConfig}}`; `0.5K` is sent as `512`; `n > 1` is rejected as
  `UnsupportedOperation` with a "call once per image" message; response images
  arrive as `candidates[].content.parts[].inlineData {mimeType, data}`.

### 1.3 codex — gating and artifacts

`codex-rs/core/src/tools/spec_plan.rs:885` `image_generation_available()` is a
five-condition AND, each condition a different kind of "can't serve this":

1. `config.features.enabled(Feature::ImageGeneration)`
2. account plan is not `PlanType::Free`
3. `turn_context.provider.capabilities().image_generation`
4. the active model's `input_modalities` contains `Image`
5. the provider is OpenAI-authenticated through the Codex backend
   (`uses_openai_actor_authorization()` or `requires_openai_auth` + backend auth)

Registration skips the executor when that returns false
(`spec_plan.rs:1811`, matching `ToolName::namespaced(ImageGenerationSettings::
NAMESPACE, IMAGEGEN_TOOL_NAME)`). The tool is namespaced
`image_gen.imagegen` (`ext/image-generation/src/lib.rs:8-10`).

Arguments (`ext/image-generation/src/tool.rs:109-145`): `prompt`, `gif`
(2–16 frames), `transparent_background`, `referenced_image_paths`
(max 5) **xor** `num_last_images_to_include` (1–5), with `deny_unknown_fields`.
Artifacts land at
`<save_root>/<GENERATED_IMAGE_ARTIFACTS_DIR>/<sanitized session>/<sanitized call>.<png|gif>`;
the model-facing hint (`ext/image-generation/src/artifact.rs:63`) says the image
is already displayed, that copying is allowed, and that re-rendering it as
Markdown is unnecessary. The tool description
(`ext/image-generation/imagegen_description.md`) spends most of its length on
*when not to call* and on edit-vs-create discipline.

### 1.4 ZCode — Seedream through the server

The `image-generation` plugin is **not** in the reviewed tree; its contract is
pinned by `apps/zcode-cli/docs/design/design-builtin-plugin.md:33` and
`apps/zcode-cli/packages/design-plugin/skills/design/references/image.md`:

- Tool `generate_image`, Seedream model, executed server-side through the
  `zcode-server` ToolHub.
- Parameters: `prompt` (required), `reference_image` (single; workspace path,
  `https://` URL, or `data:image/...`; png/jpeg/webp ≤ 10 MiB), `output_path`.
  *No* size, ratio, seed, mask, format or transparency parameter — orientation
  and background must be described in the prompt, and the skill file forbids
  promising exact pixels, alpha or format.
- Prerequisites: plugin installed and enabled, account on a Coding Plan linked
  to Z.ai; API-key-only access is refused in production with code `3001`
  (`design-builtin-plugin.md:35`).
- The tool writes the file itself, defaulting to `generated-images/`; the
  returned URL is temporary and must never be embedded; the watermark/AI label
  must be preserved.
- Failure handling is explicit and non-retrying: content-review failures may be
  retried once with a reworded prompt, timeouts may already have consumed quota
  and must not be resent.

### 1.5 Goa — existing substrate this plan builds on

| Capability | Location | Reuse |
| --- | --- | --- |
| Tool contract | `internal/agentic/tool.go` (`Tool`, `BaseTool`, `ResultTool`/`ContextTool`/`ContextResultTool`) | Implement `ContextResultTool` for cancellation + `ToolResult.Images` |
| Tool result images | `ToolResult.Images` in `internal/agentic/tool.go`, `appendToolResults` in `internal/agentic/agent_tools.go` | Generated file path → `Images` |
| Vision gating | `internal/agentic/provider/transform.go:58` (`downgradeImages`), `schema/image.go:83` (`DowngradeToolResultImages`) | Automatic; text-only models get `ToolImageOmittedPlaceholder` |
| Image encode/limits | `internal/agentic/provider/schema/image.go:22-32` (`MaxImageBytes` 4 MiB decoded, `MaxImageDimension` 8000), `:117` `EncodeImage`, `:167` `FitImage`, `:70` `SniffImageMime` | Attachment path, no new encoder |
| Progress events | `internal/agentic/agent_tools.go:413-427` (`WithProgress`/`ProgressFunc`), `agentic.ProgressFromContext` | Live "generating" status |
| Tool registry | `tools/registry.go`, registration in `internal/app/bootstrap_tools.go:35` / `:151` | Add a `registerImageGenTool` |
| Tool docs | `tools/*.short.md` / `*.long.md` via `//go:embed` (e.g. `tools/read_media.go:127`), `Documentable` in `docs/TOOLS.md` | Document the tool |
| Renderers | `internal/tuirender` (`ToolRenderer` at `:12`, `RenderContext` at `:69`), registration in `tui/register_renderers.go` | New renderer |
| Path policy | `internal/perms/path_policy.go` `PathPolicy.Decide`, `extractToolPaths`, `IsProtectedPath` | New tool case |
| Approval UX | `internal/app/tool_confirmation.go:23` `wireToolConfirmation`, `:76` `approvalKey`, `:91` `extractApprovalPaths` | New tool case |
| Concurrency | `internal/toolaccess/toolaccess.go` (`Access{ReadPaths, WritePaths, Category}`; `Conflict` = same non-empty category OR overlapping paths) | Declare access |
| Wire registry | `internal/agentic/provider/registry.go` `RegisterApiProvider` | Parallel image registry |
| Models/catalog | `internal/agentic/provider/schema/types.go:171` (`Model`, `InputTypes`, `IsVisionModel`), `models/api.json` (models.dev), `models/model_overrides.yaml` | Add output modalities |
| Config | `config/config_features.go:261` (`ToolsConfig`), `config/config_toolenabled.go:9`, `config/config_types.go:213/279`, `config/configs/default.yaml` (`config/defaults.go:15` embed) | New section |
| HTTP egress | `internal/netutil/fetcher.go:31`, `provider.NewStreamingHTTPClient()` | Image fetch + API calls |
| Read-tool precedent | `tools/readfile.go:76/112` (`include_image` → `ToolResult.Images`) | Same attachment mechanism |

---

### 1.6 kimi-code — no image generation (ruled out)

`../kimi-code` (a same-family terminal agent) has **no** image-generation path.
Only image *input* exists: the `image_in` capability, a `read-media-file` tool,
and ACP `image_url` conversion. The `image_generation` strings in its tree are
Codex rollout event names its **session importer** recognizes
(`packages/session-import/src/rollout.ts:181,187`), not a Kimi protocol.

Confirmed live against the provider this machine runs (`api.kimi.com/coding/v1`):
`GET /models` returns 6 models, **all** with `modalities.output == ["text"]` and
`supports_image_in/video_in: true` (vision input, not output), and
`POST /images/generations` answers
`404 {"error":{"message":"The requested resource was not found","type":"resource_not_found_error"}}`.

Consequence for this plan: no protocol row for Kimi; §7.8 maps that 404 shape to
`unsupported_option` (a host with no image API), and §20 records the ruling.

### 1.7 pi — three image APIs, and the two-route OpenRouter split

`../pi` ships a complete image layer (`packages/ai/src/`): a registry keyed by
API (`images-api-registry.ts`), per-API modules, and image models as a distinct
catalog type (`ImageModel{type:"image", output:[…]}`). Its three wire APIs:

| API | Route | Notable contract |
|---|---|---|
| `openrouter-images` | `POST {base}/images` | `{model, prompt, response_format:"b64_json", aspect_ratio?, resolution?, input_references?}`; `data[].b64_json` + required `media_type`; `usage.cost` may be reported directly |
| `openrouter-chat-images` | `POST {base}/chat/completions` | `{messages, stream:false, modalities:["image"…], image_config:{aspect_ratio, image_size}}`; images in `choices[0].message.images[].image_url`; `finish_reason` must be `stop`/`end` |
| `pi-image` | `POST {base}/image` | `{model, context, options}` → `{output:[text\|image blocks], usage?, responseId?}` |

Three lessons this plan adopts:

1. **OpenRouter has two image routes.** pi renamed `openrouter-images` →
   `openrouter-chat-images` in 1.8.0 and gave the old name back to `POST /images`
   (`packages/coding-agent/CHANGELOG.md:19`). Measured on the live service:
   `/api/v1/models` carries 12 image-output models (gemini/gpt-5-image families,
   chat-served) while `/api/v1/images/models` carries 67 (recraft, flux, seedream,
   mai — `/images`-served), with only 9 ids in both. One codec cannot reach both.
2. **Billing is per completed image**, so pi sends `maxRetries: 0`. Goa's image
   calls are at-most-once too (§7.7).
3. **Never guess a media type**, and select payloads by item type — the codex
   stream also carries reasoning `encrypted_content` base64 (§7.5).

Deliberate divergence: pi exposes generation only inside codemode scripts
(`models.generateImages` is a script global, not a tool). Goa has no codemode, so
`generate_image` is a Tool (§2.1), and pi's per-model `type` maps to Goa's
`output_types: [image]` (§5.3) — a *validation* device, never an *enablement*
one (§6).

## 2. Design decisions

### 2.1 One tool, not three

opencode exposes `generate_image` only; codex exposes `imagegen` with an
explicit create-vs-edit argument split; ZCode has one `generate_image` whose
semantics are "create, or edit when `reference_image` is set". Goa follows
opencode/ZCode: one tool, and *edit* is inferred from the presence of
`images`. Rationale: fewer schemas for the model to choose between, and the
distinction is already carried by the inputs.

### 2.2 Synchronous execution with progress, not background jobs

opencode's background-job UX exists because a generation can take minutes and
its agent loop must keep producing tokens. Goa's loop already supports
long-running tool calls (`bash`, `agent`, `verify`) with progress events and
`ctx` cancellation, and Goa's conversation is append-only — a *later* synthetic
completion message would insert a tool-result-shaped message after other
rounds, which is exactly the divergence pattern the cache rules forbid. So:
blocking call, `GENERATE_TIMEOUT` default 180 s (configurable), progress text
during the wait, cancellation via `ctx`.

### 2.3 The tool owns the file

All three sources agree. The model never receives base64 it must decode; it
receives a path it can `read` (Goa's `read` tool supports `include_image`, so
"look at what you made" is one cheap call), plus the image attached to the tool
result when the model is vision-capable.

### 2.4 Divergences resolved

| Question | opencode | codex | ZCode | Goa decision |
| --- | --- | --- | --- | --- |
| Size/aspect knobs | `aspect` + `resolution` tiers, native `size` | none | none | Expose `aspect` + `resolution` (tier) *and* a native `size` escape hatch, because Goa users configure arbitrary OpenAI-compatible gateways whose size sets differ (§7.2, §9) |
| Reference images | up to 8, paths or URLs | 5 paths, or "last N conversation images" | exactly 1 | Up to 4 (`max_input_images`), paths or http(s) URLs. No "last N conversation images": Goa's history is append-only and re-uploading earlier images is a cache-negative surprise |
| Transparency | native `background` | first-class `transparent_background` | forbidden to promise | Native `background` only (protocol-specific), documented in the long doc as provider-dependent; never promised in the result text |
| GIF | no | yes (`gif`, 2–16 frames) | no | Out of scope (needs a second output codec and an animation-aware renderer) |
| Default save location | `$tmp/images/<session>/image_<id>` (ephemeral) | `<save_root>/…/<session>/<call>.png` | `generated-images/` (project) | Project-relative `generated-images/` (usable by pages/docs immediately), `output_dir` configurable, `~/.goa/images/<session>/` when `save_root: session` (session id from a new context helper, §11.2) |
| Unavailable/unconfigured model | silent fallback + note | tool hidden | hard error from server | Tool stays enabled whenever a provider can serve images; the default model answers and a skipped entry is named in the result — never a silent substitution (§6, §10.3) |
| Who picks the model | model may choose (with a catalog) | product-pinned | config only | **The user owns the set and its priority; the agent may pick inside it.** `models` order = priority, `disabled_models` always subtracts, and the `model` param is an enum of the servable entries (§10) |
| Retry on content review | n/a | n/a | once, reworded | No automatic retry; the error text tells the model it may retry once with a reworded prompt (§7.8) |

---

## 3. Architecture

Four layers, each independently testable, dependencies pointing down:

```
┌──────────────────────────────────────────────────────────────┐
│ tools/imagegen (Tool)                                        │
│   schema · param validation · input-image loading ·          │
│   path resolution · save · ToolResult{Output, Images}         │
└───────────────┬──────────────────────────────────────────────┘
                  │ schema.ImageRequest
┌───────────────▼──────────────────────────────────────────────┐
│ provider/images (config-free registry)                       │
│   ImageProvider{API() Api; Capabilities() ImageCapabilities;  │
│                 Generate(ctx, Model, ImageRequest)            │
│                 (ImageResponse, error)}                       │
│   RegisterImageProvider / GetImageProvider                    │
│   APISupportsImageGeneration(api) bool                        │
│   DetectRoutes(ProviderSignature) []ImageRoute                │
│   RegisterDetector(Detector) · ModelSource                   │
└───────────────┬──────────────────────────────────────────────┘
                  │ HTTP
┌───────────────▼──────────────────────────────────────────────┐
│ provider/openai/images.go            → ApiOpenAIImages       │
│ provider/openai/responses_images.go  → ApiOpenAIResponsesImages│
│ provider/google/images.go            → ApiGoogleImages       │
│ provider/google/imagen.go            → ApiGoogleImagen       │
│ provider/openrouter/images.go        → ApiOpenRouterImages   │
│ provider/openrouter/images_chat.go   → ApiOpenRouterChatImages│
│ provider/images/{shared,sizing,params}.go   (codec helpers)   │
│ provider/images/detect.go            host → ImageRoute table  │
│ provider/images/discovery.go         ModelSource implementations│
└────────────────────────────────────────────────────────────────┘
```

The capability query lives with the model-set logic in the config-aware layer
(`imagegen.ImageGenAvailable(cfg *config.Config) (bool, string)` and
`imagegen.ModelSet(cfg)`, `tools/imagegen/resolve.go`), used both by the
bootstrap-time registration gate and by `generate_image` at call time. Capability
itself is decided by the protocol layer's `images.DetectRoutes` (§6.2), so the
tool never names a host. The provider layer stays config-free:
`images.APISupportsImageGeneration(api schema.Api) bool` is the only *protocol*
primitive it exports, plus the host detectors of §6.2. The query answers only "is
any configured provider able to serve images with the current credentials"; the
active chat model is not an input
(§6).

---

## 4. Package layout

New files (all paths relative to repo root):

```
internal/agentic/provider/schema/image_request.go   ImageRequest, ImageResponse,
                                                     ImageSettings, ImageAssetSpec,
                                                     ImageCapabilities, ImageError
                                                     taxonomy
internal/agentic/provider/schema/api.go               ApiOpenAIImages / ApiGoogleImages /
                                                      ApiGoogleImagen /
                                                      ApiOpenAIResponsesImages /
                                                      ApiOpenRouterImages /
                                                      ApiOpenRouterChatImages
                                                      constants (extend the existing
                                                      Api block — every Api value
                                                      lives here)
internal/agentic/provider/openrouter/images.go      openrouter-images protocol (§7.9:
                                                       POST /images, capability
                                                       descriptors, url|b64_json)
internal/agentic/provider/openrouter/images_chat.go openrouter-chat-images protocol
                                                       (§7.10: chat completions +
                                                       modalities, image_config,
                                                       message.images[])
internal/agentic/provider/openrouter/models.go       POST /images' discovery: GET
                                                       /images/models + GET /models
                                                       merge, route tagging (§10.2)
internal/agentic/provider/openrouter/images_test.go  httptest golden tests (both routes)
internal/agentic/provider/images/registry.go         ImageProvider interface,
                                                      Register/Get/Clear +
                                                      APISupportsImageGeneration
internal/agentic/provider/images/detect.go            ProviderSignature + Detector
                                                      registry + built-in host table
                                                      (openrouter/openai/google/
                                                      openai-codex → ImageRoute)
internal/agentic/provider/images/discovery.go         ModelSource interface +
                                                      OpenRouter catalog sources
                                                      (GET /images/models,
                                                      GET /models → image-output
                                                      ids); other hosts use their
                                                      route default
internal/agentic/provider/images/params.go            descriptor parsing
                                                      (enum/range/integer/boolean)
                                                      + pre-spend validation of
                                                      counts, formats, geometry,
                                                      background, references and
                                                      per-model options
internal/agentic/provider/images/params_test.go
internal/agentic/provider/images/shared.go           request/response codec helpers
                                                     (PostJSON/Post, auth, host
                                                     error message + code, base64
                                                     and url decode, input
                                                     resolution, native overlay)
internal/agentic/provider/images/sizing.go           aspect/resolution tiers →
                                                     pixel size (fit/nearest) and
                                                     the OpenAI model families
internal/agentic/provider/images/sizing_test.go
internal/agentic/provider/openai/images.go           openai-images protocol + init()
                                                     registration (input-mode
                                                     switch, quota code refine,
                                                     derived-size refine)
internal/agentic/provider/openai/images_body.go      generations / JSON-edit /
                                                     multipart-edit body builders
internal/agentic/provider/openai/images_decode.go    /images envelope decode
internal/agentic/provider/openai/images_test.go      httptest golden tests
internal/agentic/provider/google/images.go           google-images (generateContent)
                                                     protocol + init() registration
internal/agentic/provider/google/imagen.go           google-imagen (:predict) protocol
                                                     + init() registration
internal/agentic/provider/google/images_test.go      httptest golden tests (both
                                                     google protocols)
internal/agentic/provider/openai/responses_images.go  openai-responses-images (hosted
                                                     image_generation tool) codec
internal/agentic/provider/openai/responses_images_test.go
internal/agentic/session_context.go                  WithSessionID /
                                                     SessionIDFromContext (new:
                                                     tools may read the session id;
                                                     injected by agent_tools.go
                                                     alongside WithProgress)
internal/agentic/tool_retry.go                      bounded agent-loop retry for
                                                     retryable tool errors (new:
                                                     wires the existing
                                                     Tool.IsRetryable seam; §15)
config/config_imagegen.go                            ImageGenConfig + defaults +
                                                     validation + accessors
config/config_imagegen_test.go
config/configs/default.yaml                          tools.image_generation block
tools/imagegen/tool.go                             GenerateImageTool (Schema,
                                                     ExecuteContextWithResult)
tools/imagegen/params.go                            param structs + validation
tools/imagegen/inputs.go                            input-image loading
                                                     (path/URL/data URL), MIME sniff,
                                                     size caps
tools/imagegen/resolve.go                         model-set evaluation (allow/deny/
                                                      discovery/default) +
                                                      ImageGenAvailable + the
                                                      config-aware gate (§6, §10)
tools/imagegen/save.go                             stem/path resolution, extension
                                                     replacement, atomic write,
                                                     multi-file naming
tools/imagegen/renderer.go                          tuirender.ToolRenderer
tools/imagegen/generate_image.short.md              embedded tool doc
tools/imagegen/generate_image.long.md
tools/imagegen/*_test.go                            per-file tests
internal/app/bootstrap_tools.go                      registerImageGenTool wiring
internal/app/tools_reload.go                          hot-reload re-registration hook
                                                     (config watcher → re-run
                                                     registerImageGenTool; §6.3)
internal/app/tool_confirmation.go                    extractApprovalPaths case
internal/perms/path_policy.go                        extractToolPaths + ask case
tui/register_renderers.go                        renderer registration
internal/agentic/provider/models/model_overrides.yaml  curated output_types
docs/TOOLS.md, docs/CONFIGURATION.md, docs/PROVIDERS.md,
docs/USER-GUIDE.md, docs/ARCHITECTURE.md             documentation updates
```

Package choice notes:

- `tools/imagegen` is a subpackage (precedent: `tools/plan`, `tools/ask`) so the
  tool's nine concerns do not inflate `tools/` and each file stays inside the
  complexity budget (`gocognit ≤ 15`, `gocyclo ≤ 12`).
- Protocols live next to the chat providers that own the same credentials
  (`provider/openai`, `provider/google`), while codec helpers that both share
  live in `provider/images` to keep single responsibility per file.
- No new package under `internal/agentic/provider/protocol/`: that package is
  the *streaming chat* protocol set; image generation is request/response only.

---

## 5. Config and defaults

### 5.1 New config section

`config/config_imagegen.go`:

```go
// ImageGenConfig controls the generate_image tool. Three fields decide the
// model set (§10.1); none of them decide whether the tool exists — that is the
// provider capability gate (§6.1).
type ImageGenConfig struct {
    // Enabled is tri-state, and that is a correction to this plan's first
    // draft, which had `bool`. The tool ships ON, and the cascade merge copies
    // only non-zero fields, so a plain bool makes an explicit
    // `enabled: false` from a higher layer a silent no-op — exactly the trap
    // documented on Sessions.Retention. nil = not stated here.
    Enabled        *bool    `yaml:"enabled"`         // nil = true
    // AutoDetect fills the model set from the configured providers when Models
    // is empty (§10.2).
    AutoDetect     *bool    `yaml:"auto_detect"`     // nil = true
    // Models is the optional explicit set, "provider/model" refs. Non-empty →
    // it REPLACES detection; entry 0 is the default (§10.1).
    Models         []string `yaml:"models"`
    // DisabledModels subtracts from whatever the set would otherwise be,
    // including an explicit Models list. Accepts "provider/model", "provider/*"
    // or "provider". Explicit off wins (semantics mirror skills.disabled).
    DisabledModels []string `yaml:"disabled_models"`
    OutputDir   string `yaml:"output_dir"`   // default "generated-images"
    SaveRoot    string `yaml:"save_root"`    // "project" (default) | "session"
    MaxOutputs  int    `yaml:"max_outputs"`  // default 1  (requested count; n is sent verbatim when >1, §9 step 10)
    MaxInputImages int `yaml:"max_input_images"` // default 4
    MaxInputBytes  int `yaml:"max_input_bytes"`  // default 20 MiB
    TimeoutSeconds int `yaml:"timeout_seconds"`  // default 180
    DownloadTimeoutSeconds int `yaml:"download_timeout_seconds"` // default 30
    Jail        *bool  `yaml:"jail"`         // nil = inherit tools jail semantics
    Overwrite   string `yaml:"overwrite"`    // "ask" (default) | "always" | "never"
    DefaultAspect string `yaml:"default_aspect"` // default "1:1"
    DefaultResolution string `yaml:"default_resolution"` // default "1K"
    ImageCostUSD float64 `yaml:"image_cost_usd"` // optional per-image cost, 0 = unknown
}
```

Wiring into the existing tree:

- `config/config_features.go:261` `ToolsConfig` gains
  `ImageGeneration ImageGenConfig \`yaml:"image_generation"\``.
- `config/config_toolenabled.go:9` `ToolEnabledConfig` gains **nothing**. That
  struct exists for tools whose enable/disable has no other natural home
  (`Verify`/`PythonEnabled`/`Agent`); image generation has a config block, so
  the block owns the flag. A second `tools.enabled.image_generation` switch
  would be a redundant kill path that can disagree with the first.
- `config/config_validate.go`: reject `max_input_images < 0`,
  `timeout_seconds < 5`, non-positive `max_input_bytes`, `overwrite` outside
  `{ask, always, never}`, `save_root` outside `{project, session}`, a
  relative `output_dir` that escapes the project (`..`), `max_outputs` outside
  `1..4` (per-call image count bound), and `default_aspect`/
  `default_resolution` outside the tool enums (§8). An *empty* `models` list is
  **not** a validation error — it means detection (§10.1/§10.2); the way to keep
  the tool off is `enabled: false`, which surfaces as a gate reason (§6.1)
  rather than a config failure that would block unrelated work. Individual
  entries are validated though: each must be a well-formed `provider/model` ref,
  duplicate refs are rejected (priority would be ambiguous), and the same holds
  for `disabled_models` (a `provider`, `provider/*` or `provider/model` ref, no
  duplicates).
- Cascade: embedded → `~/.goa/config.yaml` → `.goa/config.yaml` →
  `.goa/config.local.yaml` → `GOA_TOOLS_IMAGE_GENERATION_*` env → flags.
  Env overrides come free for scalar fields (`enabled`, `output_dir`,
  `timeout_seconds`, …) via the existing reflection walker
  (`config/loader_overrides.go`, single-underscore nesting, e.g.
  `GOA_TOOLS_IMAGE_GENERATION_ENABLED=false`). The walker has **no slice
  support**, so `models` is *not* env-overridable; `models` must be set in
  YAML. If list env overrides are wanted later, that is a loader feature,
  not part of this plan.

### 5.2 Embedded defaults

`config/configs/default.yaml` (after the `webfetch:` block, before `enabled:`):

```yaml
  image_generation:
    # Master switch for the generate_image tool. It is the ONLY switch that
    # hides the tool when a provider can serve images (§6.1).
    enabled: true
    # Discover image models from the configured providers when `models` is
    # empty (default). With any image-capable provider the tool is enabled and
    # every model may call it (§6).
    auto_detect: true
    # Ordered model set, as "provider/model" refs. Non-empty REPLACES
    # detection; entry 0 is the default and the order is the priority. The
    # agent may pass any entry as the tool's `model` argument, and nothing else.
    models: []
    # e.g.
    # models:
    #   - openai/gpt-image-1              # default (highest priority)
    #   - openrouter/google/gemini-3-pro-image
    #   - openai/gpt-image-1-mini         # cheapest last resort
    # Models to switch OFF, whatever source would have offered them. Accepts
    # "provider/model", "provider/*" or "provider". Explicit off wins.
    disabled_models: []
    # e.g. disabled_models: [recraft, "openrouter/*", openai/dall-e-2]
    # Where generated images are written. Relative paths resolve under the
    # project directory; absolute paths must be inside the jail when
    # tools.bash.jail is on.
    output_dir: generated-images
    # "project" writes under output_dir; "session" writes to
    # ~/.goa/images/<session-id>/ and keeps the working tree clean.
    save_root: project
    # Requested image count per call. When >1 each image is saved as its own
    # file (image_<ulid>-1.png, image_<ulid>-2.png, …) and the result text
    # lists every file. Providers that reject n>1 surface an error naming
    # the limit (§7.3, §7.4).
    max_outputs: 1
    max_input_images: 4
    max_input_bytes: 20971520
    timeout_seconds: 180
    download_timeout_seconds: 30
    # jail: inherit (unset), or force true/false for image paths only.
    overwrite: ask
    default_aspect: "1:1"
    default_resolution: "1K"
    # Optional per-image price for the cost line (USD). 0 = unknown.
    image_cost_usd: 0
```

### 5.3 Provider declaration and optional output metadata

Enablement needs **no model vocabulary at all** (§6): a provider that declares an
image `api:` — or matches a host detector — makes the tool available, and the
answer is the route's default model when nothing else is configured. The
provider entries therefore need no new fields: the existing `api:` selects the
protocol, and the image protocol values are `openai-images` / `google-images` /
`google-imagen` / `openai-responses-images` / `openrouter-images` /
`openrouter-chat-images` (`config/config_types.go:213`). `base_url`/`endpoint`,
`api_key`, `headers`, `timeout`, `max_retries` and `extra` are all reused as-is,
so an image generator is configured with the same vocabulary as a chat model.

Two optional layers sit on top, both about *which model answers* (§10): the
user's `models`/`disabled_models` lists, and one metadata field that also feeds
detection:

```go
    // OutputTypes lists the content kinds this model can produce: text
    // (default) and/or image. Display metadata, and the discovery hook (§10.2):
    // a user-declared model with output_types: [image] joins the discovered set.
    // It never gates the tool — that is provider capability (§6.1).
    OutputTypes []string `yaml:"output_types,omitempty"`
```

Example user config — an explicit `models` list is optional, and the provider
block alone is enough:

```yaml
providers:
  - id: openai
    api: openai-images          # mandatory: it selects the image protocol
    endpoint: https://api.openai.com/v1
    api_key: ${OPENAI_API_KEY}
  - id: openrouter
    api: openrouter-images      # §7.9
    endpoint: https://openrouter.ai/api/v1
    api_key: ${OPENROUTER_API_KEY}
  - id: local-ark            # any OpenAI-Images-compatible host
    api: openai-images
    endpoint: https://ark.example.com/api/v3
    api_key: ${ARK_API_KEY}
  # The chat model is irrelevant to generate_image: the model below can be a
  # local text-only LLM and image generation still works.
  - id: lmstudio
    api: openai-completions
    endpoint: http://localhost:1234/v1

# Models are top-level entries pointing at their provider (ProviderConfig has
# no models: list):
models:
  - id: qwen3-8b
    provider: lmstudio
    model: qwen3-8b
  - id: gpt-image-1            # optional declaration; the model set can
    provider: openai           # also reference undeclared provider/model
    model: gpt-image-1         # refs directly

tools:
  image_generation:
    # OPTIONAL. Non-empty = the whole selectable set, in priority order (first
    # entry is the default). Refs are "provider/model" where provider is a
    # ProviderConfig id and model is the wire model id — no ModelConfig entry is
    # required. Omit the list entirely to let discovery fill it (§10.2).
    models:
      - openai/gpt-image-1
      - openrouter/google/gemini-3-pro-image
      - local-ark/seedream-4
    # OPTIONAL. Subtract from whatever the set would be; explicit off wins.
    disabled_models:
      - openai/dall-e-2
```

`endpoint` is the primary host key (`ProviderConfig.Endpoint`); `base_url` still
works and *overrides* it, so both spellings resolve. `api:` is **mandatory** when
the host is not a recognised family: it is the only thing that selects one of
the image protocols. A recognised family (`openrouter`, `openai`, `google`, and
`openai-codex` once §7.5's fix lands) needs no `api:` on the provider — the
detector supplies the route (§6.2). `api_key`, `headers`, `timeout`,
`max_retries` and `extra` reuse the existing vocabulary unchanged.

Out of the box (empty `models:`, `auto_detect` on, no curated image catalog) the
gate is **open for any image-capable provider**: `openrouter` is detected from
its host family and serves `google/gemini-3-pro-image` by default, a Codex OAuth
account serves the hosted tool, and a plain text-only setup (no provider with an
image capability) keeps the tool hidden at no cost. A mis-declared `api:` is the
one configuration that fails late — the host's own 404 maps to
`unsupported_option` naming the provider (§7.8).

Phases 1, 2 and 5b ship six protocol implementations (`openai-images`,
`openrouter-images`, `openrouter-chat-images`, `google-images`, `google-imagen`,
`openai-responses-images`); every additional
host is configuration, because the protocols take `base_url` and pass unknown
native options through (`native:`/`extra`), matching how `provider/openai`
already serves many hosts from one code path.

---

## 6. Capability detection

The rule is deliberately simple, **on by default**, and stated as a product
requirement:

> If the user has **any** provider that can serve images, `generate_image` is
> enabled — and **any** model may call it, whichever chat model is active and
> whether or not that model can see images. If no provider can serve images, the
> tool does not exist.

Nothing has to be switched on: an OpenAI, Google, OpenRouter or Codex-account
user gets the tool without touching config, and one switch turns it off globally
(§6.1). Enablement changes when the *config* changes, never when the user
switches chat model.

Two things this rule separates that the previous draft conflated:

- **Enablement** (this section) is a property of the *providers*. It never
  depends on a non-empty model list: a provider that declares an image `api:` —
  or is a known image-capable host family — is enough, and if discovery finds no
  model the route's default model is used (§10.3).
- **Selection** (§10) is a property of the *model set*, which the user controls
  completely: list, enable, disable (`models` / `disabled_models` /
  `auto_detect`, §5.1). That decides which model answers, never whether the tool
  exists.

### 6.1 The gate

```go
// ImageGenAvailable is the single source of truth for the tool gate
// (tools/imagegen/resolve.go). It takes no active model: the chat model is not
// an input to this decision.
func ImageGenAvailable(cfg *config.Config) (bool, string)
```

Conditions, cheapest first; each failure returns the human-readable reason the
user sees in the tool listing and in an `unavailable` tool error:

1. `cfg.Tools.ImageGeneration.Enabled` — the single global kill switch (default
   true). When false the tool is not registered, so it also disappears from
   `tool_search` (§6.5). Reason: `"tools.image_generation.enabled is false"`.
2. At least one configured provider is **image-capable**. Cheap and config-only
   (no network, no catalog):
   - its `api:` is an image protocol (`openai-images`, `google-images`,
     `google-imagen`, `openai-responses-images`, `openrouter-images`,
     `openrouter-chat-images`), **or**
   - it matches a registered host detector
     (`images.DetectRoutes(ProviderSignature{Name, API, Endpoint})`, §6.2) —
     `openrouter` (both routes), `openai` (`/images/generations`), `google`
     (`:generateContent`, `:predict`), `openai-codex` (hosted `image_generation`
     tool).
   Else: `"no configured provider can serve images (add one with api:
   openai-images | google-images | google-imagen | openai-responses-images |
   openrouter-images | openrouter-chat-images, §7)"`.
3. That provider's **credentials resolve** (`ProviderConfig.APIKey`, or
   `provider.GetEnvAPIKey`, or stored OAuth for `openai-codex`) — else
   `"provider <id> can serve images but has no credential"`.
4. `disabled_models` does not empty the set (§10.1) — else
   `"every image model is disabled by tools.image_generation.disabled_models"`.
5. Jail consistency: `tools.bash.jail` on with an absolute `output_dir` outside
   the project — config validation catches it at load (§5.1); this is defence
   in depth for hot-reloaded configs.

Notice what is **not** a condition: a non-empty model list, a catalog entry, or
the active chat model. The gate is a pure function of provider capability plus
one switch, which is why it is stable across model switches and cheap enough to
run on every config reload.

What the gate deliberately does **not** consult:

- the active chat model's `output_types`, `input_types` or `IsVisionModel`;
- any catalog entry (`model_overrides.yaml`, `api.json`) for a specific model;
- providers other than through the two capability checks above.

Consequence worth stating explicitly: a user on a local text-only chat model,
with an image provider configured, can generate images. The result carries the
file path as text; the attachment degrades to `ToolImageOmittedPlaceholder`
(`transform.go:58`) for a text-only chat model, and the result text tells the
model to `read` with `include_image: true` if it wants to see the file (§8.1,
§13).

Contrast with codex (`spec_plan.rs:885`), which ANDs five conditions including
model modality and OpenAI-backend auth. That shape is right for a hosted,
entitlement-based product; Goa's rule must hold for any host a user configures,
so provider capability plus credentials is the whole gate.

### 6.2 Host detection (how a provider becomes image-capable)

Capability lives with the protocols, not in the tool: a `Detector` maps a
provider signature to the routes that host serves, and each route carries the
wire API plus a `ModelSource` (§10.2). Detectors are registered from `init()` in
`provider/images/detect.go`, so a new host is one small function, no switch
statement anywhere:

```go
// provider/images/detect.go — config-free.
type ProviderSignature struct {
    Name     string // ProviderConfig.Name / ID, e.g. "openrouter", "openai-codex"
    API      string // ProviderConfig.API, when the user pinned a protocol
    Endpoint string // ProviderConfig.Endpoint (BaseURL already applied)
}

type ImageRoute struct {
    API          schema.Api // one of the image protocol constants (§7.1)
    Source       ModelSource // nil = static defaults only
    DefaultModel string      // used when discovery returns nothing (§10.3)
}

type Detector func(ProviderSignature) []ImageRoute

func RegisterDetector(d Detector)                    // init() per host family
func DetectRoutes(sig ProviderSignature) []ImageRoute // union of registered
```

Built-in detectors, all verified against live services:

| Host | Routes | Default model | Discovery |
|---|---|---|---|
| `openrouter` (`openrouter.ai`) | `openrouter-images` **+** `openrouter-chat-images` | `google/gemini-3-pro-image` (chat route) | `GET /images/models` ∪ `GET /models` filtered on `output_modalities ∋ image` (§10.2) |
| `openai` (`api.openai.com`) | `openai-images` | `gpt-image-1` | curated `model_overrides.yaml` families |
| `google` (`generativelanguage…`) | `google-images`, `google-imagen` | `gemini-3-pro-image` | curated `imagen-*` / `gemini-*-image` |
| `openai-codex` (`chatgpt.com/backend-api`) | `openai-responses-images` | the provider's active model | none (the chat model generates) |
| *anything else* with `api: <image protocol>` | that protocol | its `default_model` | curated families for that protocol |

Notes that come from measurement rather than assumption:

- `openrouter` gets **two** routes because the service has two image endpoints
  (§7.9, §7.10): 67 models on `POST /images`, 12 chat-served image-output models
  of which 9 appear in both listings. A model id therefore carries a route tag;
  picking the wrong codec answers 404 or returns text, not an image.
- `openai-codex` is image-capable with **no chat-transport change** (verified: an
  OAuth codex account answers 200 and streams a PNG). The earlier reading — that
  `convertResponsesTools` needed a hosted-tool branch first — is withdrawn: the
  image codec posts its own Responses body, so the detector can claim the route
  on its own (§7.5).
- A provider that declares `api: openai-images` explicitly is honoured even on an
  unknown host: an explicit protocol beats detection (the user is stating what
  the host speaks), and a wrong declaration surfaces as `unsupported_option` from
  the host's own 404 (§7.8), not as a silent skip.

### 6.3 Registration and refresh

`internal/app/bootstrap_tools.go`:

```go
func registerImageGenTool(reg *tools.ToolRegistry, cfg *config.Config, projectDir string) bool
```

Called from `registerTools` (after `registerWebFetchTool`) and on config reload
— **not** on chat-model switch, because the gate does not depend on the chat
model. Refresh semantics:

- **Hot reload needs a new hook** (the config watcher never re-runs
  `registerTools` today — it is bootstrap-only). `internal/app/tools_reload.go`
  subscribes to the existing config-watch callback (`internal/app/subsystems.go`
  hot-reload path) and re-runs `registerImageGenTool`, which recomputes the gate
  and calls `reg.Register`/`reg.Unregister` under the registry lock (the lock
  already supports live registration — `registry_test.go` reentrancy tests). No
  *other* tool is re-registered; the hook is scoped to gates that depend on
  config, of which `generate_image` is the first.
- The tool's `Schema()` returns a static map (no re-entrant registry reads),
  unlike `ToolSearchTool`.

### 6.4 Failure when unavailable

If the model calls `generate_image` when the gate says no (stale prompt, shared
session, config edited mid-session), `Execute` fails fast with
`ToolError{Type: "unavailable"}` naming the missing condition and the config
snippet that fixes it — never a panic, never a silent no-op, and never a network
call.

### 6.5 Search exposure (`tool_search`)

`generate_image` ships a multi-hundred-byte schema that almost no request needs,
so it joins the deferred set rather than the eager block — the same treatment
`webfetch`, `verify`, `python` and `schedule_*` already get
(`tools/deferred.go`, one marker method per tool):

```go
// Deferred withholds the schema from the eager block; the model pulls it in
// through tool_search (select:generate_image) on first use.
func (*GenerateImageTool) Deferred() bool { return true }
```

Mechanics (verified against the existing loader):

- The deferred set is discovered by marker method, and `tool_search`'s
  description embeds the compact name-only catalog of that set
  (`tools/tool_search.go:57-80`: `NewToolSearchTool(reg)`, catalog derived from
  the live registry on every access). `tool_search` itself stays eager via
  `IsDeferredToolLoader`.
- Registering the tool in `registerImageGenTool` is enough for it to appear
  there — no second registration, and no separate catalog file.
- The tool's `Schema().Description` is written for keyword discovery ("image,
  illustration, picture, logo, poster, edit an image, generate an image"), so a
  natural-language `tool_search` query finds it without the exact name.
- Before the model loads it, a direct call gets the standard deferred-redirect
  error naming the remedy (`select:generate_image`) — the same contract the
  deferred-python tests assert.
- When the gate closes (§6.1) the tool leaves the registry, so it also
  disappears from the `tool_search` catalog and from the eager block: one switch
  (`tools.image_generation.enabled: false`) removes it everywhere.
- Consequence for prompt caching: the schema appears only after a
  `tool_search` load, which sets `Meta[MetaLoadTools]` and appends the schema to
  the loaded tail (`internal/agentic/tool.go:38-42`). That is an append to the
  outgoing tool set, not a rewrite of conversation history, so the append-only
  cache rule holds.

---

## 7. Wire protocols

### 7.1 Type layer

`internal/agentic/provider/schema/image_request.go`:

```go
type ImageAssetSpec struct {
    // Exactly one of Path / URL / Data is set.
    Path string
    URL  string
    MimeType string
    Data []byte
}

type ImageRequest struct {
    Model      string   // wire model id; empty = the route's default (§10.3)
    Prompt     string
    Images     []ImageAssetSpec
    N          int      // requested image count; 1 unless the tool allows more
    Aspect     string   // "1:1", "16:9", "9:16", "4:3", …
    Resolution string   // "1K", "2K", "4K", "0.5K"
    Size       string   // native "WIDTHxHEIGHT" or "auto"; mutually exclusive with Aspect/Resolution
    OutputFormat string // "png" | "jpeg" | "webp"; empty = provider default
    Background   string // "auto" | "opaque" | "transparent"; empty = provider default
    Native       map[string]any // pass-through provider options
}

func (r ImageRequest) Count() int  // N defaulted to 1
func (r ImageRequest) HasEdits() bool

type ImageResponse struct {
    Images []ImageAsset  // detected MIME + bytes + optional width/height
    Text   string        // prose the host returned beside the images (§7.10)
    Usage  map[string]any // provider usage, surfaced in the cost line
    Rendered ImageSettings // provider-echoed format/size/quality when present
}

type ImageSettings struct {
    Format  string // echoed output format, e.g. "png"
    Size    string // echoed size, e.g. "1536x1024"
    Quality string // echoed quality tier when the host reports one
}

type ImageAsset struct {
    Data []byte
    MimeType string
    Width, Height int // 0 when unknown
    RevisedPrompt string // per-image host rewrite (§7.5)
}

// ImageCapabilities declares what one ImageProvider implementation supports,
// so the tool can validate before spending and generate an accurate schema
// (Open/Closed: a new protocol declares its own capabilities; the tool layer
// never switches on provider names).
type ImageCapabilities struct {
    Edits bool     // accepts input images (edit/reference)
    Multi bool     // accepts N > 1
    Size  bool     // accepts native WIDTHxHEIGHT
    Aspect bool    // accepts an aspect ratio ("1:1", "16:9")
    Resolution bool // accepts a resolution tier ("1K", "2K", "0.5K"),
                   // natively or by lowering it onto a pixel size
    Background bool // honors Background
    Formats []string // accepted OutputFormat values
    MaxN  int      // upper bound for N when Multi
    MaxReferences int // accepted input images when Edits (0 = derived from Params)
    // Params is the per-model parameter domain as the provider publishes it
    // (§7.9: OpenRouter's `supported_parameters`). A key MISSING here is
    // unsupported for this model: sending it is `unsupported_option` before a
    // byte goes out. nil = unknown, and unknown fails closed for options the
    // caller set explicitly.
    Params map[string]ParamSpec
}

// ImageModelRef identifies one selectable image model: the provider the user
// configured, the wire model id, the route that serves it, and the parameter
// domain for that model. The tool layer builds these from config and discovery;
// the provider layer never sees a config type.
type ImageModelRef struct {
    Provider string              // ProviderConfig.ID, e.g. "openrouter"
    Model    string              // wire model id, e.g. "google/gemini-3-pro-image"
    API      schema.Api          // the route: which codec answers (Open/Closed)
    Params   map[string]ParamSpec // nil = unknown (fail closed, see above)
    Default  bool                 // the route's default when nothing is configured
}

// ParamSpec is one parameter's accepted domain, normalized from the provider's
// own descriptor syntax (open/closed: the descriptor is data, never a switch).
type ParamSpec struct {
    Kind   ParamKind // enum | range | bool | open
    Values []string  // Kind == ParamEnum: accepted values, in provider order
    Min    int       // Kind == ParamRange (0 = unbounded below)
    Max    int       // Kind == ParamRange (0 = unbounded above)
}

type ParamKind int

const (
    ParamEnum ParamKind = iota
    ParamRange
    ParamBool
    // ParamOpen: "supported, domain unpublished". Measured on OpenRouter,
    // the descriptor type `boolean` is this, not ParamBool — it sits on `seed`
    // (an integer) and `size` (a `WIDTHxHEIGHT` string) and marks presence
    // only (§7.9). Mapping it to ParamBool would reject the values the host
    // accepts.
    ParamOpen
)

// The generic primitives every codec and the tool share: one place where a
// descriptor turns into a decision or into error-message text.
func EnumParam(values ...string) ParamSpec
func RangeParam(min, max int) ParamSpec
func BoolParam() ParamSpec
func OpenParam() ParamSpec
func (p ParamSpec) Accepts(value string) bool // strings in: that is what JSON args carry
func (p ParamSpec) Domain() string            // "one of {1K, 2K, 4K}" | "1–4" | "true/false" | "any value"

func (c ImageCapabilities) HasParam(key string) bool
func (c ImageCapabilities) Param(key string) (ParamSpec, bool)
func (c ImageCapabilities) SupportsFormat(format string) bool // "" (host default) always ok

func SortedParamKeys(params map[string]ParamSpec) []string // stable order for schema/messages
```

Errors use a closed taxonomy so the tool can render actionable text without
string matching — `schema.ImageError{Kind, Provider, Status, Detail, Code,
Option, Accepted, RetryAfter, Err}` with
`Kind` ∈ `auth | rate_limit | content_policy | invalid_request |
unsupported_option | insufficient_quota | server | network | no_image`,
mirroring the intent of `provider-error.ts`/`classifyProviderFailure` in opencode
but as a Go type. Three pieces keep the taxonomy from leaking outward:

- `Error()` is the *diagnostic* half — what failed, where, and the host's own
  words, never truncated (`Detail`, falling back to the wrapped `Err` so a codec
  cannot lose the host's message).
- `Code` is the host's machine-readable error code, verbatim, filled by
  `images.ErrorCode` from whichever spelling the envelope uses (`error.code`,
  `error.status`, `error.type`, a top-level `code`). It exists because a status
  is genuinely ambiguous — OpenAI answers *both* a spent balance and a rate limit
  with 429 — and classifying on prose is how the wrong advice reaches the user.
  `Diagnostic()` exposes `Detail`-or-`Err` for a codec that re-classifies an error
  and must keep the host's words.
- `Advice(tool string)` is the *next action* half, in the caller's voice. It is
  a method rather than part of the message text precisely because `§7.7` makes
  the tool at-most-once: the retry hint a retry loop would otherwise produce has
  to be spoken by whoever owns the tool name. Every kind returns a non-empty
  next action.
- `KindForStatus(httpStatus)` is the *default* classification for codecs, and
  `Kind.Retryable()` documents intent without ever driving an automatic retry.
  A host that refines the default (OpenRouter's 403 `Key limit exceeded` →
  `insufficient_quota`, not `auth`) overrides `Kind` in its codec; no string
  matching lives in shared code.

### 7.2 `openai-images`

Provider: `internal/agentic/provider/openai/images.go`, registered via
`provider.RegisterImageProvider(&OpenAIImagesProvider{})` in `init()` (same
pattern as `provider/openai/provider.go:34`).

- Endpoints (relative to `BaseURL`, default `https://api.openai.com/v1`):
  - create: `POST /images/generations`
  - edit, multipart (owned bytes, the OpenAI-documented shape):
    `POST /images/edits`, `multipart/form-data`
  - edit, JSON fallback for hosts that reject multipart (opencode's
    `json-edits` mode): `POST /images/edits` with the images inlined as data
    URLs in a JSON body
  - gateways with no `/images/edits` at all (opencode's `references` mode):
    `POST /images/generations` with `input_references`
- Request body (JSON path):
  ```json
  {
    "model": "gpt-image-1",
    "prompt": "…",
    "n": 1,
    "size": "1536x1024",
    "output_format": "png",
    "background": "opaque",
    "quality": "high",
    "response_format": "b64_json"
  }
  ```
  `response_format` is **model-family-aware**, not host-aware:
  `dall-e-2`/`dall-e-3` default to `url` responses, so the codec always sends
  `response_format: "b64_json"` for them (URLs expire and cost a second
  round trip); `gpt-image-*`/`chatgpt-image*` always return base64 and reject
  or ignore `response_format`, so the field is never sent for that family. A
  provider config `extra.response_format: null` drops the field for any other
  host that rejects it (opencode does the same via `nativeOptions`).
- Multipart path (owned bytes only): fields `model`, `prompt`, `n`, `size`,
  `output_format`, `background`, `quality`, plus `image[]` per input (filename
  `image-<i>`) and optional `mask`. Reserved field names
  (`model`, `prompt`, `image`, `image[]`, `images`, `mask`) cannot be overlaid
  by `Native`, matching opencode's `RESERVED_FORM_FIELDS` guard.
- Response decode: `data[].b64_json` preferred, `data[].url` accepted (fetch the
  URL through `netutil` with a bounded body). Echoed `size`/`output_format`
  become `ImageResponse.Rendered`; `usage` (`input_tokens`, `output_tokens`,
  `input_tokens_details.image_tokens` for input images and
  `output_tokens_details.image_tokens` for generated pixels) is copied
  verbatim.
- Size mapping (`provider/images/sizing.go`), ported from opencode's
  `image-sizing.ts` + `sizes()` table, and unit-tested against the same
  expectations:
  - `Aspect` + `Resolution` → pixel size via `fit()` (tier area ÷ aspect, snapped
    to `multiple`, clamped by `maxEdge`/`minPixels`/`maxPixels`/`maxRatio`).
  - Known fixed-list families use `nearest()`: `dall-e-2` (256/512/1024
    squares), `dall-e-3` (1024², 1792×1024, 1024×1792), `gpt-image-1`,
    `chatgpt-image*` (1024², 1536×1024, 1024×1536).
  - `gpt-image-2+` (`multiple 16, maxEdge 3840, minPixels 655360,
    maxPixels 8294400, maxRatio 3`).
  - Unknown model ids fall back to `{multiple: 16}`, and if the host rejects the
    computed size the error surfaces as `unsupported_option` with the pixel size
    in the message, so the model can retry with `size`.
  - `Size` set together with `Aspect`/`Resolution` is an `invalid_request` error
    (explicit beats implicit, and silently ignoring one is worse).
- **Host switches (`ImageEndpoint.Options`).** The three input modes are not
  sniffed or probed; the provider's config `extra` sets one switch, which the
  tool layer copies into `ImageEndpoint.Options` and this codec alone interprets:
  - `image_input: edits` (default) — owned bytes to `/images/edits` as
    `multipart/form-data`;
  - `image_input: json-edits` — the same edit as JSON with data URLs, for hosts
    that serve the path but reject multipart;
  - `image_input: references` — every request stays on `/images/generations`
    with `input_references`, for gateways with no edits endpoint.
  Any other value is an `invalid_request` naming the accepted three. A request
  with no input images never leaves the create path, and a `mask` without an
  input image is an `invalid_request` (the create body has no mask field, so the
  option would otherwise be silently dropped). The same switch bag is available
  to every other codec (`google-images` reads none today), which is why it lives
  on `ImageEndpoint` and not on a protocol-specific type.
- **Multipart shapes are pinned by a golden test**, including one rule the
  reference implementation gets away with but OpenAI's API does not: every part
  filename carries the extension the sniffed MIME type warrants (`image-0.png`),
  because `/images/edits` rejects an upload whose name has no image extension.
- **A rejected *derived* size is `unsupported_option`, not `invalid_request`.**
  When the caller asked for `aspect`/`resolution` and the codec picked the
  nearest legal pixel size, a 400 from the host is reclassified with the
  computed `WIDTHxHEIGHT` in the message — that pixel size is the one fact the
  model can act on. A size the caller spelled out is left as
  `invalid_request`: it was their value, not a guess.
- **Balance vs rate limit is decided by the host's machine-readable code, not
  the status.** `ImageError.Code` records `error.code`/`error.status`/
  `error.type` from the host envelope (see `images.ErrorCode`); a 429 or 403
  whose code is `insufficient_quota` (or a sibling billing code) is
  `insufficient_quota`, whose advice is a config fix rather than a wait. Nothing
  greps the prose.

### 7.3 `google-images`

Provider: `internal/agentic/provider/google/images.go`.

- Endpoint: `POST {BaseURL}/models/{model}:generateContent`, default base
  `https://generativelanguage.googleapis.com/v1beta`.
- Body:
  ```json
  {
    "contents": [{"role": "user", "parts": [
      {"text": "…"},
      {"inlineData": {"mimeType": "image/png", "data": "…"}}
    ]}],
    "generationConfig": {
      "responseModalities": ["IMAGE"],
      "imageConfig": {"aspectRatio": "16:9", "imageSize": "1K"}
    }
  }
  ```
- `Aspect` → `imageConfig.aspectRatio`; `Resolution` → `imageConfig.imageSize`
  uppercased, with `0.5K` sent as `512` (Google rejects `0.5K`).
- `Size` is `unsupported_option` for this protocol; `N > 1` is
  `unsupported_option` with "call once per image".
- Decode: walk `candidates[].content.parts[]`, take `inlineData` parts, sniff the
  MIME from the bytes (never trust `mimeType` alone — `SniffImageMime` in
  `schema/image.go:70` is the single authority), and surface
  `usageMetadata` (`promptTokenCount`, `candidatesTokenCount`,
  `totalTokenCount`) in the cost line.
- A candidate whose `finishReason` is not `STOP` and that carries no
  `inlineData` maps to `content_policy` (with `finishMessage`) or `no_image`.

### 7.4 `google-imagen`: `predict`

Imagen models on the Generative Language / Vertex APIs use a different endpoint
and body from Gemini image generation, so they are a second Google protocol
rather than a special case inside §7.3.

- Endpoint: `POST {BaseURL}/models/{model}:predict` (Vertex also accepts
  `endpoints/{id}:predict`; accept an `endpoints/`-prefixed model id verbatim,
  the same rule opencode's Vertex predict protocol uses at
  `protocols/google-vertex-predict-embeddings.ts:109`).
- Body:
  ```json
  {"instances": [{"prompt": "a lighthouse at dusk"}],
   "parameters": {"sampleCount": 1, "aspectRatio": "3:2"}}
  ```
- Response: `predictions[]` with `bytesBase64Encoded` + `mimeType`; each decodes
  to an `ImageAsset` with the MIME sniffed from bytes (`SniffImageMime`), so a
  mislabelled prediction cannot poison the saved extension.
- `Resolution` tiers and `size` are `unsupported_option` here: Imagen exposes
  `aspectRatio` (and, on newer revisions, a sample-size field). The provider
  declares `ImageCapabilities{Aspect: true, Resolution: false, Size: false,
  Multi: true, MaxN: 4,
  Edits: false}`; per-revision extra fields come from the provider's
  `extra`/`Native` pass-through, and a host rejection surfaces as
  `unsupported_option` naming the field — never a silently dropped
  parameter.
- `N > 1` maps to `sampleCount`, bounded by `ImageCapabilities.MaxN` (§7.1;
  Imagen accepts up to 4).
- Reference images: `:predict` does not take them → `unsupported_option` telling
  the model to pick a Gemini image model from the `model` enum for edits.
- Selected by `api: google-imagen`; the exact field set of the deployed revision
  is confirmed against that API's docs in phase 2 and pinned by a golden-body
  test. **Auth caveat:** the Gemini API (`generativelanguage.googleapis.com`)
  accepts the `x-goog-api-key` header Goa already sends; Vertex
  (`*.aiplatform.googleapis.com`) requires an OAuth2 access token derived
  from a service account. The `google-imagen` provider ships with API-key
  auth only; Vertex-style hosts work only when a token is supplied through
  `headers` (e.g. `Authorization: Bearer ${VERTEX_TOKEN}` produced out of
  band) — documented, tested with a fake header, and not a supported
  first-class auth path in this plan.

### 7.5 Hosted Responses `image_generation` tool

Some providers expose no images endpoint: the image is produced *by the model*
inside a Responses request carrying a built-in tool. opencode models this shape
at `protocols/openai-responses.ts:46-65`:

- Request: a normal Responses call plus
  ```json
  {"tools": [{"type": "image_generation", "action": "auto", "size": "1024x1024",
              "quality": "high", "output_format": "png", "background": "auto"}]}
  ```
  accepted surface: `action` (`auto|generate|edit`), `background`,
  `input_fidelity`, `moderation`, `output_compression`, `output_format`,
  `partial_images`, `quality`, `size` (opencode's rule: `auto` or positive
  `WIDTHxHEIGHT`).
- Response: output items include
  `{"type": "image_generation_call", "id", "status", "result",
    "output_format", "revised_prompt"}` where `result` is base64 image data.
  A null `result` is classified by `status`, and by `status` only: `failed`,
  `cancelled` and `incomplete` are `server` (the host reports the failure in its
  own `error` object, which is carried into `Detail`/`Code`), any other
  non-completed status is `no_image`. A refusal is **not** sniffed out of prose —
  the taxonomy rule (§7.1) is that classification uses structured fields, and
  this protocol exposes no refusal field: the item simply has no `result` and its
  status carries the verdict. `status` also wins over bytes: an item that is not
  `completed` never contributes an image even when `result` is populated, because
  a half-rendered blob is indistinguishable from a good one once written.
- **Measured contract (this machine's Codex OAuth account, HTTP 200,
  1,364,937 bytes, one PNG).** The item carries exactly
  `action="generate" background="opaque" id="ig_…" output_format="png"
  quality="low" result=<base64, 1,351,744 chars> revised_prompt=<175 chars>
  size="1254x1254" status="completed" type="image_generation_call"`, and the
  SSE event that delivers it is `response.output_item.done` (the same item also
  appears inside `response.completed`'s `response.output[]`). Two rules follow
  and both are test obligations (§16.1):
  1. **Select payloads by item type**, never by scanning for long base64. The
     same body carries reasoning items whose `encrypted_content` is base64
     (2 occurrences here) — a scanner picks the wrong blob.
  2. **Never assume OpenAI's documented sizes.** This account returns
     `1254x1254` for a `size` it was not asked for and `quality: "low"` by
     default; echo what the item reports (§7.1 `ImageSettings`), never what the
     request implied.
- Request-side knobs accepted by the hosted tool: `action`
  (`auto|generate|edit`), `background`, `input_fidelity`, `moderation`,
  `output_compression`, `output_format`, `partial_images`, `quality`, `size`.
  Unverified knobs are passed through only when the caller set them, and a host
  that rejects one returns 400 → `invalid_request` naming it.
- Implementation: `api: openai-responses-images`. Goa's Responses transport is
  reused only for auth/headers/base URL; the codec is its own `ImageProvider`
  (an `ImageRequest` in, an `ImageResponse` out), so the chat stream path is
  never involved and no conversation message is created.
- Deliberate limit: `revised_prompt` lands in `ImageResponse.RevisedPrompt`
  (§7.1) and is logged, but is **not** injected into the tool result as
  instruction — a provider's rewrite of the prompt must not become
  model-facing policy.
- `partial_images` stays unset (no streaming previews, §20).
- **The Codex transport needs no encoder fix — that earlier requirement is
  withdrawn (measured during phase 5b).** An OAuth `openai-codex` account
  (`{endpoint}/codex/responses`, `chatgpt-account-id` + `originator` headers)
  serves the hosted tool: the probe in `e2e/probe/imagegen_codex/` answers 200
  and writes a decodable PNG. It was assumed this needed a hosted-tool branch
  in `convertResponsesTools` (`protocol/openai_responses.go:329`), because that
  function emits `type: "function"` for every entry. In practice the branch is
  a dead seam: the codec builds its **own** Responses body
  (`buildResponsesImageBody`) and posts it through `images.PostJSON`, so the
  chat stream path — and therefore `convertResponsesTools` and
  `schema.ToolSchema` — is never involved. Reusing the chat transport's body
  builder would have meant threading a tool-item shape through the chat schema
  (`ToolSchema.Item`) that nothing else can use. Adding it now would be code
  without a caller. What the codec *does* reuse from the transport is
  auth/headers/base URL, which reaches it as `ImageEndpoint` fields (§7.7).
- Entitlement is still account-dependent: a plan that is not entitled answers
  4xx, which maps to `unsupported_option` (not `auth`) and disables the route
  for the session (§6.2 detector note).

### 7.6 Seedream (ZCode path) and other hosts

- **Direct-host path (phase 5)**: Seedream-class models are served by
  OpenAI-Images-compatible hosts; they need *no new protocol code* — a provider
  entry with `api: openai-images`, a `base_url` and `output_types: [image]`
  covers them. The exact host/parameter mapping used by the target deployment
  must be confirmed against that host's documentation during phase 5; the spec
  deliberately does not hard-code an endpoint it has not verified.
- **ZCode-server ToolHub path (out of scope)**: the entitlement model
  (Coding-Plan account linked to Z.ai, `3001` on API-key-only access) and the
  server-side tool execution have no Goa equivalent. If Goa ever gains a
  server-backed tool proxy, the addition is one `ImageProvider`
  (`api: zcode-toolhub`) plus a config block — no tool-layer change.

### 7.7 HTTP client, timeouts, egress

- Client: `provider.NewStreamingHTTPClient()` (existing) for API calls; per-call
  `context.WithTimeout` from `ImageGenConfig.TimeoutSeconds`.
- Auth: `ImageEndpoint.Auth` (`images.AuthScheme`) decides the header —
  `AuthBearer` (the zero value, `Authorization: Bearer <key>`) everywhere except
  Google, whose `AuthGoogleKey` sends `x-goog-api-key`. `images.AuthSchemeFor(api)`
  is the single mapping, so a codec never knows how it is authenticated and a key
  never rides in a URL (where it would be logged). A credential supplied through
  `headers` always wins, which is how a Vertex OAuth2 token reaches
  `*.aiplatform.googleapis.com`.
- Input downloads (http/https references) use `internal/netutil.Fetcher` so
  redirect limits, retry classification and body caps are shared with
  `webfetch`; the *policy* (allowed schemes, blocked hosts) is read from
  `tools.webfetch` — denying web access therefore denies image URLs, exactly as
  opencode wires `webfetch` into `readImage`.
- Caps: `MaxInputBytes` (default 20 MiB) enforced twice — on the
  `Content-Length` header when present and on the bounded read — and on output
  bytes (a single image over 32 MiB is a `server` error: something is wrong with
  the host, not the request).
  - No retries inside the protocol layer, and **no automatic retry of a generate
    call at all**: image generation is billed per *completed* image, so a retry can
    double-bill a render the provider already produced (pi hard-codes
    `maxRetries: 0` for the same reason, §1.7). `GenerateImageTool.IsRetryable`
    therefore returns **false for every kind** — including `network` and `server` —
    and the result text tells the model it may call again when it decides the
    failure was transient (§7.8). This is the at-most-once rule; it is a property
    of the *tool*, not of the HTTP client.
    - **Agent-loop retry seam (generic, unchanged in scope):** `Tool.IsRetryable`
      exists on the interface (`internal/agentic/tool.go:51`) and `BaseTool`
      defaults it to false, but **no caller consumes it today** — it is a dead
      seam. `internal/agentic/tool_retry.go` wires it: when `Execute` returns an
      error and `tool.IsRetryable(err)` is true, the loop retries the call once
      (single automatic retry, same input, after a short backoff) before
      surfacing the error to the model. Tools returning false keep today's
      behavior exactly, which is why `generate_image` opts out (above) while the
      seam still serves future tools. Tests live in
      `internal/agentic/tool_retry_test.go` (retryable → retried once then
      surfaced if still failing; non-retryable → surfaced immediately; the image
      tool's own test asserts it never opts in).

### 7.8 Error text contract

Every error message ends with a next action, in the tool's voice. Because the
tool is at-most-once (§7.7), the transient kinds carry the "you may retry"
instruction that a retry loop would otherwise hide:

- `auth` → "Provider <id> rejected the API key. Set providers[].api_key or <ENV>."
- `rate_limit` → "Rate limited by <provider> (retry after <n>s). Wait, then call generate_image again."
- `content_policy` → "The provider's content policy rejected the prompt: <reason>. You may retry once with a reworded prompt." (ZCode's rule: exactly one retry, never a silent loop.)
- `unsupported_option` → names the option, the accepted domain from the model's
  descriptor (`Params`, §7.1) and the alternatives (e.g. "google-images does not
  accept `size`; use `aspect` ∈ {1:1, 3:2, 16:9} / `resolution` ∈ {1K, 2K}").
  Two host conditions map here as well:
  - a **404 `resource_not_found_error`** on an image path means the host serves
    no image API at all (measured on `api.kimi.com/coding/v1`, §1.6) — the fix is
    a config change, not a retry, so the message names the provider and the
    protocols it could declare;
  - a 4xx on a hosted-tool call means the account/plan is not entitled (§7.5).
- `no_image` → "The provider returned no image for this prompt (finishReason: <r>). You may retry with a different model or a plainer prompt."
- `insufficient_quota` → "<provider> refused the call: <provider message>. Raise
  the key's spend limit (or use another key) and call again." — distinct from
  `auth`, and never retried automatically.
- `server` / `network` → "<provider> failed while generating (<detail>). The
  request may or may not have been billed; call generate_image again if you want
  another attempt."

---

### 7.9 `openrouter-images`: `POST /images`

OpenRouter exposes a **dedicated image API**, not an OpenAI clone: different
path, different knob names, different response envelope. It is the protocol that
serves the only image-capable provider in the reference configuration, so it
ships in Phase 1.

Wire contract (verified against the live service):

```
POST {endpoint}/images          # endpoint = https://openrouter.ai/api/v1
Authorization: Bearer $KEY
Content-Type: application/json

{"model":"google/gemini-2.5-flash-image",
 "prompt":"a lighthouse at dusk, oil painting",
 "n":1, "aspect_ratio":"3:2", "resolution":"1K",
 "response_format":"b64_json",
 "input_references":["<data URL or http(s) URL>"]}
```

```json
{"created":1748372400,
 "data":[{"b64_json":"iVBORw0KGgo…","media_type":"image/png"}],
 "usage":{"prompt_tokens":0,"completion_tokens":4175,"total_tokens":4175,"cost":0.03}}
```

Rules:

- Path is `/images` — **not** `/images/generations`. `response_format: "url"`
  returns `data[].url` (signed, expires in 24 h, `expires_at` in the body);
  **omit it (or send `b64_json`) to get inline bytes**, which is what Goa asks
  for by default so one round trip produces the file (§7.7 caps, §F10).
- Parameters are `ImageRequest`'s own vocabulary: `aspect_ratio` ← `aspect`,
  `resolution` ← `resolution` tier (`1K`/`2K`/`4K`, **no** `0.5K` remap — that
  is `google-images` only), `n` ← requested count, `input_references` ← input
  images (0–14 per model), plus optional `output_format`, `quality`, `background`,
  `seed`, and `provider` pass-through. `size` is **not assumed absent**: it is
  advertised by only 4 of 67 models, so it is accepted when the model's
  descriptor carries `size` and rejected with `unsupported_option` (naming
  `aspect_ratio`/`resolution`) when it does not. `resolution` values come from
  the descriptor too — the tiers in the wild are `1K/1.5K/2K/2.5K/3.5K/4K`,
  not a fixed `{1K,2K,4K}`.
- `media_type` is authoritative when present; sniff only as fallback (a host may
  return JPEG for `output_format: png`).
- Capabilities: `GET /images/models` returns per-model `supported_parameters`
  descriptors. **Measured across all 67 models**, the descriptor `type` is only
  ever `enum` (with `values`), `range`/`integer` (with `min`/`max`, sometimes
  plus `min_edge`/`max_pixels`, which refine size computation rather than
  validation), or `boolean`. The `boolean` flag means *presence with no
  published domain*, not true/false: it sits on `seed` (an integer) and `size`
  (a `WIDTHxHEIGHT` string), so it normalizes to `ParamOpen` (§7.1). Key counts
  on this machine: aspect_ratio 66, input_references 63, n 63, resolution 31,
  output_format 28, seed 18, background 15, quality 9, output_compression 7,
  size 4. A field absent from the descriptor map is unsupported →
  `unsupported_option` **before** spending. `n` is clamped to the descriptor's
  `max` intersected with `max_outputs` (§9).
- Cost: prefer the response's `usage.cost` over `image_cost_usd` (§14). The
  static per-image price is discoverable at
  `GET /images/models/{id}/endpoints` (`pricing[]` lines with
  `billable: output_image`); units vary (`image`/`megapixel`/`token`), so a
  per-image figure is only available when `unit == "image"`.
- Errors: 401→`auth`, 429 (+`Retry-After`)→`rate_limit`, 400 with a
  moderation-shaped message→`content_policy`, 404 unknown model→`invalid_request`
  naming the model, `data: []`→`no_image`, 5xx→`server`, and **402/403 whose
  `error.message` mentions limit/quota/credit→`insufficient_quota`** (verified
  live: `Key limit exceeded (total limit) … $0.00 of $0.00 used; does not
  reset.`, HTTP 403 with `error.code: 403`). The 403 case is *not* `auth`: the
  key authenticates, its spend cap is what blocks the call. `insufficient_quota`
  is never retryable and is checked before the retry seam (§7.7).

### 7.10 `openrouter-chat-images`: chat completions

The second OpenRouter route, and the only one that serves the strongest image
models in this configuration (`google/gemini-3-pro-image`,
`openai/gpt-5-image`). Measured: `/api/v1/models` lists 12 models whose
`architecture.output_modalities` contains `image`; 9 of them also appear on
`/images/models`, 3 (`openrouter/auto*`) do not. pi shipped this shape first
(`openrouter-chat-images`, §1.7).

```
POST {endpoint}/chat/completions
{"model":"google/gemini-3-pro-image",
 "messages":[{"role":"user","content":[{"type":"text","text":"a lighthouse at dusk"}]}],
 "stream":false,
 "modalities":["image","text"],
 "image_config":{"aspect_ratio":"3:2", "image_size":"2K"}}
```

```json
{"id":"gen-…",
 "choices":[{"finish_reason":"stop",
              "message":{"content":"Here is the image…",
                         "images":[{"type":"image_url",
                                     "image_url":{"url":"data:image/png;base64,iVBORw0…"}}]}}],
 "usage":{"prompt_tokens":12,"completion_tokens":4175,"total_tokens":4187,
          "completion_tokens_details":{"image_tokens":4160}}}
```

Rules:

- **`modalities` is the switch.** `["image"]` asks for an image only; add
  `"text"` when the model also returns prose (every Gemini image model does).
  Without that field the same model answers text only — which is precisely why
  this route needs its own codec and cannot be folded into the chat codec's
  default wiring.
- **Knob names differ from §7.9**: `image_config.aspect_ratio` and
  `image_config.image_size` (not `aspect_ratio` / `resolution` at the top level).
  One `ImageRequest` maps differently per route: the mapping lives in the codec,
  the vocabulary in `ImageRequest` (§7.1).
- **Images are data URLs** in `choices[0].message.images[].image_url.url`.
  Both the string and the `{url: …}` object shapes appear in the wild; accept
  both (pi does). Parse the data URL; bytes whose magic contradicts the declared
  MIME are `server`, never silently relabelled (§7.7).
- **`finish_reason` must be `stop`/`end`.** Anything else (typically `error` or
  `content_filter`) maps to `no_image`, quoting `native_finish_reason` when the
  host reports one. `choices[0].error` and the top-level `error` are both error
  channels; check the choice's first.
- `content` text is *surfaced*, not discarded: it becomes part of
  `ImageResponse`'s text output so a model that explains its image keeps that
  sentence in the tool result (§8.1).
- `stream: false` always: image generation is one atomic render, and a streamed
  partial image is not a deliverable (§20).
- Errors and kinds are shared with §7.9 (same host, same envelope family).
  Capability descriptors for this route do **not** exist: `/models` publishes
  `supported_parameters` as a flat list of *sampling* parameter names
  (`seed`, `temperature`, …), and the image knobs travel inside `image_config`,
  which that list never describes. Refs discovered from it therefore carry a
  **nil** (`unknown`) domain — validated options pass through and the host's own
  400 becomes `invalid_request` naming the field (§7.8) — instead of inventing a
  domain here. Measured: 12 of 428 chat models advertise `image` output; 9 of
  them also appear on `/images/models`, and the 3 `openrouter/auto*` routers
  are chat-route-only, which is why a model id must carry a route tag.
- Cost: `usage.completion_tokens_details.image_tokens` is the generated-pixel
  count (map it to the cost line; absent ≠ 0); `usage.cost` when present wins
  (§14).

## 8. Tool schema

`tools/imagegen/params.go` — schema handed to the model:

```json
{
  "name": "generate_image",
  "description": "Generate a new raster image from a prompt, or edit/reference existing images. Runs synchronously; writes one file per image and returns their paths. Use only when the user asks for an image.",
  "parameters": {
    "type": "object",
    "properties": {
      "prompt": {
        "type": "string",
        "description": "What to create, or what to change when images are given. Be specific about subject, style, composition, and any text that must appear verbatim."
      },
      "images": {
        "type": "array",
        "items": {"type": "string"},
        "maxItems": 4,
        "description": "Input images: project-relative or absolute paths, or http(s) URLs. In order. Used as edit sources, or as style/subject references."
      },
      "path": {
        "type": "string",
        "description": "Where to save the image (project-relative or absolute). The extension is replaced with the real output format; with n>1 a -<index> suffix is added per file. Defaults to <output_dir>/image_<id>."
      },
      "model": {
        "type": "string",
        "enum": ["openai/gpt-image-1", "local-ark/seedream-4"],
        "description": "Optional. One of the image models this workspace allows; omit for the default (<first servable set entry>). Never pick a model the user did not allow, and omit this unless the request needs a specific one."
      },
      "aspect": {
        "type": "string",
        "description": "Aspect ratio: 1:1, 16:9, 9:16, 4:3, 3:4, 3:2, 2:3. Defaults to 1:1.",
        "enum": ["1:1", "16:9", "9:16", "4:3", "3:4", "3:2", "2:3"]
      },
      "resolution": {
        "type": "string",
        "enum": ["0.5K", "1K", "2K", "4K"],
        "description": "Size tier: 1K ≈ 1024×1024 at the requested aspect, 2K ≈ 2048². Defaults to 1K."
      },
      "size": {
        "type": "string",
        "description": "Native WIDTHxHEIGHT (e.g. 1536x1024) for hosts that require exact pixels. Cannot be combined with aspect/resolution."
      },
      "output_format": {
        "type": "string",
        "enum": ["png", "jpeg", "webp"],
        "description": "Output format when the provider supports a choice. Defaults to the provider's default (usually png)."
      },
      "background": {
        "type": "string",
        "enum": ["auto", "opaque", "transparent"],
        "description": "Background mode, provider-dependent. Use transparent for cutouts; do not promise it if the provider ignores it."
      },
      "n": {
        "type": "integer",
        "minimum": 1,
        "description": "How many images to generate (each saved as its own file). Defaults to 1; providers that cannot produce more than one reject n>1 with an unsupported_option error. Keep it small: every image is billed."
      }
    },
    "required": ["prompt"]
  }
}
```

Validation in `params.go` (before any network or disk work):

| Rule | Error type |
| --- | --- |
| `prompt` empty after trim | `invalid_input` |
| `len(images) > MaxInputImages` | `invalid_input` |
| `size` with `aspect`/`resolution` | `invalid_input` |
| `aspect`/`resolution` outside enums | `invalid_input` |
| `path` escaping the jail / protected dir | `protected_path` / `outside_project` |
| `model` not in the model set | `model_not_allowed` listing the allowed refs |
| `n` outside `1..max_outputs` | `invalid_input` naming the configured cap |
| `n > 1` against a provider with `ImageCapabilities.Multi == false` | `unsupported_option` (before any spend) |
| `images` non-empty against a provider with `ImageCapabilities.Edits == false` | `unsupported_option` naming an edit-capable set entry |
| `size` against `Capabilities.Size == false`, or `aspect`/`resolution` against `Capabilities.Aspect == false` | `unsupported_option` (before any spend) |

### 8.1 Model-facing result text

The tool **cannot know whether the active chat model accepts images** (no
context accessor carries the active model), so it emits one neutral text for
both cases and always attaches `Images`; `appendToolResults`
(`internal/agentic/agent_tools.go:138-157`) drops the attachment and appends
`ToolImageOmittedPlaceholder` for text-only models. The text therefore phrases
the attachment conditionally:

```
Generated 1 image with openai/gpt-image-1 (1536x1024, 3.1 MiB).
Saved: generated-images/image_01J8Z4K2.png
If the image is attached above, no need to read it again; otherwise call read
with include_image: true to view it.
```

With `n > 1` every file is listed (the model must not guess names):

```
Generated 2 images with openai/gpt-image-1 (1536x1024).
Saved: generated-images/image_01J8Z4K2-1.png (3.1 MiB)
       generated-images/image_01J8Z4K2-2.png (3.0 MiB)
If the images are attached above, no need to read them again; otherwise call
read with include_image: true to view them.
```

Edit (`images` non-empty) prefixes `Edited 1 image (2 references)` and lists the
inputs so a multi-round edit chain stays auditable.

The text always contains every saved path (project-relative when inside the
project, absolute otherwise), dimensions when known, byte size, model ref, and
(when `ImageGenConfig.ImageCostUSD > 0` or the provider returned usage) the
cost/usage line. It never contains base64 (codex's explicit rule) and never
claims transparency or exact pixels the provider did not confirm.

### 8.2 Embedded tool docs

- `generate_image.short.md` — when to call, when not to, one-file-per-image,
  prompt-craft bullets (subject · setting · medium · composition · light ·
  text verbatim · must-not-include), edit discipline (target/modify/preserve/
  must-not-add), read-back instruction.
- `generate_image.long.md` — the full contract: parameters, provider
  differences (aspect vs size vs nothing, transparency support, format support),
  failure taxonomy and the one-retry rule, watermark/label preservation, and the
  "never pass off an SVG/CSS drawing as a generated image" rule from ZCode.

---

## 9. Tool execution flow

`tools/imagegen/tool.go` implements `ContextResultTool`
(`ExecuteContextWithResult`), so cancellation and progress are available:

1. **Parse + validate** params (§8), including the capability pre-checks
   (`n`/`images`/`size` vs the selected provider's `ImageCapabilities`) — all
   before any spend.
2. **Gate check** — `imagegen.ImageGenAvailable(cfg)`; `unavailable` error
   otherwise (§6.4). Done *before* any spend.
3. **Select image model** from the model set (§10.1) — the agent's choice, else
   the default.
4. **Resolve output path(s)** (§11.2): stem, jail/protected checks, overwrite
   policy, one target per requested image. All filesystem decisions happen
   before the paid call, so a bad path never costs money.
5. **Load input images** (§11.3): authorize path or URL, size-cap, sniff MIME,
   attach as bytes.
6. **Emit progress**: `agentic.ProgressFromContext(ctx)` → a single
   "generating with <model>…" status, refreshed on a 5 s ticker, so a 120 s call
   is visibly alive. Also `LoopAnnotated.Status` returns the same one-liner for
   the pre-execution status line.
7. **Call** `images.GetImageProvider(model.Api).Generate(ctx, model, req)`
   with the configured timeout.
8. **Post-conditions**: image count equals the requested `n` (fewer images than
   requested → `no_image` naming the shortfall); bytes non-empty; sniffed MIME
   in `{png, jpeg, webp}` (else `server` error: the host returned something that
   is not an image).
9. **Save** (§11.4): final extension from the *sniffed* MIME, atomic write,
   `fsync`, then re-validate that each final path is still permitted (deny rules
   can have changed while the request was in flight — opencode re-checks after
   the background job for the same reason).
10. **Return** `ToolResult{Output, Images: <every saved absolute path>}`.
    `Images` is always populated — `appendToolResults` drops it for text-only
    models and appends `ToolImageOmittedPlaceholder` itself, so the omission
    stays deterministic in one place (`agent_tools.go:144-150`) rather than
    being re-implemented in the tool (the tool cannot see the active model;
    §8.1).

`max_outputs` (default 1) is the per-call ceiling for `n`: the schema advertises
`n` with `maximum = max_outputs`, validation rejects anything above it before
spend, and `n` is sent to the provider verbatim (`Capabilities.Multi == false`
rejects `n > 1` up front). Multi-image responses save one file per image with a
`-<index>` suffix (§11.2) and list every file in the result text (§8.1).

---

## 10. Image model selection

Two separate questions, which the earlier draft conflated:

- **Enablement** — "can this user generate images at all?" → provider capability
  (§6). Never depends on a model list.
- **Selection** — "which model answers this call?" → this section, resolved per
  call, from a set the user fully controls.

### 10.1 The model set (user-controlled)

```yaml
tools:
  image_generation:
    enabled: true            # gate switch (§6.1)
    auto_detect: true        # default true
    models: []               # explicit set + priority; non-empty REPLACES detection
    disabled_models: []      # always subtracts from whatever the set would be
```

Evaluation order (`imagegen.ModelSet`, `tools/imagegen/resolve.go`):

1. `models` non-empty → start from it verbatim (ordered; entry 0 = default).
2. else `auto_detect` true → discovery (§10.2).
3. else → empty set (the user turned both sources off).
4. subtract `disabled_models`, **last**, so an explicit off always wins — even
   over an explicit allow entry (that is what the word "disable" means, and it
   mirrors `skills.disabled`).
5. filter to *servable*: provider exists, route is known (§6.2), credentials
   resolve (§6.1 condition 3). Rejections keep their reason for the tool listing.
6. if the result is empty **and** a provider is image-capable → use that route's
   `DefaultModel` (§10.3) instead of failing. The tool stays enabled (F21).

Matching for `disabled_models` accepts three forms, and nothing fuzzier:
`openai/gpt-image-1` (exact ref), `openai/*` (provider wildcard), `openai`
(same as the wildcard). No substring globs: a typo must fail loudly at config
load (§5.1), not silently disable the wrong model.

The parser lives in `provider/images/refs.go` — `ParseModelRef`,
`ParseDisablePattern` and the list forms that also reject duplicates — and is
called by **both** the config validator and the tool resolver. One parser, not
two: a validator that splits differently from the resolver would accept refs the
resolver then cannot match. The split is at the FIRST slash, because image model
ids contain slashes of their own (`openrouter/google/gemini-3-pro-image`,
`local-ark/black-forest-labs/flux-pro`); splitting at the last slash invents a
provider named `openrouter/google`, which never matches a configured provider and
surfaces as a silently empty model set.

### 10.2 Discovery

The provider layer exposes the primitive; the config-aware layer calls it:

```go
// provider/images/discovery.go
type ModelSource interface {
    // Models lists the image models this host serves, each tagged with the
    // route (wire API) that serves it and the parameter domain for the model.
    Models(ctx context.Context, host HostAccess) ([]ImageModelRef, error)
}

type HostAccess struct { // config-free credentials, never printed
    Endpoint string
    APIKey   string
    Headers  map[string]string
}
```

Three implementations cover every host in §6.2:

1. **`openrouter` — live, two listings, merged.** Measured on this machine:
   `GET /images/models` returns 67 models with `supported_parameters` descriptors
   (route `openrouter-images`); `GET /models` returns 428 models of which 12 have
   `image` in `architecture.output_modalities` (route `openrouter-chat-images`).
   Nine ids appear in both; the **chat route wins** for those (it is the one that
   returns prose alongside the image, and it is the route pi treats as default),
   while `/images`-only ids get the `/images` route. Both listings cache in the
   model catalog (`internal/agentic/provider/models/`), refreshed on the same
   TTL as chat models, and a network failure degrades to the curated table
   instead of failing the gate.
2. **`catalog` — curated families, no network.** For `openai`, `google` and any
   host that declares an image `api:`, families are read from
   `model_overrides.yaml` entries carrying `output_types: [image]`
   (`gpt-image-*`, `dall-e-*`, `gemini-*-image`, `imagen-*`, `flux-*`,
   `seedream-*`, `cogview-*`) plus any user-declared `ModelConfig` whose
   `output_types` contains `image`. Curation wins over any catalog value for the
   same id, so one table stays authoritative.
3. **`hosted` — no discovery at all.** `openai-codex` generates with the
   *chat* model (§7.5), so the set is exactly the provider's configured models;
   nothing to enumerate.

Credentials are **not** consulted during discovery: the servability filter is
step 5 (§10.2's caller), so a keyed-out model stays visible in the rejection
report.

### 10.3 The default, and substitution

The first entry of the final set is the default. When the set is empty but a
provider is image-capable, the route's `DefaultModel` (§6.2 table) is used, and
the result text says so once:
`(no image model is configured; used openrouter/google/gemini-3-pro-image)`.

If a higher-priority entry is unusable (no key, dead route), the next usable
entry answers and the result carries one line naming the skip and the reason —
priority is respected, and the substitution is never silent.

### 10.4 What the agent may choose

1. **Agent names a model** (`model` param, §8): it must match an entry of the
   final set exactly (`provider/model`). A bare model id is also accepted when it
   is unique in the set (`gpt-image-1` → `openai/gpt-image-1`), because forcing
   the model to retype a prefix it already sees in the enum is noise. Outside the
   set → `model_not_allowed` naming the allowed refs.
2. **No model named**: the default (§10.3).
3. The wire model id is the entry's `Model`, sent verbatim; no catalog
   validation (image catalogs are provider-specific and incomplete; the host is
   the authority). A 404/400 "model not found" surfaces as `invalid_request`
   naming the ref.
4. `base_url`, `api_key`, `headers`, `timeout`, `max_retries` and `extra` come
   from the same `ProviderConfig` the chat path uses
   (`config/config_types.go:213`), so credentials are shared and never printed.
5. The `model` enum in the JSON schema is generated from the *servable* entries at
   registration time (§8), so the model sees exactly what it may choose and a
   stale/denied entry cannot be selected by guessing.

Why a bounded set rather than a free-form `provider/model` string (opencode's
shape): Goa users routinely hold several provider keys and several price tiers.
A bounded set keeps spending bounded by configuration, keeps the schema enum
short, and still gives the agent the one choice that matters in practice — "this
request needs the stronger model" — without letting it invent a model id or drift
onto a provider the user never sanctioned. Because enablement no longer depends
on that set (§6), an empty `models:` list is *not* a broken configuration any
more: it means "discover, and let the user's disable list have the last word".

---

## 11. Path and permission handling

### 11.1 Tool-call policy integration

Three seams must learn the tool name:

1. `internal/perms/path_policy.go:140` `extractToolPaths`:

   ```go
   case "generate_image":
       return extractJSONPaths(input, "path")
   ```
   and, when `path` is absent, the tool's *effective* output directory — passed
   via a tool-config accessor (`perms.PathPolicy` gains an optional
   `OutputDirs map[string]string`) so the default write target is still
   policed. Without this a call with no `path` would be "no paths → allow"
   (`decideAsk`, `path_policy.go` "len(paths) == 0" branch) and write into the
   project unapproved.
2. `internal/perms/path_policy.go:65` `decideAsk`: add `"generate_image"` to the
  always-ask list beside `"bash"`, `"write"`, `"edit"` — it writes a file and
  spends money.
3. `internal/app/tool_confirmation.go:91` `extractApprovalPaths`: add
  `"generate_image"` to the switch so "authorize always" persists per output
  path (approval keys already normalize relative paths against the project dir
  at `:76`).

Solo mode (`decideSolo`): writes inside the project are allowed, outside are
denied, `.goa`/`.git` are denied by `IsProtectedPath` — the effective output
dir must therefore not default into `.goa` (§11.2).

Guard rules (`internal/perms/access_guard.go`, expr-based) get the tool for
free: `pathsFromInput` must include the same `generate_image` case, and mode
guard configs can then express "plan mode: no image generation" without code
changes.

### 11.2 Output path resolution

`tools/imagegen/save.go`:

```
effective_dir =
    save_root == "session"                 → $HOME/.goa/images/<session-id>/
  | output_dir is absolute                 → output_dir (jail-checked)
  | otherwise                              → <projectDir>/<output_dir>
stem =
    path arg present → <dir(path)>/<base-without-ext>
  | otherwise       → <effective_dir>/image_<ulid>
final (per output image i = 1..n) =
    n == 1  → stem + extension(detected MIME)      // .png | .jpg | .webp
  | n > 1   → stem + "-" + i + extension(detected MIME)
```

`save_root: session` reads the session id from the new context helper
`agentic.SessionIDFromContext(ctx)` (`internal/agentic/session_context.go`):
`agent_tools.go` injects it alongside `WithProgress` (`a.cfg.SessionID` is
already in scope there). Missing session id in ctx → fall back to the project
dir with a note in the result text, never an error.

Rules:

- The **extension always follows the sniffed output MIME**, never the requested
  name (opencode's rule; a `.png` name with JPEG bytes confuses every downstream
  viewer).
- `..` segments, symlinked parents that resolve outside the jail, and
  `IsProtectedPath` targets are rejected before the request is made.
- `overwrite`: `ask` → confirm through the existing approval dialog when the
  final path exists and is not the file this session just wrote; `always` →
  replace; `never` → `file_exists` error suggesting a different `path`.
  opencode's "ask before replacing a *different* existing file" is the `ask`
  behavior.
- Directory creation: `mkdir -p` on the effective dir with `0o755`, files
  `0o644`.
- Atomic write: write `<final>.tmp-<rand>`, `fsync`, `rename`. A crash never
  leaves a half-written image where the model thinks one exists.
- Case-insensitive filesystem: compare cleaned absolute paths, not the user's
  spelling, when deciding "same file".

### 11.3 Input image loading

`tools/imagegen/inputs.go`:

| Source | Authorization | Limit |
| --- | --- | --- |
| Project/absolute path | same jail + protected-path rules as `read`; symlinks resolved | `MaxInputBytes` (20 MiB) |
| `http(s)://` | `netutil.Fetcher` with `tools.webfetch` scheme/host policy; SSRF guard inherited (no redirect to a blocked host) | `MaxInputBytes`, `DownloadTimeoutSeconds`, `MaxRedirects` |
| `data:image/…;base64,…` | none (no egress, no filesystem) | decoded size ≤ `MaxInputBytes` |

MIME is decided by `schema.SniffImageMime` (`schema/image.go:70`); accepted
set `{png, jpeg, webp, gif}` for input, `{png, jpeg, webp}` for output. A
mismatch is `invalid_image` with the detected type named. GIF input is allowed
(providers accept it; ZCode is the outlier at 10 MiB/png-jpeg-webp) but is never
produced.

### 11.4 Concurrency and scheduling

The tool implements `toolaccess.Accessor`:

```go
func (t *GenerateImageTool) Access(input string) toolaccess.Access
// → Access{
//     ReadPaths:  input image paths,
//     WritePaths: <every resolved output path>,
//   }
```

Concurrency is enforced through **`WritePaths` only** — `Category` is left
empty. `toolaccess.Conflict` fires on overlapping paths (write-vs-any) and on
equal non-empty categories, and a category-wide conflict would serialize *all*
`generate_image` calls against each other for up to `TimeoutSeconds` each,
blocking legitimate parallel generations to different files. With empty
categories, two parallel calls writing the same `generated-images/image_X.png`
still conflict through their `WritePaths` (the hard requirement: interleaved
`tmp` renames cannot happen), while different-file generations run in parallel.
`webfetch` declares an empty `Access` today (`tools/webfetch.go:464`), so it
never conflicts with anything regardless.

---

## 12. Renderer

`tools/imagegen/renderer.go` implements `tuirender.ToolRenderer`
(`internal/tuirender` `:12`; `RenderContext` fields at `:69`), registered in
`tui/register_renderers.go` `init()`:

```go
RegisterToolRenderer("generate_image", imagegen.NewRenderer())
```

- `RenderCall`: `🎨 generate image: <first 60 chars of prompt>` — with
  `ctx.IsPartial` a trailing `…`; when `images` is non-empty prefix
  `edit:` instead of `generate:`. `ctx.Args` supplies prompt/images before the
  call completes so the header is live.
- `RenderResult`: `saved <project-relative path> · <WxH> · <size> · <model>`
    (with `n > 1`: `saved 2 images · <dir> · <model>`, one line per file in the
    expanded view); on error, the error's first line + hint. Collapsed view
    shows this one line (`PreviewLines() == 1`,
    `HideResultWhenCollapsed() == false`) so a scrollback with ten generations
    stays readable.
- `Expanded`: full output text plus the list of input references.
- No pixel rendering: `tui` has no graphics protocol support
  (`tui/terminal.go:174` negotiates Kitty *keyboard* only), so the renderer must
  not pretend. A `ViewImage`-style affordance is future work (§20).
- Web UI parity: `internal/webui` renders tool blocks from the same
  `OutputEvent` stream; the result text is plain and contains a relative path,
  so no web-specific code is needed beyond confirming the event carries
  `Images` (it does — `OutputEvent.Images`, round-tripped per
  `internal/agentic/tool_image_history_test.go`).

---

## 13. Image attachment

The saved file is attached to the tool result so the generating model can
critique its own output in the next round, and so the user sees it in the
transcript:

- `ToolResult.Images` holds **every saved path**, always — the tool cannot see
  the active chat model (no context accessor), so it does not try to gate the
  attachment itself (§8.1).
- `agent_tools.go:138-157` appends the tool message with `Images`; for
  non-vision models it drops them and appends `ToolImageOmittedPlaceholder`
  to the result content (single decision point, `visionCapable :=
  provider.IsVisionModel(a.Model())`); the provider transform
  (`transform.go:58`, `schema.DowngradeToolResultImages`) remains as a second
  line of defence for any other image source, so even a mis-set flag degrades
  safely.
- Encoding is the existing path: `schema.EncodeImage` → `FitImage`
  (`MaxImageBytes` 4 MiB decoded, `MaxImageDimension` 8000) → protocol-specific
  data URL/base64 (verified by `protocol/image_encoding_test.go`).
  A generated PNG over 4 MiB is therefore downscaled *for the attachment only*;
  the file on disk is untouched. The result text reports the on-disk size, and
  the attachment note says `attached (downscaled to fit model limits)` when
  `FitImage` changed the bytes, so nobody wonders about the discrepancy.
- History discipline: `Images` is stored in the tool-result message and
  round-trips through session events (`tool_image_history_test.go`). Nothing
  rewrites earlier messages: the image is attached at append time, exactly once.
  Re-encoding at request time is deterministic and does not mutate history, so
  prompt caching is unaffected (project rule 7 — append-only, context-scoped
  cache IDs).
- Token/context cost: an attached 1024² image is a few hundred to ~1.5 k tokens
  depending on the provider. To bound a multi-image call, **at most 4 output
  images are attached** (the `max_outputs` ceiling, §5.1); any further files
  are path-only. Text-only models get no attachment at all (dropped by
  `appendToolResults`), and the long doc tells the model not to
  `read include_image` the same file it just produced unless it needs to verify
  content.

---

## 14. Cost and usage reporting

- Provider `usage` (OpenAI token details, Google `usageMetadata`) is parsed into
  the result's usage line; per-image pricing is not token-based, so
  `ImageGenConfig.ImageCostUSD` (optional, user-declared) supplies a
  `≈ $0.04` annotation, multiplied by the number of generated images when
  `n > 1`. Both are omitted when unknown — never guessed.
- The cost line goes in the tool result (model-visible, cheap) and is
  recomputed by the renderer from the result text only; no new event type.
- Not implemented: budget enforcement. Goa's `agent_budget.go` tracks tokens;
  per-image USD budgets are a separate feature and out of scope (§20).

---

## 15. Execution, cancellation, concurrency

- Synchronous within the tool call, bounded by
  `ImageGenConfig.TimeoutSeconds` (default 180 s; opencode's 30 min is a
  background-job artifact, and a 30 min blocked tool round would trip Goa's
  loop/stall guards).
- `ctx` from `ExecuteContextWithResult` is passed to `http.NewRequestWithContext`,
  so Ctrl-C / Stop cancels the request and the tool returns a `cancelled` error;
  no partial file is written (write happens after a successful response).
- Progress: `agentic.WithProgress`/`ProgressFunc`
  (`agent_tools.go:413-427`) emits a transient status; the TUI shows it in the
  tool block, and transient progress is not part of history.
- Retries: `GenerateImageTool.IsRetryable(err)` is true only for
  `network`/`server` kinds (§7.7). These are consumed by the new agent-loop
  retry seam (`internal/agentic/tool_retry.go`, §7.7): one automatic retry of
  the same call, then the error is surfaced to the model. The tool itself never
  loops.
- Multiple images per call (`n`, capped by `max_outputs`) each save to their
  own file; parallel calls to the same path conflict through `WritePaths`
  (§11.4), different paths run in parallel.

---

## 16. Tests

Targets from the project gate: `tools` ≥ 80 % (imagegen: ≥ 85 %), `internal` ≥
90 % for new protocol code, and every test < 100 ms except the intentionally
network-simulating ones (still < 5 s per package).

### 16.1 Protocol codecs (`provider/openai/images_test.go`, `provider/google/images_test.go`, `provider/openai/responses_images_test.go`, `provider/openrouter/images_test.go`)

Table-driven, `httptest.Server`, no external network:

- `generations` happy path with `b64_json`; with `url` (fetch intercepted by a
  fake `Fetcher`); with both (b64 wins).
- Multipart edit path: assert field names, `image[]` ordering, reserved-field
  overlay rejection, `mask` absent when unset.
- JSON edit path and `references` mode (gateway without `/images/edits`).
- Size mapping: every model family listed in §7.2 against expected
  `WIDTHxHEIGHT`, including snapping to `multiple`, `maxRatio` clamp, and the
  unknown-model fallback.
- Error mapping: 401→`auth`, 429 (+`Retry-After`)→`rate_limit`, 400 with
  `content_policy`-shaped body→`content_policy`, 501→`unsupported_option`,
  500→`server`, dead connection→`network`, empty `data`→`no_image`, and
  **404 `resource_not_found_error`→`unsupported_option` with the host named**
  (the measured kimi-code shape, §1.6).
- Google: `aspectRatio`/`imageSize` (`0.5K`→`512`), `n>1` rejection, `size`
  rejection, multi-part response with a text part and two `inlineData` parts,
  `finishReason: SAFETY` → `content_policy`.
- Google-Imagen `:predict`: request body is `instances`/`parameters` exactly as
  §7.4 (no `aspectRatio` field leaked into `instances`); response reads
  `predictions[0].bytesBase64Encoded`; a `raiFilteredReason` present →
  `content_policy`; an empty `predictions` array → `no_image`; the URL is
  `{base}/models/{id}:predict` with no `/v1beta`-specific duplication.
- OpenRouter `POST /images` (§7.9): golden request body for
  `aspect`+`resolution`+`input_references`; `data[].b64_json` with and without
  `media_type`; `data[].url` when `response_format` is `url`; `usage.cost`
  preferred over the static table; 403 key-limit body → `insufficient_quota`
  (never `auth`, never retried).
- OpenRouter chat route (§7.10): request carries `stream:false`,
  `modalities:["image",…]` and `image_config` with the **renamed** knobs;
  `choices[0].message.images[].image_url.url` parsed as a data URL in **both**
  shapes (bare string and `{url}` object); `content` text preserved; a
  `finish_reason:"content_filter"` → `no_image` quoting
  `native_finish_reason`; `choices[0].error` wins over the top-level `error`.
- Shared descriptor validation (`provider/images/params_test.go`): enum accept /
  reject, range clamp for `n`, `bool` params, nil `Params` → fail closed for
  explicitly set options, and the emitted `unsupported_option` message listing
  the accepted domain.
- Hosted Responses `image_generation`: request body carries the
  `tools:[{type:"image_generation", …}]` item with only the options the caller
  set, `background:false`, one `input` turn; response parsing picks the
  `image_generation_call` item (ignoring `message` items), reads `result` as
  base64, maps `revised_prompt` to `ImageResponse.RevisedPrompt`, and classifies a
  non-completed item by its `status` (`failed`/`cancelled`/`incomplete` → `server`,
  anything else → `no_image`). Policy refusals are not inferred from prose: this
  protocol exposes no structured refusal field, and prose matching is barred by
  the taxonomy rule (§7.1).
  - **Golden body from the measured stream** (§7.5): an SSE capture containing
    two reasoning items with base64 `encrypted_content` **and** one
    `image_generation_call` must yield exactly one image; the assertion is that
    `encrypted_content` is never decoded (§7.5 rule 1).
  - The chat transport is not touched: `convertResponsesTools` and
    `schema.ToolSchema` are unchanged by this phase, because the image codec
    builds its own request body (§7.5).
- Decoding never trusts declared MIME: a response claiming `image/png` with JPEG
  magic yields `image/jpeg`.

### 16.2 Config (`config/config_imagegen_test.go`)

- Defaults present and equal to §5.2 (assert against `DefaultConfigYAML()` so
  the embedded file cannot drift).
- Validation table: every rejection rule in §5.1, each with the expected error
  substring — including a malformed `disabled_models` entry and a duplicate
  across `models`/`disabled_models`.
- Cascade: project config overrides home; env override wins; `output_dir`
  escaping the project rejected.
- `auto_detect` is tri-state: unset → true, explicit `false` → detection off.

### 16.3 Capability detection (`provider/images/registry_test.go`, `tools/imagegen/resolve_test.go`, `internal/app/…`)

- `APISupportsImageGeneration` matrix: `openai-images`, `google-images`,
  `google-imagen`, `openai-responses-images`, `openrouter-images`,
  `openrouter-chat-images` true; every chat API (`openai-completions`,
  `openai-responses`, `anthropic-messages`, `google-generative-ai`,
  `google-vertex`, etc.) false.
- `DetectRoutes` per built-in detector: `openrouter` yields **two** routes with
  the chat route as default; `openai` yields `openai-images`; `google` yields
  `google-images`+`google-imagen`; `openai-codex` yields
  `openai-responses-images`; an unknown host with `api: openai-images` yields
  that route (explicit declaration wins); an unknown host with a chat api yields
  nothing.
- `ImageGenAvailable` reasons, one test each: `enabled: false`; no image-capable
  provider at all; image-capable provider with no credential; every model in
  `disabled_models` (deny empties the set); jail conflict; and the all-true
  case.
- **The product rule (F21), stated as tests:** with `models: []`, no
  `output_types` anywhere and one keyed `openrouter` provider, the gate is open
  and the resolved set is non-empty (discovery result, or the route default when
  discovery is stubbed empty). With `models: []` and a config whose providers are
  all chat-only, it is closed.
- **Deny list beats allow list (F22):** `models: [openrouter/x]` plus
  `disabled_models: [openrouter/*]` closes the gate with the deny reason;
  `disabled_models: [some-other-provider]` leaves it open; a single disabled
  model out of three leaves two selectable and the disabled one absent from the
  schema enum.
- **Chat-model independence (regression test):** the same config with a
  text-only active model and with a vision active model must both report
  available. The function takes no `provider.Model`, so this is enforced
  structurally — assert it by calling `registerImageGenTool` for both and
  comparing registry contents.
- `output_types` curation is not gating: removing a `model_overrides.yaml`
  `output_types: [image]` entry must leave `ImageGenAvailable` unchanged (it
  only affects the discovered *set*).
- Registration: `registerImageGenTool` adds the tool when available, removes it
  when the provider is dropped or `enabled: false` lands, and is re-entrant under
  the registry lock (`registry_test.go` race pattern). **Hot reload:** the
  `tools_reload.go` hook re-runs it on a config change (edit `config.local.yaml`
  in the test, fire the watcher callback) and the registry reflects the new gate
  without a restart — including a model added to `disabled_models` disappearing
  from the `model` enum.
- `Deferred()` marker: the tool is absent from the eager schema block and
  present in `tool_search`'s catalog; removing it from the registry removes it
  from the catalog too (deferred set is derived live, `tools/tool_search.go:57-62`).

### 16.4 Tool behavior (`tools/imagegen/tool_test.go`)

Fake `ImageProvider` registered in `provider/images` test helper:

- Happy path: one file written, extension from sniffed MIME, `ToolResult.Images`
  lists every saved path unconditionally (the vision/text-only split is
  `appendToolResults`' job, tested in 16.7), result text contains
  path/dimensions/size/model.
- Multi-image (`n: 2`): two files `image_<ulid>-1.png` / `-2.png`, both listed
  in `Output` and `Images`; `n > max_outputs` rejected before spend; `n > 1`
  against `Capabilities.Multi == false` triggers `unsupported_option` before
  spend; fewer images than requested triggers `no_image` naming the shortfall.
- Extension replacement: `path: hero.JPEG` + PNG response → `hero.png`.
- Default stem: no `path` → `<output_dir>/image_<ulid>.png`.
- `save_root: session` → file under `$HOME/.goa/images/<session>/` (use
  `t.Setenv("HOME", t.TempDir())` and `agentic.WithSessionID(ctx, "s1")`);
  missing session id in ctx falls back to the project dir with a note.
- Overwrite matrix: existing different file with `ask`/`always`/`never`; same
  file rewritten without asking.
- Jail/protected: `path: ../outside.png`, `path: .git/x.png`,
  symlinked-out parent → denied *before* the provider is called (assert the fake
  provider was never invoked).
- Input images: path, http URL (fake fetcher), data URL; oversized; wrong MIME;
  GIF accepted; more than `max_input_images` rejected.
- Model selection: `model` naming a set entry → that model on the wire;
  bare unique id (`gpt-image-1`) resolves to its ref; `model` outside the
  set → `model_not_allowed` listing the refs; omitted → first *usable*
  entry in priority order; a skipped higher-priority entry (missing key) appends
  the priority note to the result text.
- Schema enum matches the servable set (no stale ref after removing an
  entry from config and reloading).
- Error taxonomy → message content (each kind once).
- Cancellation: cancel the context mid-call → `cancelled`, no file.
- Timeout: provider that sleeps past a 1 s configured timeout → `network`/
  timeout error, no file.
- Progress: `ProgressFunc` receives ≥1 status with the model name.

### 16.5 Policy integration (`internal/perms/path_policy_test.go`, `internal/app/…`)

- `extractToolPaths("generate_image", …)`: with `path`, without `path` (uses the
  configured output dir), with a non-path prompt only.
- `decideAsk`: `generate_image` always asks; `decideSolo`: inside allowed,
  outside denied, `.goa` denied.
- `extractApprovalPaths` + `approvalKey`: "authorize always" on a relative path
  produces the same key as the absolute form.
- Guard rules: a mode guard denying `generate_image` produces the mode's
  message.
- `toolaccess`: `Access` reports the resolved `WritePaths` (one per output
  image) and an empty `Category`; `Conflict` is true against a second
  `generate_image` writing the same path and **false** against `webfetch` (its
  `Access` is empty) and against a `generate_image` writing a different path.

### 16.6 Renderer (`tools/imagegen/renderer_test.go`)

- `RenderCall` truncated prompt, `edit:` prefix, partial marker.
- `RenderResult` one-line collapsed form, error first line + hint, expanded form
  with references.
- ANSI hygiene: output passes the existing `tools/ansi_cleanup_test.go` style
  checks (no raw control bytes, width-safe truncation with `internal/ansi`).

### 16.7 Attachment end-to-end (`internal/agentic/…`)

- Extend the existing fake-provider pattern from
  `agent_tool_images_test.go`: a `generate_image`-shaped tool result with
  `Images` reaches a vision model as an encoded data URL and a text-only model
  as `ToolImageOmittedPlaceholder` (no image part).
- History round-trip: `EventsToHistory` preserves the image path
  (`tool_image_history_test.go` already covers the mechanism; add the tool name).
- Append-only check: after the tool result, a second round's request contains
  the exact same tool-result message bytes (guards against a rewrite regression).

### 16.8 Live provider test (real wire, existing provider config)

Skipped unless `GOA_IMAGE_LIVE=1`. Purpose: exercise the **real config loader,
gate and protocol** against a live host — mocks cannot catch a shape change. It
builds a normal `config.Config` from a temp project (`.goa/config.yaml` with
`providers:` + `tools.image_generation`), so §5.1's cascade and §6.1's gate run
for real; env vars are *not* a backdoor around them.

**Two live tiers, because this machine has two different routes and only one is
free.**

**T1 — Codex OAuth, hosted tool (zero marginal cost, the default tier).**
Verified end to end on this machine: HTTP 200, one PNG, item contract per §7.5.

```yaml
providers:
  - id: openai-codex
    endpoint: https://chatgpt.com/backend-api
    api: openai-responses-images
models:
  - id: any-chat           # the codex chat model; irrelevant to the gate
tools:
  image_generation:
    models: [openai-codex/gpt-5.6-luna]
```

Assertions: the request carries the hosted tool item (not a `function` entry);
the decoded item is selected by `type == "image_generation_call"`; the bytes
are a decodable PNG; `Images` is populated and the result text names model +
dimensions; `revised_prompt` is logged, never in the model-facing text. This is
the tier that must be green for the completion criterion, and it is the only
one that costs nothing.

**T2 — OpenRouter, both routes (paid, opt-in).**

```yaml
providers:
  - id: openrouter
    endpoint: https://openrouter.ai/api/v1
    api_key: ${OPENROUTER_API_KEY}
models:
  - id: mock-chat          # any chat model; irrelevant to the gate
tools:
  image_generation:
    models:
      - openrouter/google/gemini-3-pro-image     # chat route (§7.10)
      - openrouter/recraft/recraft-v4.1-flash-v2 # /images route (§7.9)
```

Assertions, four paid calls maximum:

1. chat route create → one file under `generated-images/`, sniffs as PNG/JPEG,
   `Images` populated, result text names model + dimensions + size; the prose
   `content` from the choice is preserved in the result.
2. `/images` route create → same assertions, different codec.
3. edit → `input_references: [<file 1>]`, prompt "make it blue" → a second,
   distinct file; the first is not rewritten.
4. no-spend failures: empty prompt → `invalid_request`; a ref outside the set →
   `model_not_allowed`; a `size` on a model whose descriptor lacks it →
   `unsupported_option`. None of the three may reach the network.

Guards: `GOA_IMAGE_LIVE_MAX_USD` (default `0.05`) aborts before the call when the
model's discovered per-image price exceeds the cap; `GOA_IMAGE_LIVE_MODEL`
overrides the model; `GOA_IMAGE_LIVE_TIER=codex|openrouter|both` selects tiers
(default `codex`). Cheap alternates for the runbook (per-image, from
`/images/models/{id}/endpoints`): `recraft/recraft-v4.1-flash-v2` `$0.007`,
`bytedance-seed/seedream-5-5` `$0.02`; `$0`-priced entries are promos and must
not be treated as free. Never assert pixel content — only decodability,
dimensions and file identity.

**Precondition — spend capability.** The reference environment's OpenRouter key
is capped at `$0.00` (verified: `POST /images` → 403 `Key limit exceeded`), so
T2 **skips, does not fail**, when the preflight hits `insufficient_quota`
(§7.9). The free half — discovery (`GET /images/models`), pricing
(`/images/models/{id}/endpoints`) and the gate — always runs and is verified by
`e2e/imagegen_probe.sh`; T2 runs as soon as a key with a real limit is
configured. T1 has no such precondition, which is why it is the default tier.

### 16.9 e2e

Two tiers. **T-mock** is the CI/`run_all.sh` scenario; **T-live** is opt-in.

**T-mock — `e2e/t5_imagegen.sh`** (new file; `t1..t4` stay untouched):

1. `e2e/mockllm/server.py` gains `POST /v1/images` returning a real 1×1 PNG as
   `data[0].b64_json` with `usage.cost: 0`, a `?format=url` variant returning
   `data[0].url` plus a matching `GET /img/one.png` byte route, and a
   `POST /v1/chat/completions` variant answering with
   `modalities:["image"]` + `choices[0].message.images[].image_url` (data URL) so
   **both** OpenRouter routes are exercised (§7.9, §7.10); plus canned chat
   responses that (a) call `generate_image`, (b) answer with `read include_image`
   for the returned path, (c) end the turn.
2. The scenario writes `PROJ/.goa/config.yaml` with
   `providers: [{id: mockimg, api: openai-images, endpoint: <mock>/v1, api_key: mock}]`
   and `tools.image_generation.models: [mockimg/mock-image-1]` — the **real**
   loader and gate, no test-only bypass. A second variant omits `models`
   entirely and asserts the tool still appears (§6: provider capability is the
   only enablement condition, and the route default answers).
3. It runs `ptydrive` against `goa` in `$PROJ` and asserts: the tool-call block
   renders; a non-empty result line names the model and path;
   `$PROJ/generated-images/*.png` exists and starts with the PNG magic; a second
   turn reads it back (vision model → attachment, text-only → deterministic
   placeholder, asserted on the transcript); `results.tsv` gets a row; no raw
   ANSI leaks (reuse `e2e/clipimg.sh` helpers).
4. `e2e/run_all.sh`: add `t5_imagegen` to the `for t in …` list only.

**T-live — `e2e/t6_imagegen_live.sh`** (opt-in via `GOA_E2E_LIVE=1`): drives the
same TUI scenario as T-mock but against the host configured in the user's own
`~/.goa/config.yaml`, asserting the §16.8 assertions for the tier selected by
`GOA_IMAGE_LIVE_TIER` (default `codex`: the zero-cost hosted-tool path; `both`
adds the OpenRouter routes and their no-spend failures). Skips with a clear
message when no image-capable provider is configured, when the required
credential is absent, and when the key is spend-capped; prints the resolved model
+ price it is about to spend.

**T-probe — `e2e/imagegen_probe.sh`** (shipped with this review; runs today, no
implementation needed): the free path lists `/images/models`, prints the
cheapest sampled models with their real per-image price, and asserts ≥1 usable
entry from the existing key; `GOA_IMAGE_SPEND=1` adds one `POST /images`,
validates the returned bytes decode as PNG/JPEG and prints `usage.cost`.
Exit `3` = the key is spend-capped (skip, not a test failure).

**Wiring:** T-mock joins `run_all.sh`; T-live and T-probe are documented in
`e2e/README.md` under "live / spend" and never run unattended.

### 16.10 Retry seam and session helper (`internal/agentic/tool_retry_test.go`, `session_context_test.go`)

- Retryable tool error (`IsRetryable` true) → the loop retries the call once
  with the same input, then surfaces the error if it persists; the model sees
  one tool result, not two.
- Non-retryable error (BaseTool default) → surfaced immediately, exactly as
  today (regression guard for every existing tool).
- The automatic retry emits a transient progress/status line and is visible in
  the transcript as a retry annotation, never as a duplicate tool-result
  message (append-only history preserved).
- `WithSessionID`/`SessionIDFromContext` round-trip; missing value returns the
  zero value without panicking.

---

## 17. Documentation

- `docs/TOOLS.md`: new section "generate_image" — schema, model-set
  resolution order (allow / deny / discovery / default), capability gate (6.1),
  failure taxonomy, worked example (create + edit), and the "one call, n files,
  every image billed" rule.
  Must state explicitly that the tool is **on by default** and reachable
  through `tool_search` (`select:generate_image`) rather than the always-on tool
  list, so an agent that needs an image searches for it instead of guessing a
  name.
- `docs/CONFIGURATION.md`: `tools.image_generation` block with defaults; the
  global kill switch (`enabled: false`, or
  `GOA_TOOLS_IMAGE_GENERATION_ENABLED=false`); the model-set semantics
  (`models` index 0 = default, a non-empty list replaces discovery wholesale,
  `disabled_models` always subtracts and wins, `auto_detect: false` turns
  discovery off; the three list fields are YAML-only — the env walker has no
  slice support); the rule that **the tool is enabled by provider capability,
  not by a model list**; `output_types` on top-level model entries; worked
  example for an OpenAI-compatible image host.
- `docs/PROVIDERS.md`: all six image API values — `openai-images`
  (`/images/generations`, `/images/edits`), `openrouter-images`
  (`POST /images`), `openrouter-chat-images` (chat completions +
  `modalities`), `google-images` (`:generateContent`), `google-imagen`
  (`:predict`), and `openai-responses-images` (hosted `image_generation`
  tool) — their base URLs, which host families are detected automatically, which
  native options each accepts, and the `extra`/`native` pass-through rules.
- `docs/PROVIDERS.md` (discovery recipe): how a model becomes auto-discovered —
  add `output_types: [image]` to its entry in
  `internal/agentic/provider/models/model_overrides.yaml`, so a user with no
  explicit `models` list gets it in the selectable set (the tracked
  `models/api.json` carries no image-output models, so it cannot drive discovery;
  and neither table gates the tool — that is provider capability).
- Single reverse-reference: both `docs/TOOLS.md` and `docs/CONFIGURATION.md`
  cross-link to a one-line "turn it off" snippet, since "default on" is the
  only behavior a user is likely to want to undo.
- `docs/USER-GUIDE.md`: user-facing how-to ("ask for an image", where files
  land, how to change the folder, cost note, permission prompts).
- `docs/ARCHITECTURE.md`: one paragraph + the layer diagram from §3 in the
  tool/provider sections.
- `docs/AGENTIC-SDK.md`: `ImageProvider` interface, registry, and how a new
  image protocol is added in ~80 lines.
- Embedded tool docs: `tools/imagegen/generate_image.{short,long}.md` (§8.2).
- `AGENTS.md`/project rules: nothing to change; the plan follows the existing
  conventions (embedded docs, `internal.ToolError`, renderer registration).
- Remember `internal/agentic/provider/models/api.json` is tracked and
  regenerated. Phase 2 does **not** depend on it (it holds zero image-output
  models today); if a future regeneration does surface image output
  modalities, that churn must be committed with the change and §6.2's
  precedence rule (curated `model_overrides.yaml` wins on conflict) re-checked.

---

## 18. Phased implementation plan

Each phase is shippable, gated by its own acceptance criteria, and leaves the
tree green (`go vet ./...`, `go test -count=1 -race -cover ./...`,
`gocognit -over 15`, `gocyclo -over 12`).

### Phase 0 — Types and registry skeleton (no behavior change)

Deliver: `schema/image_request.go` (incl. `ImageCapabilities`, `ParamSpec`,
`ImageModelRef`), `provider/images/registry.go` + `ImageProvider` interface
(incl. `Capabilities()`), the `ApiOpenAIImages`/`ApiGoogleImages`/
`ApiGoogleImagen`/`ApiOpenAIResponsesImages`/`ApiOpenRouterImages`/
`ApiOpenRouterChatImages` constants in `schema/api.go`,
`images.APISupportsImageGeneration`, and the `provider/model` ref parser used
by the model set, plus two small agentic additions:
`internal/agentic/session_context.go` (`WithSessionID` +
`SessionIDFromContext`) and `internal/agentic/tool_retry.go` (bounded retry
consuming `Tool.IsRetryable`, see 7.7).

Acceptance:
- `go build ./...` clean; no existing behavior touched (every current tool
  returns false from `IsRetryable`, so the retry seam never fires).
- Registry tests: register/get/clear, duplicate registration panics (parity with
  `provider/registry.go:47`), concurrent access race-free.
- `APISupportsImageGeneration` matrix test green; ref parser table test green
  (well-formed, missing provider, duplicate, empty).
- 16.10 green: retryable-error retry-once, non-retryable untouched, session
  helper round-trip.

### Phase 1 — OpenAI-Images + both OpenRouter protocols

Deliver: `provider/images/sizing.go` + `provider/images/params.go` +
`provider/openai/images.go` + `provider/images/shared.go` +
`provider/openrouter/images.go` (§7.9) +
`provider/openrouter/images_chat.go` (§7.10) +
`provider/openrouter/models.go` (the two-listing merge) + registration in
`init()`.

Both OpenRouter routes ship here, not later: they are the only protocols the
reference configuration can exercise, so they are what makes §16.8/§16.9's live
tier possible before any other host is available, and together they validate
that the `ImageRequest` variant is not OpenAI-shaped by accident — the chat
route maps the same vocabulary onto `image_config` instead of top-level fields.

Acceptance:
- All §16.1 OpenAI cases green against `httptest`, including multipart edit and
  every size family.
- Both OpenRouter codecs green, including the chat route's `finish_reason`
  guard, `message.images[]` data-URL parsing, and `content` preservation.
- Descriptor validation: a `size` on a model whose descriptor lacks it is
  `unsupported_option` **before** any HTTP call (assert the server never sees a
  request), and `resolution` accepts `1.5K`/`2.5K`/`3.5K` when advertised.
- No goroutine leaks (`goleak`-style check via `t.Cleanup` + `httptest`
  `CloseClientConnections`); p95 of the package suite < 5 s.
- Protocol file under complexity budget; `staticcheck` clean.

### Phase 2 — Google protocols + discovery metadata

Deliver: `provider/google/images.go` (`generateContent`, §7.3) and
`provider/google/imagen.go` (`:predict`, §7.4); `output_types` in `ModelConfig`,
`Model`, `modelsdev.go` mapping, curated `model_overrides.yaml` entries.

Acceptance:
- §16.1 Google cases green for both endpoints, each pinned by a golden body.
- `output_types` round-trips through config load/merge/deepcopy
  (`config/config_deepcopy.go`) and validation rejects unknown values.
- Auto-detection prerequisites land here (`output_types` field + curated
  entries); the `imagegen.ImageModels(cfg)` walker itself ships in Phase 3 with
  the gate.

### Phase 3 — Config block and gate

Deliver: `config/config_imagegen.go`, `default.yaml` block, validation, env
cascade; `tools/imagegen/resolve.go` with `ModelSet(cfg)` (allow/deny/
discovery/default, §10.1), `ImageGenAvailable(cfg)` + `ResolveImageModel(cfg,
requested)`; `provider/images/detect.go` + `discovery.go` (host detectors and
model sources, §6.2/§10.2); `internal/app/tools_reload.go` hot-reload hook (6.3).

Acceptance:
- 16.2 and 16.3 green, including the chat-model-independence regression test
  (text-only and vision active models produce identical availability).
- Defaults asserted against the embedded YAML, and a default-config test proving
  the tool is ON when any image-capable provider is configured (no `models`
  needed), plus OFF when `enabled: false`.
- Env cascade: `GOA_TOOLS_IMAGE_GENERATION_ENABLED=false` observed in
  `cfg.Tools.ImageGeneration.Enabled` (scalar fields only; `models` and
  `disabled_models` are YAML-only, see 5.1).
- Detection test: a config with one `openrouter` provider and no explicit
  `models` yields an ordered set tagged with routes (chat route first); adding an
  explicit list replaces discovery entirely (no merge); `disabled_models` then
  subtracts from that list.
- A user-declared top-level model with `output_types: [image]` and no curated
  entry is auto-detected (the documented "new hosted model" path).
- Hot reload: editing the config and firing the watcher callback re-runs
  `registerImageGenTool`; the tool appears/disappears without a restart.
- A config whose model set has one servable and one unservable entry registers
  the tool, exposes only the servable entry in the schema enum, and reports the
  rejection reason for the other.

### Phase 4 — Tool: create path

Deliver: `tools/imagegen/{tool,params,resolve,save}.go` (no input images yet),
bootstrap registration, policy integration (§11.1), validation, and the
`Deferred()` marker (§6.5) so the schema never ships eager in an interim
build.

Acceptance:
- §16.4 happy path / extension / default stem / overwrite / jail / resolution /
  error taxonomy / cancellation / timeout / progress cases green.
- §16.5 policy tests green.
- Manual check in the TUI: tool appears only with an image model configured;
  approval dialog appears in confirm mode; Deny writes nothing and spends
  nothing.

### Phase 5 — Input images (edit/reference) + Seedream-style host

Deliver: `tools/imagegen/inputs.go`, edit/reference wiring, `save_root: session`,
`overwrite` matrix, plus a documented configuration recipe for an
OpenAI-Images-compatible Seedream host (endpoint verified against that host's
docs during this phase).

Acceptance:
- §16.4 input-image cases green (path/URL/data URL/limits/MIME).
- Multipart vs JSON edit selection verified end-to-end with the fake provider
  and a real-host smoke test recorded in the phase PR description (not in CI).
- Editing the same file twice in one session works (extension stability, no
  temp-file leftovers).

### Phase 5b — Hosted Responses `image_generation` protocol (§7.5)

Deliver: `provider/openai/responses_images.go` + `responses_images_decode.go`
(`api: openai-responses-images`), registered like the others; selection through the
same model-set refs. **No chat-transport change**: the codec builds and posts its
own Responses body, which is what makes the only free route on a machine with a
Codex account reachable (§7.5).

Acceptance:
- Request body carries `tools:[{type:"image_generation", …}]` with only the
  supported option subset; golden-body test.
- `protocol/openai_responses.go` and `schema.ToolSchema` are unchanged by this
  phase: the hosted-tool branch they were going to gain was a dead seam, since
  nothing on the chat path can reach it (§7.5).
- `image_generation_call` items decode to an `ImageResponse`; a null `result`
  is classified by `status`; a non-completed `status` never contributes bytes
  even when `result` is present; `revised_prompt` lands in
  `ImageResponse.RevisedPrompt` and never in the tool result text.
- Payload selection is by `type == "image_generation_call"`; a golden SSE body
  containing reasoning `encrypted_content` yields exactly one image (§16.1).
- The `openai-codex` detector (§6.2) lands with the codec, so gate and codec
  cannot disagree.
- The live T1 tier (§16.8) is green against the real Codex account: one PNG,
  decodable, `Images` populated.
- No chat-stream code path is touched (assert by grepping the diff and by a test
  that the chat `ApiProvider` registry is unchanged).

### Phase 6 — Attachments, renderer, cost line, search exposure

Deliver: `Images` attachment, downscale note, `renderer.go` + registration,
usage/cost line.

Acceptance:
- §16.6, §16.7 and the §16.3 tool_search cases green.
- The tool's schema is absent from the eager request and present after a
  `tool_search` load; a direct call before loading returns the
  deferred-redirect error naming `select:generate_image`.
- TUI shows one-line collapsed result; expanded shows the reference list; a
  vision model critiques its own output in the next round (manual + e2e
  scenario).
- No raw ANSI leakage (`ansi_cleanup` tests).

### Phase 7 — Docs, e2e, hardening

Deliver: §17 documentation, the §16.9 e2e tiers (`e2e/t5_imagegen.sh`,
`e2e/t6_imagegen_live.sh`, the `mockllm` image routes and the `run_all.sh` loop
entry; `e2e/imagegen_probe.sh` already exists), live integration test
(build-tagged, §16.8), long/short embedded docs, final complexity/coverage pass.

Acceptance:
- `go test -count=1 -race -cover ./...` green; `tools/imagegen` ≥ 85 %;
  protocol packages ≥ 90 %.
- `gocognit -over 15`, `gocyclo -over 12` clean for every touched package.
- Docs mention every config key, every API value, and every error kind.
- e2e scenario passes in `e2e/run_all.sh`.
- `specs/image-generation-plan.md` status updated to "Implemented" with the
  phase-PR links.

### 18.9 Implementation record — where the build corrected the plan

These are the deltas between this document and the shipped code. Each was a
finding, not a preference.

1. **The hosted route's model set is the provider's configured models** (§10.2
   rule 3, now implemented). `detectedRefs` used to skip every route without a
   `DefaultModel`, which silently excluded `openai-codex` — the one provider
   family that costs nothing and the reason the feature exists. Found by the
   live tier: on a Codex-only machine the gate stayed closed. A hosted provider
   with no models configured is now its own closed-gate reason.
2. **A default the route cannot honour is not sent** (§7.8 boundaries). The
   tool filled `aspect`/`resolution` from config for every route, and the
   hosted Responses protocol publishes only `size` — so the tool's own default
   tripped its own validator on every call. `applyDefaults` now takes the
   route's capabilities; an *explicit* unsupported value still fails closed.
3. **Codec packages must be imported by the binary.**
   `provider/openrouter` was imported only by its own tests, so the shipped
   binary had no codec for either OpenRouter route: the gate opened and the
   call found nothing to run. `cmd/goa/main.go` registers it now, and the live
   test imports the codec packages explicitly instead of trusting the binary
   under test.
4. **§11.1's `PathPolicy.OutputDirs` seam was deliberately not built.** The
   tool polices its own destinations (traversal, `.goa`/`.git` protection, the
   bash jail, `overwrite`), so a second policy layer would duplicate the rules
   and could disagree with them. `perms` polices the declared `path` only, and
   an unnamed destination is left to the tool.
5. **The renderer lives in `tui/imagegen`, not `tools/imagegen`** (§12). `config`
   imports `tui` for the setup wizard, so a renderer inside the config-aware
   tool package closed an import cycle. The tool name is duplicated as
   `tui/imagegen.ToolName` and a test keeps the two in sync.
6. **The `Environment` seam (§6.3, §11.2, §16.4) is closures, not a snapshot.**
   Config, credentials, project dir, session id and the bash jail all move while
   the tool stays registered (/config, hot reload, a new session, a SOLO jail
   toggle), so the tool reads them through functions.
7. **The live tier is split by cost** (§16.8): T1 is the Codex subscription
   route (must stay green), T2 is paid and refuses to run without
   `GOA_IMAGE_LIVE_MAX_USD`, skipping — never failing — when the key is capped.
8. **e2e is `e2e/t5_imagegen.sh`, driven by the mock LLM.** A scripted mock
   keeps the scenario deterministic and free while still exercising the whole
   path below the model (deferral → gate → set → codec → wire → file → text);
   the mock gained a `tool_once` rule so a script can chain `tool_search` into
   the tool it loads.
9. **The coverage target is enforced per new file, not per package.** Three
   protocol packages (`google`, `oauth`, `schema`) were already below the
   project's 90 % internal bar before this work, and the new code raised every
   one of them (`google` 42 % → 61 %, `schema` 72 % → 76 %, `openai` 78 % → 85 %,
   `provider` 83.9 % → 84.0 %, `oauth` unchanged at 66 %). Measured per file, the
   new layers sit at `provider/images` 96 %, `schema/image_request.go` 99 %,
   `openai/images.go` 98 %, `openai/responses_images*.go` 100 %,
   `google/images_decode.go` 96 %, `openai/images_body.go` 89 %,
   `google/images.go` 89 % (`buildGenerateBody` 88 %), `openrouter/*` 93 %,
   `tools/imagegen` 90 %. What remains uncovered is unreachable defensive code
   (the `json.Marshal` failure branches in `toMap`, the empty-`Data` guards) and
   the inherited chat codecs; both are recorded here rather than papered over
   with tests that assert nothing.

Measured on the reference machine: `openai-codex/gpt-6-luna` returns a
1254×1254 PNG in ~15 s through the hosted tool; the e2e scenario writes a
997,978-byte file at the requested path.

---

## 19. Risks and mitigations

| Risk | Mitigation |
| --- | --- |
| A call bills a model the user did not allow | The model set is the only source of truth; the `model` enum is generated from it, and out-of-set requests fail with `model_not_allowed` (§10.4) |
| Priority silently ignored | Default = first usable entry in priority order; a skip is named in the result text (§10.3) |
| Tool advertised with a broken configuration | The gate asks only "is a provider image-capable and credentialed?", returns a specific reason otherwise, and the tool is hidden (no tokens spent) (§6.1) |
| The tool is off although a provider could serve images | Enablement never depends on a model list; an empty set falls back to the route default (§6.1, §10.3) |
| A disabled model still answers | `disabled_models` is applied last and subtracts from an explicit `models` list too; the schema enum is rebuilt on reload (§10.1, §16.3) |
| Path policy gap: default output dir bypasses approval | `extractToolPaths` returns the effective dir; `generate_image` is always-ask in confirm modes (§11.1) |
| Parallel generations race on one file | `toolaccess.WritePaths` (one per output file) conflict on overlap; unique `image_<ulid>` stems by default; empty `Category` so different-file generations still run in parallel (§11.4) |
| Huge or malformed provider output | Sniffed MIME whitelist, 32 MiB output cap, `no_image`/`server` taxonomy |
| Attachment inflates context on every round | Attach only for vision models (dropped in `appendToolResults`); at most 4 attachments per call; downscale note; long doc discourages redundant `read include_image` |
| Host-specific quirks (size sets, `response_format`) | Per-model size table + model-family-aware `response_format` + `extra`/`native` pass-through + `unsupported_option` message naming the alternative |
| Long call trips loop/stall guards | 180 s default timeout, progress ticker, `n` capped by `max_outputs` |
| Retry double-bills a completed image | Image generation is **at-most-once**: `IsRetryable` is false for every kind, and the error text invites an explicit retry instead (§7.7, §7.8) |
| Secret leakage in errors/logs | Errors never echo headers or keys; the tool logs model ref + path only (`internal/agentic` logger conventions) |
| Signed provider URL expires before download (`data[].url`, 24 h) | Download inside the same call; `b64_json` is the default so most hosts skip the URL entirely; a fetch failure is `network` (retryable), never `no_image` (§7.9, F10) |
| `n` accepted by config but rejected by the model | Clamp to the model's capability descriptor intersected with `max_outputs`, failing with `unsupported_option` naming both numbers **before** spending (§7.9, F9) |
| Promo pricing mistaken for free | Never encode "free"; cost reads `usage.cost` first, then `image_cost_usd`, and omits the clause when both are unknown (§14, F11) |
| OpenRouter's image API is new and may shift shape | Golden-body codec tests pin path, body and envelope; a shape change fails CI instead of silently yielding `no_image` (§16.1, F1) |

## 20. Open questions / future work

1. **Streaming partial previews** — needs a TUI graphics path (Kitty/iTerm2
   image protocol) before it is worth wiring; revisit with
   `tui/terminal.go`'s capability negotiation.
2. **Inpainting masks** — protocol support exists (OpenAI `mask`); expose as a
   tool param only with a `mask` input path and an explicit doc note, since a
   wrong mask is a costly silent miss.
3. **`n > 1` beyond `max_outputs`** — multi-image calls up to `max_outputs`
   (default 1, ceiling 4) are in scope (§9, §11.2); anything larger needs a
   pagination/selection contract and stays out.
4. **GIF/animated output** — codex's `gif` argument; needs a second codec and an
   animation-aware preview.
5. **"Last N conversation images" as references** (codex
   `num_last_images_to_include`) — conflicts with append-only history
   expectations (re-uploading earlier images changes the request body), needs a
   deliberate design around cache keys.
6. **Per-image budget enforcement** — hook into `agent_budget.go` once
   `ImageCostUSD` proves too coarse.
7. **ZCode-server ToolHub provider** — only if Goa grows a server-backed tool
   proxy; the interface is ready (`api: zcode-toolhub`).
8. **Per-model set metadata** — the list is a flat ordered set of refs;
   per-entry overrides (its own cost, timeout, default aspect) would need a
   struct form (`models: [{ref, cost_usd, timeout_seconds}]`). Deferred until a
   real need appears; the string form stays the documented one.
9. **kimi-code / Kimi for Coding — ruled out, do not revisit.** Measured: 6
   models with `modalities.output: ["text"]`, and `POST /images/generations`
   answers 404 `resource_not_found_error` (§1.6, §2.3 of the review). Kimi
   support is vision *input* only. If the provider ever ships an image API, it is
   one `Detector` plus one codec registered against its endpoint — no tool-layer
   change (§6.2).
10. **A `pi-image`-style native gateway protocol** — `POST {base}/image` with
    `{model, context, options}` returning typed output blocks is the cleanest
    shape seen (§1.7) and would remove per-provider knob mapping. Out of scope
    while Goa's providers are OpenAI/Google/OpenRouter-shaped; the `ImageProvider`
    interface already admits it.
11. **Visibility is a surface, not a side effect (§12, §16.5).** The tool was
    listed in `/tools` and documented, but `/config` reached it only as one row in
    the generic optional-tool picker, and `tools.image_generation.*` had no
    setters — so a knob could be read but not changed from the UI. `/config` →
    **Image generation** is now its own page with a single table
    (`imageGenRows`) driving both the render and the edit, each row carrying the
    config key it writes; the switch goes through `ApplyToolToggle`, so it
    registers or unregisters the tool through the same gate the startup path uses
    and needs no restart. A closed gate is stated where the switch is
    (`on · blocked: <reason>`) instead of reading as a plain `on`.
12. **The setter wrote to the wrong layer for a project-scoped section.**
    `persistConfigValue` defaulted to the HOME file, while the enable switch it
    belonged to was already being written to `<project>/.goa/config.yaml` by
    `persistToolToggle` — so one section split across two files and a toggle read
    back a different value than it had written. `projectScopedConfigPrefixes`
    (`tools.image_generation.`) makes the whole section land in one file, whichever
    layer the previous value came from. Found by the filmstrip test asserting on
    the file's bytes, not on the in-memory config.
13. **A cleared tri-state must persist as a key removal.** `jail: inherit`
    resolved to a nil `*bool`, and the value writer fell back to "write the scalar
    I was given" — writing the string `"inherit"` into a `*bool` field and making
    the config file fail to load on the next start. `configValueAtPathOK` reports
    *not stated* separately from *false*, and the writer removes the key instead
    of inventing a value.
14. **The e2e scenario was not hermetic.** `e2e/t5_imagegen.sh` reuses its
    project dir, so a `t5.png` from an earlier run made the tool correctly refuse
    with `file_exists` — and T5.3/T5.4 then passed on the *stale* bytes, which is
    the worst kind of green. The scenario now clears the target artifact before
    the run, so "the image exists" means "this run wrote it"; a file that cannot be
    cleared fails the scenario instead of being ignored. Two consecutive runs pass
    with fresh bytes each time (967,659 B and 999,106 B on the reference machine).

## 21. Appendix — request/response samples

### 21.1 OpenAI-Images create

```http
POST /v1/images/generations
Authorization: Bearer $OPENAI_API_KEY
Content-Type: application/json

{"model":"gpt-image-1","prompt":"a lighthouse at dusk, oil painting","n":1,"size":"1536x1024","output_format":"png"}
```

```json
{"created":1730000000,"data":[{"b64_json":"iVBORw0KGgo…"}],"size":"1536x1024","output_format":"png","usage":{"input_tokens":18,"output_tokens":4160,"total_tokens":4178,"output_tokens_details":{"image_tokens":4160}}}
```

### 21.2 OpenAI-Images edit (multipart, owned bytes)

```http
POST /v1/images/edits
Content-Type: multipart/form-data; boundary=…

model=gpt-image-1
prompt=make the sky stormy
image[]=@image-0 (image/png)
size=1024x1024
```

### 21.3 Google-Images create

```http
POST /v1beta/models/gemini-2.5-flash-image:generateContent
x-goog-api-key: $GOOGLE_API_KEY

{"contents":[{"role":"user","parts":[{"text":"a lighthouse at dusk, oil painting"}]}],
 "generationConfig":{"responseModalities":["IMAGE"],"imageConfig":{"aspectRatio":"3:2","imageSize":"1K"}}}
```

```json
{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"iVBORw0KGgo…"}}]},"finishReason":"STOP"}],
 "usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":1290,"totalTokenCount":1302}}
```

### 21.4 Result text

```
Generated 1 image with openai/gpt-image-1 (1536x1024, 2.8 MiB, ≈ $0.04).
Saved: generated-images/image_01J8Z4K2.png
If the image is attached above, no need to read it again; otherwise call read
with include_image: true to view it.
```

### 21.5 Result text when the gate is closed (tool was already hidden)

```
generate_image is unavailable: none of tools.image_generation.models is
servable: openai/gpt-image-1 (provider has no API key).
Set the key or list an image model whose provider is configured:
  tools:
    image_generation:
      models:
        - openai/gpt-image-1
```

### 21.6 Result text with an agent-chosen model

```
Generated 1 image with local-ark/seedream-4 (2048x2048, 4.2 MiB).
Saved: generated-images/image_01J8Z4K4.png
If the image is attached above, no need to read it again; otherwise call read
with include_image: true to view it.
```

### 21.7 OpenRouter-Images create (§7.9)

```http
POST /api/v1/images
Authorization: Bearer $OPENROUTER_API_KEY
Content-Type: application/json

{"model":"google/gemini-2.5-flash-image","prompt":"a lighthouse at dusk, oil painting","n":1,"aspect_ratio":"3:2","resolution":"1K"}
```

```json
{"created":1748372400,
 "data":[{"b64_json":"iVBORw0KGgo…","media_type":"image/png"}],
 "usage":{"prompt_tokens":0,"completion_tokens":4175,"total_tokens":4175,"cost":0.03}}
```

With `response_format: "url"` the same call returns
`{"data":[{"url":"https://storage.googleapis.com/…","media_type":"image/png"}],"expires_at":1748458800}`
— download before the 24 h expiry.

### 21.8 OpenRouter chat route create (§7.10)

```http
POST /api/v1/chat/completions
Authorization: Bearer $OPENROUTER_API_KEY
Content-Type: application/json

{"model":"google/gemini-3-pro-image",
 "messages":[{"role":"user","content":[{"type":"text","text":"a lighthouse at dusk, oil painting"}]}],
 "stream":false,
 "modalities":["image","text"],
 "image_config":{"aspect_ratio":"3:2","image_size":"2K"}}
```

```json
{"id":"gen-1754500000-abc",
 "choices":[{"finish_reason":"stop",
              "message":{"role":"assistant",
                         "content":"Here is the lighthouse painting.",
                         "images":[{"type":"image_url",
                                     "image_url":{"url":"data:image/png;base64,iVBORw0KGgo…"}}]}}],
 "usage":{"prompt_tokens":14,"completion_tokens":4180,"total_tokens":4194,
          "completion_tokens_details":{"image_tokens":4160},"cost":0.04}}
```

Note the differences from §21.7 that justify a separate codec: the path
(`/chat/completions`), the knob names (`image_config.image_size` rather than
`resolution`), the `modalities` switch, and images arriving as data URLs inside
the assistant message instead of `data[]`.

### 21.9 Codex hosted-tool item (§7.5, measured)

```
event: response.output_item.done
data: {"type":"response.output_item.done","output_index":1,
       "item":{"type":"image_generation_call",
               "id":"ig_0bafb88e…",
               "action":"generate","background":"opaque","output_format":"png",
               "quality":"low","size":"1254x1254","status":"completed",
               "revised_prompt":"A simple minimalist graphic: one solid flat red square…",
               "result":"iVBORw0KGgo…"}}
```

The same `item` also appears under `response.completed` → `response.output[]`.
The sibling `reasoning` items in the same stream carry a base64
`encrypted_content` field — decoys, never image bytes (§7.5 rule 1).
