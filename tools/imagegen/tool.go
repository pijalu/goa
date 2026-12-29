// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package imagegen

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/agentic/provider/images"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
	"github.com/pijalu/goa/tools/common"
)

//go:embed generate_image.short.md generate_image.long.md
var toolDocs embed.FS

// progressInterval is how often the in-flight status is refreshed. A generation
// can take two minutes, and a silent tool call reads as a hang, so the status is
// re-emitted instead of published once (§9 step 6).
const progressInterval = 5 * time.Second

// Environment is everything the tool needs from the application, and nothing
// else: live config, credentials, and where the turn is running.
//
// It is a struct of accessors rather than a config value because every field
// changes while the tool stays registered: /config, a hot reload, a new session
// and the bash jail toggle all move without re-creating the tool. A func field
// left nil degrades to a documented default, so a test can supply one field and
// ignore the rest.
type Environment struct {
	// Config returns the live configuration.
	Config func() *config.Config
	// Credentials resolves provider credentials; nil means none are reachable,
	// which closes the gate with a reason instead of failing at request time.
	Credentials Credentials
	// ProjectDir is the root relative paths resolve against and the jail is
	// measured from.
	ProjectDir func() string
	// SessionID names the per-session output root when save_root is "session".
	SessionID func() string
	// BashJail reports whether the bash tool is jailed. An unset
	// tools.image_generation.jail inherits it (§5.1).
	BashJail func() bool
	// Exhaustion holds session-scoped quota-exhausted provider marks shared
	// across Tool instances serving the same session. NewTool allocates a
	// private tracker when nil.
	Exhaustion *ExhaustionTracker
}

// config returns the live config, or nil when the app has not wired one.
func (e Environment) config() *config.Config {
	if e.Config == nil {
		return nil
	}
	return e.Config()
}

// projectDir returns the project root, falling back to the working directory so a
// missing accessor never writes into "/".
func (e Environment) projectDir() string {
	if e.ProjectDir != nil {
		if dir := e.ProjectDir(); dir != "" {
			return dir
		}
	}
	return "."
}

// sessionID returns the current session identifier, or "" when unknown.
func (e Environment) sessionID() string {
	if e.SessionID == nil {
		return ""
	}
	return e.SessionID()
}

// bashJail reports whether the bash jail is on.
func (e Environment) bashJail() bool {
	return e.BashJail != nil && e.BashJail()
}

// Tool implements generate_image (§8, §9). It is synchronous: the caller waits,
// progress keeps the call visibly alive, and every file exists when the call
// returns (§2.2, §2.3).
type Tool struct {
	agentic.BaseTool
	env Environment
}

// NewTool builds the tool over an environment. BaseTool supplies the default
// IsRetryable=false, which is the at-most-once billing rule rather than a
// convenience: a retried image request is billed twice (§7.7).
func NewTool(env Environment) *Tool {
	if env.Exhaustion == nil {
		env.Exhaustion = NewExhaustionTracker()
	}
	return &Tool{env: env}
}

// Deferred withholds the schema from the request's tool array: an image call
// is rare, and the schema is one of the larger ones, so the model reaches it
// through the `tool` proxy on first use (§6.5).
//
// The marker is on the type, not the value, so the withheld set stays a pure
// naming question — the gate decides whether the tool exists at all, and an
// unregistered tool also leaves the discovery catalog.
func (*Tool) Deferred() bool { return true }

// Name returns the tool name.
func (*Tool) Name() string { return ToolImageGen }

// ShortDoc returns a one-line description of the tool.
func (*Tool) ShortDoc() string { return common.ReadDoc(toolDocs, "generate_image.short.md") }

// LongDoc returns the detailed usage contract.
func (*Tool) LongDoc() string { return common.ReadDoc(toolDocs, "generate_image.long.md") }

// Examples returns example invocations for documentation.
func (*Tool) Examples() []string {
	return []string{
		`{"prompt": "a red fox in fresh snow, low winter sun, shallow depth of field"}`,
		`{"prompt": "same scene at dusk", "images": ["generated-images/fox.png"], "aspect": "16:9", "resolution": "2K"}`,
	}
}

// Schema returns the model-facing schema. The model enum, the optional options
// and their per-model markings come from the live config and the allowed
// models' capabilities, so a reload changes what the model may ask for without
// re-registering the tool (§8, §10.1).
func (t *Tool) Schema() agentic.ToolSchema {
	cfg := t.env.config()
	return agentic.ToolSchema{
		Name:        ToolImageGen,
		Description: toolDescription,
		Schema: map[string]any{
			"type":       "object",
			"properties": t.schemaProperties(cfg),
			"required":   []string{"prompt"},
		},
	}
}

// toolDescription is the schema description. It states the two rules the model
// most often breaks: images are files, and one call bills every image.
const toolDescription = "Generate a new raster image from a prompt, or edit/reference existing images. " +
	"Runs synchronously; writes one file per image and returns their paths. " +
	"Use only when the user asks for an image."

// maxOutputs is the advertised `n` ceiling.
func maxOutputs(cfg *config.Config) int {
	if cfg == nil {
		return 1
	}
	return cfg.Tools.ImageGeneration.MaxOutputsOrDefault()
}

// maxInputImages is the advertised input-image ceiling.
func maxInputImages(cfg *config.Config) int {
	if cfg == nil {
		return 1
	}
	return cfg.Tools.ImageGeneration.MaxInputImagesOrDefault()
}

// Execute implements agentic.Tool.
func (t *Tool) Execute(input string) (string, error) {
	result, err := t.ExecuteContextWithResult(context.Background(), input)
	if err != nil {
		return "", err
	}
	return result.Output, nil
}

// ExecuteContext implements agentic.ContextTool.
func (t *Tool) ExecuteContext(ctx context.Context, input string) (string, error) {
	result, err := t.ExecuteContextWithResult(ctx, input)
	if err != nil {
		return "", err
	}
	return result.Output, nil
}

// LoopHints stabilises the pre-execution status line: a generation is slow enough
// that "Calling: generate_image" for two minutes looks stuck (§9 step 6).
func (*Tool) LoopHints() agentic.ToolLoopHints {
	return agentic.ToolLoopHints{
		Status: func(arguments string) string {
			var p params
			if err := json.Unmarshal([]byte(arguments), &p); err != nil {
				return ""
			}
			return "Generating image: " + trimPrompt(p.Prompt)
		},
	}
}

// ExecuteContextWithResult runs the whole flow of §9. Every failure returns a
// ToolResult with the error in Error, so the caller sees the message exactly once.
func (t *Tool) ExecuteContextWithResult(ctx context.Context, input string) (agentic.ToolResult, error) {
	var p params
	if err := json.Unmarshal([]byte(input), &p); err != nil {
		return failed(errInvalidInput(
			fmt.Sprintf("invalid JSON input: %v", err),
			`provide a JSON object such as {"prompt": "a red fox in snow"}`))
	}
	cfg := t.env.config()
	if cfg == nil {
		return failed(unavailable("no configuration is loaded"))
	}
	if err := p.validate(cfg); err != nil {
		return failed(err)
	}
	if available, reason := ImageGenAvailable(cfg, t.env.Credentials); !available {
		return failed(unavailable(reason))
	}
	refs, err := t.candidateRefs(cfg, p.Model)
	if err != nil {
		return failed(err)
	}
	return t.run(ctx, cfg, p, refs)
}

// call is one fully validated request: everything resolved before the first paid
// byte, so a bad path or option never costs money (§9 steps 4–5).
type call struct {
	params           params
	ref              schema.ImageModelRef
	request          schema.ImageRequest
	plan             plan
	jail             layout
	skippedProviders []string
}

// prepare resolves the model, the destinations and the inputs (§9 steps 2–5).
// It is the single-model entry point: the requested model, with no fallback walk.
func (t *Tool) prepare(cfg *config.Config, p params) (call, *internal.ToolError) {
	ref, err := t.selectModel(cfg, p.Model)
	if err != nil {
		return call{}, err
	}
	return t.prepareRef(cfg, p, ref)
}

// prepareRef builds one attempt for an already selected model: the route's caps
// decide which defaults are applied and which options validate, so a fallback
// model is prepared by exactly the rules the requested one obeyed (§7.8).
func (t *Tool) prepareRef(cfg *config.Config, p params, ref schema.ImageModelRef) (call, *internal.ToolError) {
	// The route is known before the defaults are applied, so a default the route
	// cannot honour is never sent (§7.8).
	caps := images.CapabilitiesFor(ref)
	p = p.applyDefaults(cfg, caps)
	jail := t.layout(cfg, p)
	specs, err := resolveInputSpecs(p.Images, jail)
	if err != nil {
		return call{}, err
	}
	request := p.request(ref, specs)
	if imgErr := images.ValidateRequest(ref.Provider, request, caps); imgErr != nil {
		return call{}, imageToolError(imgErr)
	}
	dest, err := resolvePlan(jail)
	if err != nil {
		return call{}, err
	}
	return call{params: p, ref: ref, request: request, plan: dest, jail: jail}, nil
}

// candidateRefs is the attempt list for one call: the requested model (the set's
// default when none was named) followed by the set's remaining models in priority
// order. Every candidate is one the user allowed — the set is the allow-list.
func (t *Tool) candidateRefs(cfg *config.Config, model string) ([]schema.ImageModelRef, *internal.ToolError) {
	set := Evaluate(cfg, t.env.Credentials).Set
	ref, err := t.resolveModel(set, cfg, model)
	if err != nil {
		return nil, err
	}
	return set.Candidates(ref), nil
}

// selectModel resolves the requested model against the user's set (§10.4). A model
// outside the set is refused rather than silently substituted: the user allowed a
// list, and a substitution spends against a provider they did not pick.
func (t *Tool) selectModel(cfg *config.Config, model string) (schema.ImageModelRef, *internal.ToolError) {
	return t.resolveModel(Evaluate(cfg, t.env.Credentials).Set, cfg, model)
}

// resolveModel is selectModel over an already evaluated set, so a caller that also
// needs the set (the attempt list) evaluates the gate once.
func (t *Tool) resolveModel(set ModelSet, cfg *config.Config, model string) (schema.ImageModelRef, *internal.ToolError) {
	if set.Empty() {
		return schema.ImageModelRef{}, unavailable(ImageGenAvailability(cfg, t.env.Credentials))
	}
	ref, found, err := set.Find(model)
	if err != nil {
		return schema.ImageModelRef{}, modelNotAllowed(err.Error(), set.Names())
	}
	if !found {
		if strings.TrimSpace(model) == "" {
			return schema.ImageModelRef{}, unavailable(ImageGenAvailability(cfg, t.env.Credentials))
		}
		return schema.ImageModelRef{}, modelNotAllowed(
			fmt.Sprintf("model %q is not in the image model set", model), set.Names())
	}
	return ref, nil
}

// ImageGenAvailability is ImageGenAvailable's reason string, so a closed gate reads
// the same wherever it is reported.
func ImageGenAvailability(cfg *config.Config, creds Credentials) string {
	_, reason := ImageGenAvailable(cfg, creds)
	return reason
}

// layout builds the path-resolution context for this call.
func (t *Tool) layout(cfg *config.Config, p params) layout {
	sessionID := t.env.sessionID()
	return layout{
		projectDir:  t.env.projectDir(),
		sessionID:   sessionID,
		cfg:         cfg.Tools.ImageGeneration,
		bashJail:    t.env.bashJail(),
		requested:   p.Path,
		count:       p.Count(),
		sessionRoot: imageSessionRoot(sessionID),
	}
}

// run walks the attempt list and then writes the files (§9 steps 6–10): the
// requested model first, then the set's remaining models while the refusal it
// got cost nothing. A provider that refused the call before any billable work —
// a spent key, a refused credential, a throttle — is not the end of the
// request; the next allowed model is asked, and the substitution is named in
// the result rather than applied silently (§10.1, §7.7).
//
// A failure that is not a refusal-before-billing ends the walk where it
// happened: the prompt or the request is the problem, or the host may already
// have served the call and another model would bill the same image twice.
func (t *Tool) run(ctx context.Context, cfg *config.Config, p params, refs []schema.ImageModelRef) (agentic.ToolResult, error) {
	sid, activeRefs, skipped := t.sessionCandidates(refs)
	walked := attempts{}
	for _, ref := range activeRefs {
		c, prepErr := t.prepareRef(cfg, p, ref)
		if prepErr != nil {
			if walked.empty() {
				return failed(prepErr) // the requested model's own request error
			}
			walked.add(ref, prepErr)
			continue
		}
		response, attemptErr := t.attempt(ctx, cfg, c)
		if attemptErr == nil {
			c.skippedProviders = skipped
			return t.finish(c, response, walked.refused)
		}
		if !schema.ImageErrorKind(attemptErr.Type).FallbackEligible() {
			return failed(attemptErr)
		}
		t.markQuotaExhausted(sid, ref.Provider, attemptErr)
		walked.add(ref, attemptErr)
	}
	return failed(withSkippedProviders(walked.exhausted(), skipped))
}

// attempt performs the paid call for one prepared model (§9 steps 6–7): the
// endpoint, the codec dispatch and the response post-conditions. No file is
// written here, so a refusal leaves nothing behind to clean up.
func (t *Tool) attempt(ctx context.Context, cfg *config.Config, c call) (*schema.ImageResponse, *internal.ToolError) {
	endpoint, err := EndpointFor(cfg, c.ref, t.env.Credentials)
	if err != nil {
		return nil, &internal.ToolError{Tool: ToolImageGen, Type: "unavailable", Detail: err.Error(),
			HintText: "check that the provider is configured and has a credential"}
	}
	stop := reportProgress(ctx, c.ref)
	response, genErr := generate(ctx, endpoint, c.ref, c.request)
	stop()
	if genErr != nil {
		return nil, genErr
	}
	if err := checkResponse(c.request, response); err != nil {
		return nil, err
	}
	return response, nil
}

// generate dispatches to the protocol codec. The lookup is by API rather than by
// provider id, so a second host serving the same protocol needs no code here.
//
// A missing codec is a build or configuration fault, not a bad argument: the codecs
// register themselves in their package init, so a binary that never imports one (or
// a ref whose provider declares no image protocol) must say so plainly instead of
// blaming the caller's options.
func generate(ctx context.Context, endpoint images.ImageEndpoint, ref schema.ImageModelRef,
	request schema.ImageRequest) (*schema.ImageResponse, *internal.ToolError) {
	codec, ok := images.GetImageProvider(ref.API)
	if !ok {
		return nil, noCodecError(ref)
	}
	response, err := codec.Generate(ctx, endpoint, request)
	if err != nil {
		// Every codec error is an *ImageError; a stray error still has to become a
		// typed one, because the tool renders its kind and advice.
		if imgErr, ok := schema.AsImageError(err); ok {
			return nil, imageToolError(imgErr)
		}
		return nil, imageToolError(schema.NewImageError(schema.ImageErrorServer, ref.Provider, err))
	}
	return response, nil
}

// noCodecError explains a ref whose protocol has no registered codec.
func noCodecError(ref schema.ImageModelRef) *internal.ToolError {
	detail := fmt.Sprintf("provider %q has no image protocol: %s", ref.Provider, noProtocolDetail(ref.API))
	if ref.API != "" {
		detail = fmt.Sprintf("no codec is registered for image API %q", ref.API)
	}
	return &internal.ToolError{Tool: ToolImageGen, Type: "unavailable", Detail: detail,
		HintText: "add the provider's api to tools.image_generation.models, or pick a provider that serves one of: " +
			strings.Join(imageProtocolNames(), ", ")}
}

// noProtocolDetail renders the empty-API case.
func noProtocolDetail(api schema.Api) string {
	if api != "" {
		return string(api)
	}
	return "none of its declared APIs produce images"
}

// imageProtocolNames lists the protocols this build can serve, in a stable order.
func imageProtocolNames() []string {
	apis := images.ImageAPIs()
	names := make([]string, len(apis))
	for i, api := range apis {
		names[i] = string(api)
	}
	return names
}

// checkResponse enforces the post-conditions the host is not trusted to keep
// (§9 step 8): enough images, and bytes this side can actually save.
func checkResponse(request schema.ImageRequest, response *schema.ImageResponse) *internal.ToolError {
	if response == nil || len(response.Images) == 0 {
		return &internal.ToolError{Tool: ToolImageGen, Type: "no_image",
			Detail: fmt.Sprintf("the provider returned no image for this prompt (%s)",
				noImageDetail(response)),
			HintText: "Retry with a reworded or plainer prompt, or select a different image model."}
	}
	if short := request.Count() - len(response.Images); short > 0 {
		return &internal.ToolError{Tool: ToolImageGen, Type: "no_image",
			Detail: fmt.Sprintf("the provider returned %d of %d requested images",
				len(response.Images), request.Count()),
			HintText: "Ask for fewer images, or call again for the missing ones."}
	}
	for i, asset := range response.Images {
		if len(asset.Data) == 0 {
			return &internal.ToolError{Tool: ToolImageGen, Type: "server",
				Detail:   fmt.Sprintf("image %d came back empty", i+1),
				HintText: "Call generate_image again if you want another attempt."}
		}
		if !savableFormat(asset.MimeType) {
			return &internal.ToolError{Tool: ToolImageGen, Type: "server",
				Detail: fmt.Sprintf("image %d is %q, which is not a saveable format (png, jpeg, webp)",
					i+1, asset.MimeType),
				HintText: "Try a different image model."}
		}
	}
	return nil
}

// noImageDetail renders the host's own explanation when it gave one.
func noImageDetail(response *schema.ImageResponse) string {
	if response == nil || response.Text == "" {
		return "no text accompanied it"
	}
	return firstLine(response.Text)
}

// savableFormat reports whether the sniffed type has a file extension here.
func savableFormat(mime string) bool {
	return images.ValidFormat(images.MimeToFormat(mime))
}

// finish writes the files and renders the model-facing text (§9 steps 9–10).
func (t *Tool) finish(c call, response *schema.ImageResponse, refused []refusal) (agentic.ToolResult, error) {
	saved, err := saveImages(c.plan, response.Images, overwriteFor(c.jail.cfg))
	if err != nil {
		return failed(err)
	}
	report := render(c, saved, response, refused)
	return agentic.ToolResult{Output: report.text, Images: report.paths}, nil
}

// overwriteFor resolves the overwrite policy from config.
func overwriteFor(ig config.ImageGenConfig) overwritePolicy {
	return overwritePolicy{mode: ig.OverwriteOrDefault()}
}

// reportProgress publishes the in-flight status and keeps it fresh. The returned
// stop function must be called before the result is read.
func reportProgress(ctx context.Context, ref schema.ImageModelRef) func() {
	emit := agentic.ProgressFromContext(ctx)
	if emit == nil {
		return func() {}
	}
	status := fmt.Sprintf("Generating image with %s…", refNames(ref))
	emit(status)
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(progressInterval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				emit(status)
			}
		}
	}()
	return func() {
		close(done)
		wg.Wait()
	}
}

// failed turns an error into the ToolResult shape the agent loop expects.
func failed(err error) (agentic.ToolResult, error) {
	return agentic.ToolResult{Error: err}, err
}

// unavailable reports a closed gate with the config change that opens it (§6.4).
func unavailable(reason string) *internal.ToolError {
	return &internal.ToolError{Tool: ToolImageGen, Type: "unavailable", Detail: reason,
		HintText: "enable tools.image_generation and configure a provider that can serve images"}
}

// modelNotAllowed reports a model outside the set, listing what is allowed (§10.4).
func modelNotAllowed(detail string, allowed []string) *internal.ToolError {
	sorted := append([]string(nil), allowed...)
	sort.Strings(sorted)
	return &internal.ToolError{Tool: ToolImageGen, Type: "model_not_allowed",
		Detail:   detail,
		HintText: "Use one of: " + strings.Join(sorted, ", ")}
}

// imageToolError converts a protocol error into the tool's error shape, keeping the
// host's diagnosis and adding the next action in the tool's voice (§7.8).
func imageToolError(imgErr *schema.ImageError) *internal.ToolError {
	if imgErr == nil {
		return nil
	}
	detail := imgErr.Diagnostic()
	if detail == "" {
		// A pre-flight or bare refusal has no host text; the classified summary
		// (option, accepted domain, kind) is still a usable Detail.
		detail = imgErr.Error()
	}
	return &internal.ToolError{
		Tool:     ToolImageGen,
		Type:     string(imgErr.Kind),
		Detail:   detail,
		HintText: imgErr.Advice(ToolImageGen),
	}
}

// trimPrompt shortens a prompt for a status line without cutting mid-word.
func trimPrompt(prompt string) string {
	trimmed := strings.TrimSpace(prompt)
	if len(trimmed) <= 60 {
		return trimmed
	}
	cut := trimmed[:60]
	if space := strings.LastIndexByte(cut, ' '); space > 30 {
		return cut[:space] + "…"
	}
	return cut + "…"
}

// firstLine returns the first non-empty line of text, which is where hosts put the
// sentence that explains a refusal.
func firstLine(text string) string {
	for _, line := range strings.Split(text, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
