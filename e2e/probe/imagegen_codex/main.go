// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

// imagegen_codex probes whether the ChatGPT/Codex OAuth account (the tokens
// stored in ~/.goa/auth.json for provider "openai") can serve the hosted
// `image_generation` tool on {base}/codex/responses.
//
// It answers the question specs/image-generation-plan.md §7.5/F14 leave open:
// is a Codex subscription a viable image-generation route without an
// api.openai.com key? It also pins the wire contract the codec must parse:
// where the base64 payload lands in the SSE stream and how it is encoded.
// The token is never printed; only the protocol outcome is.
//
// Usage:
//
//	go run ./e2e/probe/imagegen_codex            # gpt-5.6-luna, one image
//	go run ./e2e/probe/imagegen_codex -model X   # different codex model
//	go run ./e2e/probe/imagegen_codex -prompt "a red cube"
//	go run ./e2e/probe/imagegen_codex -out /tmp/x.png
//
// Exit: 0 an image was captured and decoded, 1 protocol refused / no image,
// 2 no credential.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pijalu/goa/internal/agentic/provider/oauth"
	"github.com/pijalu/goa/internal/auth"
)

const codexResponsesURL = "https://chatgpt.com/backend-api/codex/responses"

// minImageB64 is the smallest base64 string we accept as an image payload;
// short ones are prompts or ids, not pixels.
const minImageB64 = 512

// options is the probe's own CLI surface, parsed once so the flow below reads
// as steps rather than as flag plumbing.
type options struct {
	model    string
	prompt   string
	authPath string
	out      string
	rawPath  string
	verbose  bool
}

// parseFlags reads the CLI, defaulting the auth path to the real home.
func parseFlags() options {
	var opts options
	flag.StringVar(&opts.model, "model", "gpt-5.6-luna", "codex model to call")
	flag.StringVar(&opts.prompt, "prompt", "a flat red square on a white background, no text", "image prompt")
	flag.StringVar(&opts.authPath, "auth", "", "auth.json path (default $HOME/.goa/auth.json)")
	flag.StringVar(&opts.out, "out", "/tmp/codex-image.png", "where to write the captured image")
	flag.StringVar(&opts.rawPath, "raw", "", "write the raw SSE body here (contains image base64)")
	flag.BoolVar(&opts.verbose, "v", false, "print every SSE event line")
	flag.Parse()
	if opts.authPath == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			fail(2, "cannot resolve home dir: %v", err)
		}
		opts.authPath = filepath.Join(home, ".goa", "auth.json")
	}
	return opts
}

func main() {
	opts := parseFlags()
	store, tokens := mustTokens(opts.authPath)
	body := fetchBody(store, tokens, opts)
	emit(opts, body)
}

// mustTokens opens the auth store and refuses a store without a Codex login:
// the whole point of the probe is the OAuth account, not an API key.
func mustTokens(authPath string) (*auth.Store, *oauth.Tokens) {
	store, err := auth.NewStore(authPath)
	if err != nil {
		fail(2, "open auth store %s: %v", authPath, err)
	}
	tokens, ok := store.GetOAuth("openai")
	if !ok || tokens == nil || tokens.AccessToken == "" {
		fail(2, "no OAuth tokens for provider \"openai\" in %s (log in with the codex flow first)", authPath)
	}
	fmt.Printf("credential: provider=openai account=%q token_len=%d expires=%s\n",
		maskName(tokens.AccountName), len(tokens.AccessToken), describeExpiry(tokens.ExpiresAt))
	return store, tokens
}

// fetchBody performs the call, refreshing the token once on 401 — the same
// recovery a chat turn makes — and returns the SSE body.
func fetchBody(store *auth.Store, tokens *oauth.Tokens, opts options) []byte {
	status, body, err := callCodex(tokens, opts.model, opts.prompt)
	if err == nil && status == http.StatusUnauthorized {
		fmt.Println("token rejected (401) — refreshing once")
		refreshed, rerr := refresh(store, tokens)
		if rerr != nil {
			fail(2, "refresh failed: %v", rerr)
		}
		status, body, err = callCodex(refreshed, opts.model, opts.prompt)
	}
	if err != nil {
		fail(1, "request failed: %v", err)
	}
	fmt.Printf("HTTP %d, %d bytes\n", status, len(body))
	if status != http.StatusOK {
		fmt.Printf("body: %s\n", clip(body, 700))
		fail(1, "backend refused the hosted image tool")
	}
	return body
}

// emit writes the raw stream when asked, reports what the stream carried and
// saves the first decodable image — the probe's actual answer.
func emit(opts options, body []byte) {
	if opts.rawPath != "" {
		if err := os.WriteFile(opts.rawPath, body, 0o600); err != nil {
			fail(1, "write raw stream %s: %v", opts.rawPath, err)
		}
		fmt.Printf("raw stream: %s\n", opts.rawPath)
	}
	rep := parseStream(os.Stdout, body, opts.verbose)
	rep.describe(os.Stdout)
	if rep.protocolErr != "" {
		fail(1, "backend streamed an error: %s", rep.protocolErr)
	}
	best, ok := rep.best()
	if !ok {
		fail(1, "no base64 image payload with a known magic in the stream")
	}
	kind, err := writeImage(opts.out, best)
	if err != nil {
		fail(1, "write %s: %v", opts.out, err)
	}
	written, _ := os.Stat(opts.out)
	fmt.Printf("\nimage: %s (%s, %d bytes) from %s\n", opts.out, kind, written.Size(), best.Path)
	fmt.Println("RESULT: the Codex backend produced a decodable image — hosted image_generation works")
}

// callCodex performs one streaming responses call carrying the hosted
// image_generation tool, with the identity headers the Codex transport uses
// (see internal/agentic/provider/hooks/auth.go applyCodexHeaders).
func callCodex(tokens *oauth.Tokens, model, prompt string) (int, []byte, error) {
	payload := map[string]any{
		"model":  model,
		"stream": true,
		"store":  false,
		"input": []map[string]any{{
			"role":    "user",
			"content": []map[string]any{{"type": "input_text", "text": prompt}},
		}},
		"tools": []map[string]any{{"type": "image_generation"}},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequest(http.MethodPost, codexResponsesURL, bytes.NewReader(raw))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("accept", "text/event-stream")
	req.Header.Set("originator", "goa")
	req.Header.Set("OpenAI-Beta", "responses=experimental")
	req.Header.Set("Authorization", "Bearer "+tokens.AccessToken)
	if tokens.AccountID != "" {
		req.Header.Set("chatgpt-account-id", tokens.AccountID)
	}

	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	return resp.StatusCode, body, err
}

// imagePayload is one base64 blob found in the stream, with the JSON path it
// was found at — that path is the contract the codec has to implement.
type imagePayload struct {
	Path string
	B64  string
	Kind string // "png", "jpeg", "webp", "gif" or "" when the magic is unknown
	Data []byte
}

// streamReport is everything the probe learned from one SSE body.
type streamReport struct {
	events       []string
	images       []imagePayload
	protocolErr  string
	completed    string // shape of response.completed, for the codec
	outputFormat string
	revised      string
}

func (r *streamReport) describe(out io.Writer) {
	if len(r.events) == 0 {
		fmt.Fprintln(out, "  (no SSE events parsed)")
	}
	if r.revised != "" {
		fmt.Fprintf(out, "  revised_prompt: %s\n", r.revised)
	}
	if r.outputFormat != "" {
		fmt.Fprintf(out, "  output_format: %s\n", r.outputFormat)
	}
	if r.completed != "" {
		fmt.Fprintf(out, "  response.completed: %s\n", r.completed)
	}
	paths := map[string]int{}
	for _, p := range r.images {
		paths[p.Path+" ("+kindOr(p.Kind)+")"]++
	}
	if len(paths) == 0 {
		fmt.Fprintln(out, "  base64 candidates: none")
		return
	}
	fmt.Fprintln(out, "  base64 candidates:")
	for p, n := range paths {
		fmt.Fprintf(out, "    %s ×%d\n", p, n)
	}
}

func (r *streamReport) best() (imagePayload, bool) {
	var best imagePayload
	found := false
	for _, p := range r.images {
		if p.Kind == "" {
			continue
		}
		if !found || len(p.Data) > len(best.Data) {
			best, found = p, true
		}
	}
	return best, found
}

// parseStream walks the SSE body, collecting base64 candidates and the shape
// of the terminal response object. It never prints pixel data.
func parseStream(out io.Writer, body []byte, verbose bool) *streamReport {
	rep := &streamReport{}
	sc := bufio.NewScanner(bytes.NewReader(body))
	sc.Buffer(make([]byte, 0, 1<<20), 4<<20)
	for sc.Scan() {
		data, ok := ssePayload(sc.Text())
		if !ok {
			continue
		}
		var ev map[string]any
		if json.Unmarshal([]byte(data), &ev) != nil {
			continue
		}
		rep.handleEvent(out, ev, verbose)
	}
	return rep
}

// ssePayload extracts the JSON of one `data:` line, rejecting the frames that
// carry no event ([DONE], keep-alives, non-data lines).
func ssePayload(line string) (string, bool) {
	if !strings.HasPrefix(line, "data:") {
		return "", false
	}
	data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
	if data == "" || data == "[DONE]" {
		return "", false
	}
	return data, true
}

// handleEvent records one decoded event and prints the ones that carry the
// answer (the image item, the failure, anything image_generation-shaped).
func (r *streamReport) handleEvent(out io.Writer, ev map[string]any, verbose bool) {
	typ, _ := ev["type"].(string)
	r.events = append(r.events, typ)
	if verbose {
		fmt.Fprintf(out, "  event %-46s %s\n", typ, shapeOf(ev))
	}
	switch {
	case typ == "error" || strings.HasSuffix(typ, ".failed"):
		r.protocolErr = clip([]byte(fmt.Sprint(ev["error"])), 400)
	case typ == "response.output_item.done":
		r.noteImageItem(out, ev)
		collectStrings(ev, "ev", r)
	case typ == "response.completed":
		if resp, ok := ev["response"].(map[string]any); ok {
			r.completed = shapeOf(resp)
			collectStrings(resp, "response", r)
		}
	default:
		if !verbose && strings.Contains(typ, "image_generation") {
			fmt.Fprintf(out, "  event %-46s %s\n", typ, shapeOf(ev))
		}
		collectStrings(ev, "ev", r)
	}
}

// noteImageItem prints the key set of a finished hosted-tool item, which is how
// the probe pins *where* the payload lands without printing the payload.
func (*streamReport) noteImageItem(out io.Writer, ev map[string]any) {
	item, ok := ev["item"].(map[string]any)
	if !ok {
		return
	}
	if itemType, _ := item["type"].(string); itemType == "image_generation_call" {
		fmt.Fprintf(out, "  image item keys: %s\n", joinKeys(item))
	}
}

// collectStrings records every long base64-looking string under a known key and
// notes the reported output format / revised prompt.
func collectStrings(v any, path string, rep *streamReport) {
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			collectStrings(child, path+"."+k, rep)
		}
	case []any:
		for i, child := range t {
			collectStrings(child, fmt.Sprintf("%s[%d]", path, i), rep)
		}
	case string:
		switch {
		case len(t) > minImageB64 && !strings.ContainsAny(t, " \n") && looksBase64(t):
			data, ok := decodeB64(t)
			if !ok {
				return
			}
			rep.images = append(rep.images, imagePayload{Path: path, B64: t, Kind: magicOf(data), Data: data})
		case strings.HasSuffix(path, ".revised_prompt"):
			rep.revised = clip([]byte(t), 200)
		case strings.HasSuffix(path, ".output_format"):
			rep.outputFormat = t
		}
	}
}

func looksBase64(s string) bool {
	for _, c := range s {
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case c == '+', c == '/', c == '=', c == '-', c == '_':
		default:
			return false
		}
	}
	return true
}

func decodeB64(s string) ([]byte, bool) {
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if b, err := enc.DecodeString(s); err == nil {
			return b, true
		}
	}
	return nil, false
}

// magicOf identifies the container from its leading bytes, so the probe proves
// the payload is an image and not, say, a JSON blob that happened to be base64.
func magicOf(b []byte) string {
	switch {
	case len(b) > 8 && bytes.HasPrefix(b, []byte{0x89, 'P', 'N', 'G'}):
		return "png"
	case len(b) > 3 && bytes.HasPrefix(b, []byte{0xFF, 0xD8, 0xFF}):
		return "jpeg"
	case len(b) > 12 && bytes.HasPrefix(b, []byte("RIFF")) && bytes.Equal(b[8:12], []byte("WEBP")):
		return "webp"
	case len(b) > 6 && bytes.HasPrefix(b, []byte("GIF8")):
		return "gif"
	}
	return ""
}

func kindOr(k string) string {
	if k == "" {
		return "unknown magic"
	}
	return k
}

func writeImage(path string, p imagePayload) (string, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, p.Data, 0o600); err != nil {
		return "", err
	}
	return p.Kind, nil
}

// shapeOf renders a compact structural description: the key set of an object
// or the element shapes of a slice, so the codec contract is visible in one
// line without dumping payloads.
func shapeOf(v any) string {
	switch t := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sortStrings(keys)
		return "{" + strings.Join(keys, ",") + "}"
	case []any:
		return fmt.Sprintf("[%d]%s", len(t), shapeOf(firstOrNil(t)))
	case nil:
		return "<nil>"
	case string:
		return fmt.Sprintf("string(%d)", len(t))
	default:
		return fmt.Sprintf("%T", v)
	}
}

// joinKeys renders an object's key set, hiding any payload value.
func joinKeys(m map[string]any) string {
	keys := make([]string, 0, len(m))
	for k, v := range m {
		if s, ok := v.(string); ok && len(s) > 64 {
			keys = append(keys, fmt.Sprintf("%s:string(%d)", k, len(s)))
			continue
		}
		if s, ok := v.(string); ok {
			keys = append(keys, fmt.Sprintf("%s=%q", k, s))
			continue
		}
		keys = append(keys, k)
	}
	sortStrings(keys)
	return strings.Join(keys, " ")
}

func firstOrNil(s []any) any {
	if len(s) == 0 {
		return nil
	}
	return s[0]
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// refresh rotates the access token and persists it, exactly as the runtime
// does when a chat turn finds an expired token.
func refresh(store *auth.Store, tokens *oauth.Tokens) (*oauth.Tokens, error) {
	if tokens.RefreshToken == "" {
		return nil, fmt.Errorf("no refresh token stored")
	}
	next, err := (&oauth.OpenAICodexOAuth{}).Refresh(context.Background(), tokens.RefreshToken)
	if err != nil {
		return nil, err
	}
	if next.AccountID == "" {
		next.AccountID = tokens.AccountID
	}
	if err := store.SetOAuth("openai", next); err != nil {
		return nil, err
	}
	return next, nil
}

func describeExpiry(t time.Time) string {
	if t.IsZero() {
		return "unknown"
	}
	d := time.Until(t).Round(time.Minute)
	if d < 0 {
		return fmt.Sprintf("expired %s ago", -d)
	}
	return fmt.Sprintf("in %s", d)
}

func maskName(s string) string {
	if s == "" {
		return "(unset)"
	}
	if len(s) <= 6 {
		return "***"
	}
	return s[:3] + "***"
}

func clip(b []byte, n int) string {
	s := strings.TrimSpace(string(b))
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func fail(code int, format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(code)
}
