// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tools

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/pijalu/goa/docs"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/netutil"
	"github.com/pijalu/goa/internal/toolaccess"
	"github.com/pijalu/goa/internal/turndown"
)

// WebFetchConfig controls the webfetch tool behavior.
type WebFetchConfig struct {
	Enabled         bool                  `yaml:"enabled"`
	MaxLinesDefault int                   `yaml:"max_lines_default"`
	MaxLinesHard    int                   `yaml:"max_lines_hard"`
	MaxTotalBytes   int                   `yaml:"max_total_bytes"`
	TimeoutSeconds  int                   `yaml:"timeout_seconds"`
	UserAgent       string                `yaml:"user_agent"`
	MaxRedirects    int                   `yaml:"max_redirects"`
	AllowedSchemes  []string              `yaml:"allowed_schemes"`
	BlockedHosts    []string              `yaml:"blocked_hosts"`
	Cache           WebFetchCacheConfig   `yaml:"cache"`
	Summary         WebFetchSummaryConfig `yaml:"summary"`
}

// WebFetchCacheConfig controls the webfetch disk cache.
type WebFetchCacheConfig struct {
	Enabled              bool   `yaml:"enabled"`
	Dir                  string `yaml:"dir"`
	TTLHours             int    `yaml:"ttl_hours"`
	MaxEntries           int    `yaml:"max_entries"`
	MaxBytes             int64  `yaml:"max_bytes"`
	CleanupIntervalHours int    `yaml:"cleanup_interval_hours"`
}

// WebFetchSummaryConfig controls sub-agent summarization for webfetch.
type WebFetchSummaryConfig struct {
	Enabled       bool   `yaml:"enabled"`
	SubAgentRole  string `yaml:"sub_agent_role"`
	MaxInputLines int    `yaml:"max_input_lines"`
	DefaultPrompt string `yaml:"default_prompt"`
}

// Fetcher fetches a URL and returns the response.
type Fetcher interface {
	Fetch(ctx context.Context, url string) (*netutil.Response, error)
}

// WebFetchTool fetches URLs and converts HTML to Markdown.
type WebFetchTool struct {
	agentic.BaseTool
	WorktreeMgr *internal.WorktreeManager
	Fetcher     Fetcher
	Cache       *WebFetchCache
	Summarizer  *WebSummarizer
	Config      WebFetchConfig
	HasModel    bool
}

// Schema returns the tool schema. The summarize action is hidden unless enabled
// and a model is configured.
func (t *WebFetchTool) Schema() agentic.ToolSchema {
	actions := []string{"fetch"}
	if t.summaryEnabled() {
		actions = append(actions, "summarize")
	}

	return agentic.ToolSchema{
		Name:        "webfetch",
		Description: "Fetch a URL as Markdown.",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"url": map[string]any{
					"type":        "string",
					"description": "absolute URL; goa://NAME = Goa embedded doc",
				},
				"action": map[string]any{
					"type":    "string",
					"enum":    actions,
					"default": "fetch",
				},
				"start_line": map[string]any{
					"type":        "integer",
					"description": "first line (1-indexed, default: 1)",
				},
				"end_line": map[string]any{
					"type":        "integer",
					"description": "last line (1-indexed, default: end)",
				},
				"max_lines": map[string]any{
					"type":        "integer",
					"description": "max lines (default from config)",
				},
				"prompt": map[string]any{
					"type":        "string",
					"description": "steering prompt for summarize action",
				},
			},
			"required": []string{"url"},
		},
	}
}

func (t *WebFetchTool) summaryEnabled() bool {
	return t.Config.Summary.Enabled && t.HasModel
}

// webfetchParams holds parsed tool input.
type webfetchParams struct {
	URL       string `json:"url"`
	Action    string `json:"action"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	MaxLines  int    `json:"max_lines"`
	Prompt    string `json:"prompt"`
}

// Execute runs the webfetch tool. It delegates to ExecuteContext with a
// background context so callers that invoke the tool directly (outside the
// agent, which prefers ContextTool) still work.
func (t *WebFetchTool) Execute(input string) (string, error) {
	return t.ExecuteContext(context.Background(), input)
}

// ExecuteContext runs the webfetch tool bound to the caller's context. The
// agent prefers ContextTool and forwards its turn context, so a user Stop() /
// turn cancellation propagates into the HTTP fetch and summarizer calls
// instead of being masked by an internal context.Background().
func (t *WebFetchTool) ExecuteContext(ctx context.Context, input string) (string, error) {
	p, err := t.parseParams(input)
	if err != nil {
		return "", err
	}

	// goa:// URLs resolve against Goa's embedded documentation (like the read
	// tool) instead of the network: the system prompt steers the model to
	// goa:// docs without naming a tool, so webfetch must serve them too
	// instead of rejecting the scheme.
	if docName, ok := docs.ParseGoaURL(p.URL); ok {
		return t.goaDoc(p, docName)
	}

	if err := t.validateURL(p.URL); err != nil {
		return "", err
	}

	switch p.Action {
	case "", "fetch":
		return t.fetch(ctx, p)
	case "summarize":
		return t.summarize(ctx, p)
	default:
		return "", &internal.ToolError{
			Tool: "webfetch", Type: "unknown_action",
			Detail:   fmt.Sprintf("Unknown action: %s", p.Action),
			HintText: "Use one of: fetch, summarize",
		}
	}
}

func (t *WebFetchTool) parseParams(input string) (webfetchParams, error) {
	var p webfetchParams
	if err := json.Unmarshal([]byte(input), &p); err != nil {
		return p, &internal.ToolError{
			Tool: "webfetch", Type: "invalid_input",
			Detail:   fmt.Sprintf("Cannot parse parameters: %v", err),
			HintText: "Ensure your input is valid JSON with the required fields.",
		}
	}
	if p.URL == "" {
		return p, &internal.ToolError{
			Tool: "webfetch", Type: "missing_url",
			Detail:   "No URL provided",
			HintText: "Provide a URL in the 'url' field.",
		}
	}
	if p.StartLine < 1 {
		p.StartLine = 1
	}
	// max_lines is model input: a negative or absent value must never reach the
	// renderer, where selected[:p.MaxLines] would panic on a negative bound.
	if p.MaxLines < 1 {
		p.MaxLines = t.Config.MaxLinesDefault
	}
	if p.MaxLines < 1 {
		p.MaxLines = defaultWebFetchMaxLines
	}
	// A zero hard limit means "unconfigured", not "cap everything to zero".
	if hard := t.Config.MaxLinesHard; hard > 0 && p.MaxLines > hard {
		p.MaxLines = hard
	}
	return p, nil
}

func (t *WebFetchTool) validateURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return &internal.ToolError{
			Tool: "webfetch", Type: "invalid_url",
			Detail:   fmt.Sprintf("Invalid URL: %q", raw),
			HintText: "Provide an absolute URL with a scheme, e.g., https://example.com.",
		}
	}

	allowed := t.Config.AllowedSchemes
	if len(allowed) == 0 {
		allowed = []string{"https", "http"}
	}
	found := false
	for _, s := range allowed {
		if strings.EqualFold(u.Scheme, s) {
			found = true
			break
		}
	}
	if !found {
		return &internal.ToolError{
			Tool: "webfetch", Type: "scheme_not_allowed",
			Detail:   fmt.Sprintf("URL scheme %q is not allowed", u.Scheme),
			HintText: fmt.Sprintf("Allowed schemes: %s", strings.Join(allowed, ", ")),
		}
	}

	host := strings.ToLower(u.Hostname())
	for _, blocked := range t.Config.BlockedHosts {
		if strings.Contains(host, strings.ToLower(blocked)) {
			return &internal.ToolError{
				Tool: "webfetch", Type: "blocked_host",
				Detail:   fmt.Sprintf("Host %q is blocked", u.Host),
				HintText: "Choose a different URL.",
			}
		}
	}
	return nil
}

func (t *WebFetchTool) fetch(ctx context.Context, p webfetchParams) (string, error) {
	// Derive the fetch deadline from the caller's context so the agent's turn
	// cancellation (Stop) interrupts an in-flight request; the previous
	// context.Background() defeated cancellation entirely.
	ctx, cancel := context.WithTimeout(ctx, t.timeout())
	defer cancel()

	if entry, ok, err := t.Cache.Get(ctx, p.URL); err == nil && ok {
		return t.renderEntry(p.URL, entry.Markdown, p, entry.Meta), nil
	} else if err != nil {
		return "", t.cacheError(err)
	}

	resp, err := t.Fetcher.Fetch(ctx, p.URL)
	if err != nil {
		return "", t.fetchError(err)
	}

	if t.Config.MaxTotalBytes > 0 && int64(len(resp.Body)) > int64(t.Config.MaxTotalBytes) {
		return "", &internal.ToolError{
			Tool: "webfetch", Type: "response_too_large",
			Detail:   fmt.Sprintf("Response is %d bytes, exceeds limit of %d", len(resp.Body), t.Config.MaxTotalBytes),
			HintText: "Try a smaller page or increase tools.webfetch.max_total_bytes.",
		}
	}

	cleaned, err := turndown.ExtractMainContent(string(resp.Body))
	if err != nil {
		return "", &internal.ToolError{
			Tool: "webfetch", Type: "extract_error",
			Detail:   fmt.Sprintf("Failed to extract page content: %v", err),
			HintText: "Try again or report the URL.",
		}
	}

	converter := turndown.New()
	markdown, err := converter.Convert(cleaned)
	if err != nil {
		return "", &internal.ToolError{
			Tool: "webfetch", Type: "convert_error",
			Detail:   fmt.Sprintf("Failed to convert HTML to Markdown: %v", err),
			HintText: "Try again or report the URL.",
		}
	}

	meta := WebFetchMeta{
		ContentType: resp.ContentType,
		FetchedAt:   time.Now(),
	}
	if err := t.Cache.Put(ctx, p.URL, []byte(markdown), meta); err != nil {
		return "", t.cacheError(err)
	}

	return t.renderEntry(p.URL, []byte(markdown), p, meta), nil
}

// goaDoc serves an embedded documentation page for a goa:// URL. The docs
// ship with the binary as ready-made Markdown, so no network fetch, HTML
// conversion, or cache applies.
func (t *WebFetchTool) goaDoc(p webfetchParams, name string) (string, error) {
	switch p.Action {
	case "", "fetch":
	case "summarize":
		return "", &internal.ToolError{
			Tool: "webfetch", Type: "summarize_unsupported",
			Detail:   fmt.Sprintf("Summarize is not supported for embedded doc %q", p.URL),
			HintText: "Fetch returns the document directly — embedded docs are already Markdown.",
		}
	default:
		return "", &internal.ToolError{
			Tool: "webfetch", Type: "unknown_action",
			Detail:   fmt.Sprintf("Unknown action: %s", p.Action),
			HintText: "Use one of: fetch, summarize",
		}
	}

	content, err := docs.Get(name)
	if err != nil {
		return "", &internal.ToolError{
			Tool: "webfetch", Type: "doc_not_found",
			Detail:   fmt.Sprintf("documentation not found: %s", name),
			HintText: "Use a goa://DOCNAME URL from <goa_documentation> (for configuration help read goa://CONFIGURATION); the read tool also accepts goa:// URLs.",
		}
	}
	return renderGoaDocEntry(p.URL, content, p), nil
}

// renderGoaDocEntry renders an embedded doc like a fetch result, minus the
// cache TTL: embedded docs are versioned with the binary, never fetched.
func renderGoaDocEntry(rawURL, markdown string, p webfetchParams) string {
	view := viewBody(splitLines(markdown), p)

	var buf strings.Builder
	view.write(&buf, rawURL)
	if view.empty() {
		buf.WriteString(emptyDocumentNote("this embedded doc"))
		return buf.String()
	}

	fmt.Fprintf(&buf, "(end — %d lines shown, %d remaining; embedded)\n", len(view.selected), view.remaining())
	return buf.String()
}

func (t *WebFetchTool) summarize(ctx context.Context, p webfetchParams) (string, error) {
	if !t.summaryEnabled() {
		return "", &internal.ToolError{
			Tool: "webfetch", Type: "summarize_disabled",
			Detail:   "Summarization is not available",
			HintText: "Enable tools.webfetch.summary.enabled and configure a model.",
		}
	}

	entry, ok, err := t.Cache.Get(ctx, p.URL)
	if err != nil {
		return "", t.cacheError(err)
	}
	if !ok {
		return "", &internal.ToolError{
			Tool: "webfetch", Type: "not_cached",
			Detail:   fmt.Sprintf("URL is not cached: %s", p.URL),
			HintText: "Call webfetch with action=fetch first.",
		}
	}

	summary, err := t.Summarizer.Summarize(ctx, p.URL, string(entry.Markdown), p.Prompt)
	if err != nil {
		return "", &internal.ToolError{
			Tool: "webfetch", Type: "summarize_error",
			Detail:   fmt.Sprintf("Summarization failed: %v", err),
			HintText: "Check that the sub-agent is available and try again.",
		}
	}

	return fmt.Sprintf("webfetch summarize %s\n%s\n(end summary — source: %d lines)", p.URL, summary, len(splitLines(string(entry.Markdown)))), nil
}

// timeout returns the fetch deadline derived from WebFetchConfig.TimeoutSeconds.
// Falls back to 30s when unset so a hung peer can never stall the agent turn.
func (t *WebFetchTool) timeout() time.Duration {
	if t.Config.TimeoutSeconds > 0 {
		return time.Duration(t.Config.TimeoutSeconds) * time.Second
	}
	return 30 * time.Second
}

// defaultWebFetchMaxLines is the fallback cap when neither the request nor the
// config supplied one, so a zero-valued config can never disable the cap.
const defaultWebFetchMaxLines = 250

// bodyView is a clamped, capped window over a document body. It is the single
// place that turns a body plus a request into slice bounds, so an empty
// document (total == 0) can never reach a caller as a negative index (B59).
type bodyView struct {
	start, end int
	total      int
	selected   []string
	// blank is true when the whole body carries no visible text. A converted
	// page can yield "" or a run of blank lines; both mean "nothing readable",
	// and reporting that is more honest than a 0-line window.
	blank bool
}

// viewBody clamps the requested range and caps it to max_lines. The clamp
// guarantees start >= 1, which is what keeps lines[start-1:end] in bounds for
// an empty body.
func viewBody(lines []string, p webfetchParams) bodyView {
	total := len(lines)
	start, end := clampLineRange(p.StartLine, p.EndLine, total, p.MaxLines)
	selected := lines[start-1 : end]
	if p.MaxLines > 0 && len(selected) > p.MaxLines {
		selected = selected[:p.MaxLines]
		end = start + p.MaxLines - 1
	}
	return bodyView{start: start, end: end, total: total, selected: selected, blank: !hasVisibleText(lines)}
}

// hasVisibleText reports whether any line carries non-whitespace content.
func hasVisibleText(lines []string) bool {
	for _, line := range lines {
		if strings.TrimSpace(line) != "" {
			return true
		}
	}
	return false
}

// write emits the header line followed by the selected lines.
func (v bodyView) write(buf *strings.Builder, url string) {
	fmt.Fprintf(buf, "webfetch %s:%d:%d\n", url, v.start, v.end)
	for _, line := range v.selected {
		buf.WriteString(line)
		buf.WriteByte('\n')
	}
}

// empty reports a document that produced no readable text at all.
func (v bodyView) empty() bool { return v.blank }

// remaining reports the lines past the emitted range.
func (v bodyView) remaining() int {
	if remaining := v.total - v.end; remaining > 0 {
		return remaining
	}
	return 0
}

// emptyDocumentNote reports an empty body explicitly instead of an empty line
// count that reads like a silent truncation.
func emptyDocumentNote(source string) string {
	return fmt.Sprintf("(end — empty document: %s produced no readable text)\n", source)
}

func (t *WebFetchTool) renderEntry(url string, markdown []byte, p webfetchParams, meta WebFetchMeta) string {
	view := viewBody(splitLines(string(markdown)), p)

	var buf strings.Builder
	view.write(&buf, url)
	if view.empty() {
		buf.WriteString(emptyDocumentNote("the page"))
		return buf.String()
	}

	ttlRemaining := time.Until(meta.FetchedAt.Add(t.effectiveTTL(meta)))
	if ttlRemaining < 0 {
		ttlRemaining = 0
	}
	fmt.Fprintf(&buf, "(end — %d lines shown, %d remaining; ttl: %s)\n", len(view.selected), view.remaining(), ttlRemaining.Round(time.Minute))
	return buf.String()
}

// effectiveTTL reports the cache TTL that applies to meta. A tool without a
// cache still renders (the TTL line is informational), so a nil cache is
// defaulted rather than dereferenced.
func (t *WebFetchTool) effectiveTTL(meta WebFetchMeta) time.Duration {
	if t.Cache == nil {
		return 24 * time.Hour
	}
	return t.Cache.EffectiveTTL(meta)
}

func (t *WebFetchTool) fetchError(err error) *internal.ToolError {
	return &internal.ToolError{
		Tool: "webfetch", Type: "fetch_error",
		Detail:   fmt.Sprintf("Failed to fetch URL: %v", err),
		HintText: "Check the URL, network connectivity, and proxy settings.",
	}
}

func (t *WebFetchTool) cacheError(err error) *internal.ToolError {
	return &internal.ToolError{
		Tool: "webfetch", Type: "cache_error",
		Detail:   fmt.Sprintf("Cache operation failed: %v", err),
		HintText: "Check disk space and permissions for .goa/cache/webfetch.",
	}
}

// ShortDoc returns the short description.
//
//go:embed webfetch.short.md webfetch.long.md
var webfetchDocs embed.FS

func (t *WebFetchTool) ShortDoc() string { return readDoc(webfetchDocs, "webfetch.short.md") }
func (t *WebFetchTool) LongDoc() string  { return readDoc(webfetchDocs, "webfetch.long.md") }
func (t *WebFetchTool) Examples() []string {
	return []string{
		`{"url": "https://example.com"}`,
		`{"url": "https://example.com", "start_line": 1, "end_line": 50}`,
		`{"url": "https://example.com", "action": "summarize"}`,
		`{"url": "goa://ORCHESTRATOR"}`,
	}
}

// Access returns no filesystem access for webfetch.
func (t *WebFetchTool) Access(input string) ToolAccess {
	return ToolAccess{}
}

// Compile-time interface checks.
var (
	_ agentic.ContextTool = (*WebFetchTool)(nil)
	_ toolaccess.Accessor = (*WebFetchTool)(nil)
)

// defaultCacheDir returns the default cache directory under the project.
func defaultCacheDir(projectDir string) string {
	return filepath.Join(projectDir, ".goa", "cache", "webfetch")
}
