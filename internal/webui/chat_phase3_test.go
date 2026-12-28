// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/pijalu/goa/tui"
)

func TestChatMaxUploadBytesMatchesWebUI(t *testing.T) {
	if chat.MaxUploadBytes != MaxUploadBytes {
		t.Fatalf("chat.MaxUploadBytes = %d, webui.MaxUploadBytes = %d; must stay identical", chat.MaxUploadBytes, MaxUploadBytes)
	}
	if MaxUploadBytes != 16<<20 {
		t.Fatalf("MaxUploadBytes = %d, want 16 MiB (%d)", MaxUploadBytes, 16<<20)
	}
}

func assertAllChatContrastPairs(t *testing.T, label string, vars map[string]string) {
	t.Helper()
	hexRe := regexp.MustCompile(`^#[0-9a-f]{6}$`)
	for k, v := range vars {
		if !strings.HasPrefix(k, "--gchat-") {
			t.Errorf("%s: non --gchat- key emitted: %q", label, k)
		}
		if !hexRe.MatchString(v) {
			t.Errorf("%s: value for %s = %q, want 6-digit lowercase hex", label, k, v)
		}
	}
	for k := range chatBaseDarkVars {
		if _, ok := vars[k]; !ok {
			t.Errorf("%s: missing base variable %s", label, k)
		}
	}
	for _, cp := range chatContrastPairs {
		fg, fok := vars[cp.fg]
		bg, bok := vars[cp.bg]
		if !fok || !bok {
			t.Errorf("%s: pair (%s, %s) missing", label, cp.fg, cp.bg)
			continue
		}
		ratio := contrastRatio(fg, bg)
		if ratio < cp.minRatio-1e-9 || math.IsNaN(ratio) {
			t.Errorf("%s: contrast(%s=%s, %s=%s) = %.4f, want >= %.2f", label, cp.fg, fg, cp.bg, bg, ratio, cp.minRatio)
		}
	}
}

func contrastFloorOverrides() map[string]string {
	return map[string]string{
		"--gchat-fg":           "#777777", // lifted against default dark bg
		"--gchat-fg-muted":     "not-hex", // invalid hex ignored -> base fallback
		"--gchat-selection-bg": "#0969da", // low-contrast pair on coherent dark surfaces
		"--gchat-selection-fg": "#1f2328",
		"--gchat-code-bg":      "#0A1B2C", // mixed-case normalized to lowercase
		"--gchat-code-fg":      "#FFEEdd", // already high contrast -> preserved
		"--gchat-custom-token": "#a1B",    // 3-digit custom token -> #aa11bb
		"--gchat-bad-hex":      "red",
		"--gchat-empty":        "",
		"background":           "#000000",
		"fg":                   "white",
		"data-theme":           "dark",
	}
}

func TestEnsureContrastFloor(t *testing.T) {
	assertContrastFloorSanitizesOverrides(t)
	assertSelectionPairLift(t)
	rng := rand.New(rand.NewSource(0xC0FFEE))
	assertEnsureContrastProperties(t, rng)
	assertRandomPalettesConverge(t, rng)
	assertThemePayloadsConverge(t)
}

func assertContrastFloorSanitizesOverrides(t *testing.T) {
	t.Helper()
	input := contrastFloorOverrides()
	before := cloneStringMap(input)
	out := EnsureContrastFloor(input)
	if !reflect.DeepEqual(input, before) {
		t.Fatalf("EnsureContrastFloor mutated input map: got %v, want %v", input, before)
	}
	for _, badKey := range []string{"background", "fg", "data-theme", "--gchat-bad-hex", "--gchat-empty"} {
		if _, ok := out[badKey]; ok {
			t.Errorf("EnsureContrastFloor kept invalid/non-theme key %q: %v", badKey, out[badKey])
		}
	}
	if out["--gchat-custom-token"] != "#aa11bb" {
		t.Errorf("3-digit custom --gchat- token not expanded/preserved: %v", out["--gchat-custom-token"])
	}
	if out["--gchat-code-bg"] != "#0a1b2c" || out["--gchat-code-fg"] != "#ffeedd" {
		t.Errorf("hex not normalized to lowercase 6-digit / valid fg altered: bg=%q fg=%q", out["--gchat-code-bg"], out["--gchat-code-fg"])
	}
	if out["--gchat-fg-muted"] != chatBaseDarkVars["--gchat-fg-muted"] {
		t.Errorf("invalid hex override should fall back to dark base: got %q", out["--gchat-fg-muted"])
	}
	assertAllChatContrastPairs(t, "dark base floor with overrides", out)
	assertAllChatContrastPairs(t, "light base floor", EnsureContrastFloor(chatBaseLightVars))
}

func assertSelectionPairLift(t *testing.T) {
	t.Helper()
	if got := contrastRatio("#0969da", "#1f2328"); got >= 4.5 {
		t.Fatalf("test premise broken: selection pair already meets 4.5 (ratio %.3f)", got)
	}
	lifted := EnsureContrastFloor(map[string]string{
		"--gchat-selection-bg": "#0969da",
		"--gchat-selection-fg": "#1f2328",
	})
	assertAllChatContrastPairs(t, "selection pair lift", lifted)
}

func assertEnsureContrastProperties(t *testing.T, rng *rand.Rand) {
	t.Helper()
	if got := contrastRatio(EnsureContrast("#777777", "#777777", 4.5), "#777777"); got < 4.5 {
		t.Fatalf("EnsureContrast(#777,#777,4.5) ratio = %.4f < 4.5", got)
	}
	if got := EnsureContrast("not-a-color", "#ffffff", 4.5); got != "" {
		t.Fatalf("EnsureContrast on invalid fg should return empty normalized hex, got %q", got)
	}
	if got := EnsureContrast("#123456", "#ffffff", 1.0); got != "#123456" {
		t.Fatalf("EnsureContrast with minRatio <= 1 should keep normalized fg, got %q", got)
	}
	// Single-pair contrast adjustment is guaranteed >= 4.5 for ANY background,
	// because max(contrast(black,bg), contrast(white,bg)) >= 4.58 everywhere.
	for _, bg := range []string{"#000000", "#ffffff", "#777777", "#123456", "#fedcba", "#00ff00"} {
		assertEnsureContrastLiftsAnyForeground(t, bg)
	}
	for trial := 0; trial < 400; trial++ {
		fg := fmt.Sprintf("#%06x", rng.Intn(1<<24))
		bg := fmt.Sprintf("#%06x", rng.Intn(1<<24))
		c := EnsureContrast(fg, bg, 4.5)
		if r := contrastRatio(c, bg); r < 4.5 || r >= 21.01 {
			t.Errorf("random EnsureContrast(%s, %s) = %s ratio %.4f", fg, bg, c, r)
		}
	}
}

func assertEnsureContrastLiftsAnyForeground(t *testing.T, bg string) {
	t.Helper()
	for _, fg := range []string{"#777777", "#808080", bg} {
		c := EnsureContrast(fg, bg, 4.5)
		if r := contrastRatio(c, bg); r < 4.5 {
			t.Errorf("EnsureContrast(%s, %s) = %s ratio %.4f < 4.5", fg, bg, c, r)
		}
	}
}

func assertRandomPalettesConverge(t *testing.T, rng *rand.Rand) {
	t.Helper()
	// Randomized foreground/accent tokens on coherent dark and light surface
	// palettes: every cross-surface pair converges above the WCAG floor.
	for bi, base := range []map[string]string{chatBaseDarkVars, chatBaseLightVars} {
		for trial := 0; trial < 40; trial++ {
			m := cloneStringMap(base)
			for _, cp := range chatContrastPairs {
				m[cp.fg] = fmt.Sprintf("#%06x", rng.Intn(1<<24))
			}
			m["--gchat-accent"] = fmt.Sprintf("#%06x", rng.Intn(1<<24))
			got := EnsureContrastFloor(m)
			assertAllChatContrastPairs(t, fmt.Sprintf("base %d random fg palette %d", bi, trial), got)
		}
	}
}

func assertThemePayloadsConverge(t *testing.T) {
	t.Helper()
	customTh := *tui.DarkTheme()
	customTh.Name = "custom-dark"
	customTh.Colors = make(map[string]tui.ColorToken, len(tui.DarkTheme().Colors))
	for k, v := range tui.DarkTheme().Colors {
		customTh.Colors[k] = v
	}
	customTh.Colors["selection_bg"] = tui.ColorToken{Hex: "#0969da"}
	customTh.Colors["selection_fg"] = tui.ColorToken{Hex: "#1f2328"}
	customTh.Colors["assistant_msg"] = tui.ColorToken{Hex: "#5a6570"}

	for _, tc := range []struct {
		name string
		th   *tui.Theme
		mode string
	}{
		{"nil theme", nil, "dark"},
		{"dark theme", tui.DarkTheme(), "dark"},
		{"light theme", tui.LightTheme(), "light"},
		{"custom dark theme low-contrast tokens", &customTh, "dark"},
	} {
		assertThemePayloadAndCSS(t, tc.name, tc.th, tc.mode)
	}
}

func assertThemePayloadAndCSS(t *testing.T, name string, th *tui.Theme, mode string) {
	t.Helper()
	p := ChatThemePayload(th)
	if p.Mode != mode {
		t.Errorf("ChatThemePayload(%s).Mode = %q, want %q", name, p.Mode, mode)
	}
	if p.ThemeName == "" {
		t.Errorf("ChatThemePayload(%s).ThemeName empty", name)
	}
	assertAllChatContrastPairs(t, name, p.Vars)
	vars := ChatThemeVars(th)
	if len(vars) != len(p.Vars) {
		t.Errorf("ChatThemeVars(%s) len = %d, want %d", name, len(vars), len(p.Vars))
	}
	assertThemeVarsSorted(t, name, vars)
	css := string(ChatThemeCSS(th))
	assertThemeCSSShape(t, name, css)
	cssForP := string(ChatThemeCSSForPayload(p))
	if !strings.HasPrefix(cssForP, ":root{") || cssForP != css {
		t.Errorf("ChatThemeCSSForPayload(ChatThemePayload(th)) differs from ChatThemeCSS(th)")
	}
}

func assertThemeVarsSorted(t *testing.T, name string, vars []CSSVar) {
	t.Helper()
	for i := 1; i < len(vars); i++ {
		if vars[i-1].Name >= vars[i].Name {
			t.Errorf("ChatThemeVars not sorted at %d: %q >= %q", i, vars[i-1].Name, vars[i].Name)
		}
	}
}

func assertThemeCSSShape(t *testing.T, name, css string) {
	t.Helper()
	if !strings.HasPrefix(css, ":root{") || !strings.HasSuffix(css, "}") || !strings.Contains(css, "--gchat-bg:") {
		t.Errorf("ChatThemeCSS(%s) malformed: %q", name, css[:min(80, len(css))])
	}
}

type sniffCase struct {
	name string
	head []byte
	want string
}

func sniffImageCorpus() []sniffCase {
	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0x01}, 32)...)
	jpg := append([]byte("\xff\xd8\xff\xe0"), bytes.Repeat([]byte{0x02}, 24)...)
	gif87 := append([]byte("GIF87a"), bytes.Repeat([]byte{0x03}, 24)...)
	gif89 := append([]byte("GIF89a"), bytes.Repeat([]byte{0x04}, 24)...)
	webp := append([]byte("RIFF\x24\x00\x00\x00WEBPVP8 "), []byte("payload-bytes")...)
	webpBare := append([]byte("12345678WEBP"), []byte("tail")...) // WEBP magic at offset 8 without RIFF

	return []sniffCase{
		{"png", png, ".png"},
		{"jpg", jpg, ".jpg"},
		{"gif87a", gif87, ".gif"},
		{"gif89a", gif89, ".gif"},
		{"riff-webp", webp, ".webp"},
		{"webp-offset8", webpBare, ".webp"},
		{"short-png-sig-4", []byte("\x89PNG"), ""},
		{"webp-without-4byte-magic", []byte("RIFFxxxx"), ""},
		{"svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script/></svg>`), ""},
		{"html", []byte("<!doctype html><script>alert(1)</script>"), ""},
		{"bmp", []byte("BMxxxxxxx"), ""},
		{"pdf", []byte("%PDF-1.7\n"), ""},
		{"nil", nil, ""},
		{"empty", []byte{}, ""},
	}
}

func sniffHeadByName(corpus []sniffCase, name string) []byte {
	for _, tc := range corpus {
		if tc.name == name {
			return tc.head
		}
	}
	return nil
}

func TestChatSniffMatchesInternalSniff(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(tmpHome, ".cache"))

	corpus := sniffImageCorpus()
	assertSniffMatchesInternal(t, corpus)

	store := NewChatImageStore()
	assertStoreRejectsNonImagesLeavingNoFiles(t, store, corpus)
	assertStoreAcceptsImagesWithSniffedExt(t, store, corpus)
	assertStoreRejectsOversize(t, store, corpus)
}

func assertSniffMatchesInternal(t *testing.T, corpus []sniffCase) {
	t.Helper()
	for _, tc := range corpus {
		gotChat := chat.SniffImageExt(tc.head)
		gotInternal := internal.SniffImageExt(tc.head)
		if gotChat != gotInternal || gotChat != tc.want {
			t.Errorf("SniffImageExt(%s): chat=%q internal=%q want=%q", tc.name, gotChat, gotInternal, tc.want)
		}
		if gotWeb := detectImageExt(tc.head); gotWeb != gotInternal {
			t.Errorf("webui detectImageExt(%s) = %q, internal = %q", tc.name, gotWeb, gotInternal)
		}
	}
}

func assertStoreRejectsNonImagesLeavingNoFiles(t *testing.T, store *ChatImageStore, corpus []sniffCase) {
	t.Helper()
	// Bad magic before any valid upload: sniff-before-create leaves zero files.
	for _, tc := range corpus {
		if tc.want != "" {
			continue
		}
		// Non-nil non-empty bad heads and empty/nil all fail ErrNotImage.
		assertStoreRejectsHead(t, store, tc)
	}
	if p, n, err := store.Store(nil); err == nil || !errors.Is(err, chat.ErrNotImage) || p != "" || n != 0 {
		t.Fatalf("Store(nil) = (%q, %d, %v), want chat.ErrNotImage", p, n, err)
	}
	storeDir := store.Dir()
	entries, err := os.ReadDir(storeDir)
	if err != nil {
		t.Fatalf("read store dir %q: %v", storeDir, err)
	}
	if len(entries) != 0 {
		t.Fatalf("sniff-before-create violated: %d files exist after rejected uploads: %v", len(entries), entries)
	}
	if fi, err := os.Stat(storeDir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("store dir mode: fi=%v err=%v, want 0700", fi, err)
	}
}

func assertStoreRejectsHead(t *testing.T, store *ChatImageStore, tc sniffCase) {
	t.Helper()
	path, n, err := store.Store(bytes.NewReader(tc.head))
	if err == nil {
		t.Fatalf("Store(%s) unexpectedly succeeded: path=%q size=%d", tc.name, path, n)
	}
	if !errors.Is(err, chat.ErrNotImage) {
		t.Errorf("Store(%s) error %v not errors.Is chat.ErrNotImage", tc.name, err)
	}
	if len(tc.head) > 0 && !errors.Is(err, errNotImage) {
		t.Errorf("Store(%s) should wrap webui errNotImage via %%w: %v", tc.name, err)
	}
}

func assertStoreAcceptsImagesWithSniffedExt(t *testing.T, store *ChatImageStore, corpus []sniffCase) {
	t.Helper()
	storeDir := store.Dir()
	// Valid images: extension follows magic bytes, file mode 0600, size matches.
	for _, tc := range corpus {
		if tc.want == "" {
			continue
		}
		assertStoredImageMatchesSniff(t, store, storeDir, tc)
	}
}

func assertStoredImageMatchesSniff(t *testing.T, store *ChatImageStore, storeDir string, tc sniffCase) {
	t.Helper()
	path, n, err := store.Store(bytes.NewReader(tc.head))
	if err != nil {
		t.Fatalf("Store(%s) failed: %v", tc.name, err)
	}
	if n != int64(len(tc.head)) {
		t.Errorf("Store(%s) size = %d, want %d", tc.name, n, len(tc.head))
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatalf("EvalSymlinks(%q): %v", path, err)
	}
	if filepath.Dir(resolved) != storeDir {
		t.Errorf("Store(%s) wrote outside store dir: %q (dir %q, want %q)", tc.name, resolved, filepath.Dir(resolved), storeDir)
	}
	if strings.ToLower(filepath.Ext(path)) != tc.want {
		t.Errorf("Store(%s) ext = %q, want sniffed %q", tc.name, filepath.Ext(path), tc.want)
	}
	assertStoredFilePermAndContent(t, resolved, tc)
}

func assertStoredFilePermAndContent(t *testing.T, resolved string, tc sniffCase) {
	t.Helper()
	fi, err := os.Stat(resolved)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("stored file %q mode = %v (err %v), want 0600", resolved, fi, err)
	}
	body, err := os.ReadFile(resolved)
	if err != nil || !bytes.Equal(body, tc.head) {
		t.Errorf("stored file %q content mismatch (err=%v, len=%d want %d)", resolved, err, len(body), len(tc.head))
	}
}

func assertStoreRejectsOversize(t *testing.T, store *ChatImageStore, corpus []sniffCase) {
	t.Helper()
	storeDir := store.Dir()
	// Oversize stream rejected with ErrImageTooLarge wrapped via %w and no leftover file.
	beforeEntries, err := os.ReadDir(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	oversize := io.MultiReader(bytes.NewReader(sniffHeadByName(corpus, "png")), io.LimitReader(zeroByteReader{}, chat.MaxUploadBytes))
	opath, on, err := store.Store(oversize)
	if err == nil {
		t.Fatalf("Store(oversize) unexpectedly succeeded: path=%q size=%d", opath, on)
	}
	if !errors.Is(err, chat.ErrImageTooLarge) || !errors.Is(err, internal.ErrImageTooLarge) {
		t.Fatalf("Store(oversize) error %v must match chat.ErrImageTooLarge and internal.ErrImageTooLarge via %%w", err)
	}
	afterEntries, err := os.ReadDir(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(afterEntries) != len(beforeEntries) {
		t.Fatalf("oversize Store left files behind: before=%d after=%d", len(beforeEntries), len(afterEntries))
	}
}

type zeroByteReader struct{}

func (zeroByteReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 0
	}
	return len(p), nil
}

// --- Hub bridge / bridgeClient ---------------------------------------------

type p3HubPort struct {
	mu       sync.Mutex
	controls []Control
	closes   int
}

func (p *p3HubPort) HandleHubControl(kind, session, text string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.controls = append(p.controls, Control{Kind: kind, Session: session, Text: text})
}

func (p *p3HubPort) HandleHubClose() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closes++
}

func (p *p3HubPort) snapshot() ([]Control, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]Control, len(p.controls))
	copy(out, p.controls)
	return out, p.closes
}

func TestChatHubBridgeAndBridgeClient(t *testing.T) {
	assertNilHubBridgeFailsClosed(t)
	assertBridgeClientDirectBehaviour(t)
	f := newRealHubFixture(t)
	assertRealHubPlaneIsolation(t, f)
	assertRealHubRoleFallback(t, f)
	detFill := assertRealHubCapacityRefusal(t, f)
	assertRealHubDetachOnce(t, f, detFill)
	assertClosedHubFailsClosed(t)
	assertServerSharesChatHub(t)
}

func assertNilHubBridgeFailsClosed(t *testing.T) {
	t.Helper()
	// Nil hub fails closed and detach is once-guarded.
	nilBridge := NewChatHubBridge(nil)
	pNilHub := &p3HubPort{}
	det, mode, refused := nilBridge.AttachChat(pNilHub)
	if !refused || mode != AttachRefused.String() || det == nil {
		t.Fatalf("nil hub AttachChat = (mode=%q, refused=%v), want refused", mode, refused)
	}
	det()
	det()
	det()
	if _, closes := pNilHub.snapshot(); closes != 1 {
		t.Fatalf("nil-hub detach called HandleHubClose %d times, want 1", closes)
	}

	// Nil port never panics, also once-guarded.
	detNilPort, _, refNilPort := nilBridge.AttachChat(nil)
	if !refNilPort {
		t.Fatal("AttachChat(nil port) must report refused")
	}
	detNilPort()
	detNilPort()
	detNilPort()

	// Nil bridge receiver is also safe.
	var nilBridgePtr *ChatHubBridge
	pFresh := &p3HubPort{}
	detNilB, _, refNilB := nilBridgePtr.AttachChat(pFresh)
	if !refNilB {
		t.Fatal("nil *ChatHubBridge receiver must fail closed")
	}
	detNilB()
	detNilB()
	if _, closes := pFresh.snapshot(); closes != 1 {
		t.Fatalf("nil *ChatHubBridge detach closes = %d, want 1", closes)
	}
}

func assertBridgeClientDirectBehaviour(t *testing.T) {
	t.Helper()
	// bridgeClient direct behavior.
	if (&bridgeClient{}).Send(&Payload{}) {
		t.Fatal("bridgeClient.Send must return false (fail closed)")
	}
	bcNil := &bridgeClient{}
	if err := bcNil.SendControl(Control{Kind: CtrlBye}); err == nil {
		t.Fatal("nil port bridgeClient.SendControl should return error")
	}
	if err := bcNil.Close(); err != nil {
		t.Fatalf("nil port bridgeClient.Close returned error: %v", err)
	}
	pDirect := &p3HubPort{}
	bcDirect := &bridgeClient{port: pDirect}
	if bcDirect.Send(&Payload{Data: []byte("x")}) {
		t.Fatal("bridgeClient.Send must always return false")
	}
	wantCtrls := []Control{
		{Kind: CtrlError, Session: "s1", Text: "boom"},
		{Kind: CtrlReadOnly, Session: "s2", Text: "viewer"},
		{Kind: CtrlBye, Session: "", Text: "session ended"},
		{Kind: CtrlSessionRotated, Session: "s3", Text: ""},
	}
	for _, c := range wantCtrls {
		if err := bcDirect.SendControl(c); err != nil {
			t.Fatalf("bridgeClient.SendControl(%v): %v", c, err)
		}
	}
	if err := bcDirect.Close(); err != nil {
		t.Fatalf("bridgeClient.Close: %v", err)
	}
	if got, closes := pDirect.snapshot(); !reflect.DeepEqual(got, wantCtrls) || closes != 1 {
		t.Fatalf("bridgeClient forwarded controls=%+v closes=%d, want %+v / 1", got, closes, wantCtrls)
	}
}

// realHubFixture holds a real Hub with one accepted chat driver attached.
type realHubFixture struct {
	hub    *Hub
	bridge *ChatHubBridge
	p1     *p3HubPort
	det1   func()
}

func newRealHubFixture(t *testing.T) *realHubFixture {
	t.Helper()
	// Accepted path on a real Hub shared across planes.
	hub := NewHub(2)
	t.Cleanup(hub.Close)
	bridge := NewChatHubBridge(hub)
	p1 := &p3HubPort{}
	det1, mode1, ref1 := bridge.AttachChat(p1)
	if ref1 || mode1 != AttachDriver.String() || hub.Clients() != 1 {
		t.Fatalf("first AttachChat: mode=%q refused=%v clients=%d, want driver/false/1", mode1, ref1, hub.Clients())
	}
	return &realHubFixture{hub: hub, bridge: bridge, p1: p1, det1: det1}
}

func assertRealHubPlaneIsolation(t *testing.T, f *realHubFixture) {
	t.Helper()
	// Publish on legacy planes must neither deliver nor drop the PlaneChat slot.
	f.hub.Publish(PlaneBlocks, &Frame{Seq: 1, Cols: 80, Rows: 24, Full: true})
	f.hub.Publish(PlaneCells, &Frame{Seq: 2, Cols: 80, Rows: 24, Full: true})
	if got, closes := f.p1.snapshot(); len(got) != 0 || closes != 0 {
		t.Fatalf("chat bridge client received frames/controls on Publish: controls=%+v closes=%d", got, closes)
	}
	if f.hub.Clients() != 1 {
		t.Fatalf("chat slot dropped by Publish: hub.Clients() = %d, want 1", f.hub.Clients())
	}
	f.hub.Broadcast(Control{Kind: CtrlError, Session: "sess", Text: "hello"})
	if got, _ := f.p1.snapshot(); len(got) != 1 || got[0] != (Control{Kind: CtrlError, Session: "sess", Text: "hello"}) {
		t.Fatalf("Broadcast not forwarded to chat port: %+v", got)
	}
}

func assertRealHubRoleFallback(t *testing.T, f *realHubFixture) {
	t.Helper()
	// Viewer then capacity refusal on real hub (maxClients=2 -> maxTotal=4, drivers capped at 2).
	p2 := &p3HubPort{}
	_, mode2, ref2 := f.bridge.AttachChat(p2)
	if ref2 || mode2 != AttachDriver.String() {
		t.Fatalf("second AttachChat: mode=%q refused=%v, want driver", mode2, ref2)
	}
	p3 := &p3HubPort{}
	_, mode3, ref3 := f.bridge.AttachChat(p3)
	if ref3 || mode3 != AttachViewer.String() {
		t.Fatalf("third AttachChat: mode=%q refused=%v, want viewer", mode3, ref3)
	}
}

func assertRealHubCapacityRefusal(t *testing.T, f *realHubFixture) func() {
	t.Helper()
	// Fill remaining viewer capacity (maxTotal=4 -> 1 more slot).
	pFill := &p3HubPort{}
	detFill, _, refFill := f.bridge.AttachChat(pFill)
	if refFill {
		t.Fatal("4th AttachChat (maxTotal=4) should not be refused")
	}
	pOver := &p3HubPort{}
	detOver, modeOver, refOver := f.bridge.AttachChat(pOver)
	if !refOver || modeOver != AttachRefused.String() {
		t.Fatalf("5th AttachChat over maxTotal: mode=%q refused=%v, want refused", modeOver, refOver)
	}
	detOver()
	detOver()
	if f.hub.Clients() != 4 {
		t.Fatalf("refused detach changed hub.Clients(): got %d want 4", f.hub.Clients())
	}
	if _, closes := pOver.snapshot(); closes != 1 {
		t.Fatalf("refused real-hub detach HandleHubClose count = %d, want 1", closes)
	}
	return detFill
}

func assertRealHubDetachOnce(t *testing.T, f *realHubFixture, detFill func()) {
	t.Helper()
	f.det1()
	f.det1()
	f.det1()
	detFill()
	detFill()
	if _, closes := f.p1.snapshot(); closes != 1 {
		t.Fatalf("accepted once detach HandleHubClose count = %d, want 1", closes)
	}
}

func assertClosedHubFailsClosed(t *testing.T) {
	t.Helper()
	// Closed hub fails closed.
	closedHub := NewHub(1)
	closedHub.Close()
	closedBridge := NewChatHubBridge(closedHub)
	pClosed := &p3HubPort{}
	detC, modeC, refC := closedBridge.AttachChat(pClosed)
	if !refC || modeC != AttachRefused.String() {
		t.Fatalf("closed hub AttachChat mode=%q refused=%v", modeC, refC)
	}
	detC()
	detC()
	if _, closes := pClosed.snapshot(); closes != 1 {
		t.Fatalf("closed hub detach HandleHubClose count = %d, want 1", closes)
	}
}

func assertServerSharesChatHub(t *testing.T) {
	t.Helper()
	// Shared Hub wired into webui.Server via ServerOptions.ChatHub.
	sharedHub := NewHub(4)
	srv := NewServer(NewVirtualTerminal(80, 24), 80, 24, ServerOptions{
		SessionID: func() string { return "sess-hub" },
		ChatHub:   sharedHub,
		Logger:    discardLogger(),
	})
	t.Cleanup(func() { _ = srv.Close() })
	if srv.Hub() != sharedHub {
		t.Fatal("webui.NewServer did not share ServerOptions.ChatHub")
	}
	// Chat client attached via bridge shares the same hub used by the server.
	sharedBridge := NewChatHubBridge(srv.Hub())
	ps := &p3HubPort{}
	detS, _, refS := sharedBridge.AttachChat(ps)
	if refS || srv.Hub().Clients() != 1 {
		t.Fatalf("shared hub attach failed: refused=%v clients=%d", refS, srv.Hub().Clients())
	}
	detS()
}

// --- Chat HTML page & shared assets ----------------------------------------

func TestChatHTMLPageAndSharedAssets(t *testing.T) {
	page := NewChatHTMLPage()
	assertChatAssetVersion(t, page)
	shell, hdr := renderChatShell(t, page)
	assertChatShellHeaders(t, hdr)
	assertChatShellMarkup(t, shell)
	assertChatShellScripts(t, page, shell)
	assertChatThemeFallback(t, page)
	assertChatAssetAllowlist(t, page)
	assertSharedAssetHandler(t)
}

func renderChatShell(t *testing.T, page *ChatHTMLPage) (string, http.Header) {
	t.Helper()
	lightPayload := ChatThemePayload(tui.LightTheme())
	rec := httptest.NewRecorder()
	err := page.Render(rec, ChatPageData{
		SessionID:      "sess-42",
		Theme:          "light",
		ThemeCSS:       ChatThemeCSSForPayload(lightPayload),
		Nonce:          "NONCE123",
		ServerReadOnly: true,
	})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	return rec.Body.String(), rec.Header()
}

func assertChatAssetVersion(t *testing.T, page *ChatHTMLPage) {
	t.Helper()
	if len(page.AssetV()) != 12 {
		t.Fatalf("AssetV length = %d, want 12", len(page.AssetV()))
	}
	if _, err := fmt.Sscanf(page.AssetV(), "%x", new(uint64)); err != nil {
		t.Fatalf("AssetV not hex: %q (%v)", page.AssetV(), err)
	}
	if strings.Trim(page.AssetV(), "0123456789abcdef") != "" {
		t.Fatalf("AssetV contains non-lowercase-hex chars: %q", page.AssetV())
	}
}

func assertChatShellHeaders(t *testing.T, hdr http.Header) {
	t.Helper()
	if hdr.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Errorf("shell Content-Type = %q", hdr.Get("Content-Type"))
	}
	if hdr.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("shell missing nosniff")
	}
}

func assertChatShellMarkup(t *testing.T, shell string) {
	t.Helper()
	for _, want := range []string{
		`<html lang="en" data-theme="light" data-theme-pref="system">`,
		`<style nonce="NONCE123" id="gchat-theme">`,
		`:root{`,
		`--gchat-`,
		`<script nonce="NONCE123">`,
		`data-plane="chat"`,
		`data-session="sess-42"`,
		`data-server-read-only="true"`,
		`id="gchat-app"`,
	} {
		if !strings.Contains(shell, want) {
			t.Errorf("chat shell missing %q", want)
		}
	}
	// Nonce CSP safety: exactly two nonce attributes (1 style, 1 inline script) and 4 defer scripts.
	if strings.Count(shell, `nonce="NONCE123"`) != 2 {
		t.Errorf("expected exactly 2 nonce attributes, found %d", strings.Count(shell, `nonce="NONCE123"`))
	}
	if strings.Contains(shell, "{{.") {
		t.Error("chat shell has unexecuted template actions")
	}
	if strings.Contains(shell, "innerHTML") {
		t.Error("chat shell contains innerHTML")
	}
}

func assertChatShellScripts(t *testing.T, page *ChatHTMLPage, shell string) {
	t.Helper()
	// Four deferred scripts in exact load order, stamped with AssetV, after #gchat-app.
	scripts := []string{"chat-md.js", "chat-modal.js", "chat-ui.js", "chat.js"}
	lastIdx := strings.Index(shell, `id="gchat-app"`)
	if lastIdx < 0 {
		t.Fatal("missing #gchat-app")
	}
	for _, name := range scripts {
		tag := `<script defer src="/assets/` + name + `?v=` + page.AssetV() + `"></script>`
		idx := strings.Index(shell, tag)
		if idx < 0 {
			t.Fatalf("missing exact deferred script tag %s", tag)
		}
		if idx <= lastIdx {
			t.Errorf("script %s appears before #gchat-app", name)
		}
		lastIdx = idx
	}
	if strings.Count(shell, `<script `) != 5 { // 1 inline + 4 deferred
		t.Errorf("expected 5 <script tags total, found %d", strings.Count(shell, `<script `))
	}
}

func assertChatThemeFallback(t *testing.T, page *ChatHTMLPage) {
	t.Helper()
	// Default theme normalization and ThemeVars fallback path.
	recDark := httptest.NewRecorder()
	if err := page.Render(recDark, ChatPageData{Theme: "bogus", ThemeVars: ChatThemeVars(tui.DarkTheme())}); err != nil {
		t.Fatal(err)
	}
	body := recDark.Body.String()
	if !strings.Contains(body, `data-theme="dark"`) || !strings.Contains(body, `--gchat-bg:`) {
		t.Error("Render fallback ThemeVars / default dark theme not applied")
	}
}

func assertChatAssetAllowlist(t *testing.T, page *ChatHTMLPage) {
	t.Helper()
	// Asset allowlist: exactly the five static files, never chat.html or paths.
	for _, name := range chatStaticAssetNames {
		assertChatAssetServed(t, page, name)
	}
	for _, bad := range []string{"chat.html", "index.html", "../chat.html", "./chat.js", "sub/chat.js", `sub\chat.js`, "chat.css/../chat.html", "app.js", ""} {
		if _, _, ok := page.Asset(bad); ok {
			t.Errorf("Asset(%q) should be refused", bad)
		}
	}
	var nilPage *ChatHTMLPage
	if _, _, ok := nilPage.Asset("chat.css"); ok {
		t.Error("nil ChatHTMLPage.Asset must fail closed")
	}
}

func assertChatAssetServed(t *testing.T, page *ChatHTMLPage, name string) {
	t.Helper()
	data, ctype, ok := page.Asset(name)
	if !ok || len(data) == 0 {
		t.Fatalf("Asset(%q) failed: ok=%v len=%d", name, ok, len(data))
	}
	wantCT := "text/javascript; charset=utf-8"
	if strings.HasSuffix(name, ".css") {
		wantCT = "text/css; charset=utf-8"
	}
	if strings.HasSuffix(name, ".png") {
		wantCT = "image/png"
	}
	if ctype != wantCT {
		t.Errorf("Asset(%q) ctype = %q, want %q", name, ctype, wantCT)
	}
	if strings.Contains(string(data), "innerHTML") {
		t.Errorf("chat asset %s contains innerHTML", name)
	}
}

func assertSharedAssetHandler(t *testing.T) {
	t.Helper()
	// SharedAssetHandler serves shared app/chat assets, never HTML templates.
	shared := SharedAssetHandler()
	for _, name := range []string{"chat.css", "chat-md.js", "chat-modal.js", "chat-ui.js", "chat.js", "app.js", "app.css"} {
		assertSharedAssetServed(t, shared, name)
	}
	for _, name := range []string{"chat.html", "index.html", "missing.js"} {
		assertSharedAssetNotFound(t, shared, name)
	}
	// Also without PathValue populated (mounted under a prefix without {name}).
	rPlain := httptest.NewRequest(http.MethodGet, "/assets/chat.css", nil)
	wPlain := httptest.NewRecorder()
	shared.ServeHTTP(wPlain, rPlain)
	if wPlain.Code != http.StatusOK {
		t.Errorf("SharedAssetHandler fallback path lookup failed: %d", wPlain.Code)
	}
}

func assertSharedAssetServed(t *testing.T, shared http.Handler, name string) {
	t.Helper()
	w := sharedAssetGet(shared, name)
	if w.Code != http.StatusOK {
		t.Errorf("SharedAssetHandler /assets/%s status = %d, want 200", name, w.Code)
		return
	}
	if w.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Errorf("SharedAssetHandler /assets/%s missing nosniff/immutable headers: %v", name, w.Header())
	}
}

func assertSharedAssetNotFound(t *testing.T, shared http.Handler, name string) {
	t.Helper()
	if w := sharedAssetGet(shared, name); w.Code != http.StatusNotFound {
		t.Errorf("SharedAssetHandler /assets/%s status = %d, want 404", name, w.Code)
	}
}

func sharedAssetGet(shared http.Handler, name string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, "/assets/"+name, nil)
	r.SetPathValue("name", name)
	w := httptest.NewRecorder()
	shared.ServeHTTP(w, r)
	return w
}

// --- chat.Server + webui.Server integration --------------------------------

type p3Broker struct{}

func (p3Broker) Open(_ context.Context, _ chat.InteractionView, _ chat.Target) (chat.Handle, error) {
	return nil, chat.NewActionError("internal_error", "no interactions in webui bridge test")
}
func (p3Broker) Update(_ string, _ func(*chat.InteractionView)) error { return nil }
func (p3Broker) Respond(_ chat.Response) (chat.ResponseStatus, error) {
	return "", chat.NewActionError("invalid_action", "no pending interaction")
}
func (p3Broker) ResolveSilently(_, _ string) bool { return false }
func (p3Broker) CancelScope(_, _ string)          {}
func (p3Broker) Pending() []chat.InteractionView  { return nil }
func (p3Broker) Close(_ string)                   {}

type p3Runner struct{}

func (p3Runner) Apply(fn func())     { fn() }
func (p3Runner) ApplySync(fn func()) { fn() }

type p3Actions struct {
	chat.SessionActions
}

func newP3ChatServer(t *testing.T, hub *Hub, imgStore chat.ImageStore, root, sid string) *chat.Server {
	t.Helper()
	opts := chat.Options{
		Hub:       NewChatHubBridge(hub),
		Actions:   p3Actions{},
		Projector: chat.NewProjector(nil),
		Broker:    p3Broker{},
		Logger:    discardLogger(),
		SessionID: func() string { return sid },
		KnownSession: func(s string) bool {
			return s == "" || s == sid
		},
		ProjectRoot:  root,
		Runner:       p3Runner{},
		ImageStore:   imgStore,
		HelloTimeout: 3 * time.Second,
		WriteTimeout: 10 * time.Second,
	}
	cs, err := chat.NewServer(opts)
	if err != nil {
		t.Fatalf("chat.NewServer: %v", err)
	}
	t.Cleanup(func() { cs.Close("session ended") })
	return cs
}

func p3HTTPGet(t *testing.T, client *http.Client, rawURL string, hdr map[string]string) (int, http.Header, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", rawURL, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read GET %s body: %v", rawURL, err)
	}
	return resp.StatusCode, resp.Header, b
}

// p3Integration bundles a webui.Server wired to a chat.Server through a shared
// Hub, with the httptest server in front of it and a no-redirect client.
type p3Integration struct {
	srv    *Server
	chat   *chat.Server
	hub    *Hub
	render *atomicCounter
	ts     *httptest.Server
	client *http.Client
}

func newP3Integration(t *testing.T, sid string) *p3Integration {
	t.Helper()
	root := t.TempDir()
	sharedHub := NewHub(8)
	cs := newP3ChatServer(t, sharedHub, nil, root, sid)

	render := &atomicCounter{}
	srv := NewServer(NewVirtualTerminal(80, 24), 80, 24, ServerOptions{
		SessionID:        func() string { return sid },
		DefaultUI:        "blocks",
		Plane:            PlaneBlocks,
		Chat:             cs,
		ChatHub:          sharedHub,
		EnsureRenderLoop: func() { render.inc() },
		Logger:           discardLogger(),
	})
	if srv.Hub() != sharedHub {
		t.Fatal("ServerOptions.ChatHub not shared by webui.Server")
	}
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return &p3Integration{
		srv: srv, chat: cs, hub: sharedHub, render: render, ts: ts,
		client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
}

func TestChatServerWebUIIntegration(t *testing.T) {
	sid := "sess-1"
	it := newP3Integration(t, sid)

	assertQueryCannotSwitchShellSurface(t, it)
	assertPlainFallbacksWin(t, it)
	assertDefaultBlocksShell(t, it)
	assertRootRedirectDropsUISticker(t, it)
	assertChatStaticAssetsServed(t, it)
	assertSkipCompressionMatrix(t)
	assertLegacyRenderHookGuarded(t, it)
	assertHealthzExposesChatClients(t, it)
	assertChatSSEAttachesThroughSharedHub(t, it, sid)
}

// assertQueryCannotSwitchShellSurface proves the surface is a start-time
// parameter: ?ui=chat cannot switch this blocks server to the chat shell, and the
// page carries the security headers.
func assertQueryCannotSwitchShellSurface(t *testing.T, it *p3Integration) {
	t.Helper()
	code, hdr, body := p3HTTPGet(t, it.client, it.ts.URL+"/s/sess-1?ui=chat", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /s/sess-1?ui=chat = %d: %s", code, body)
	}
	shell := string(body)
	if hdr.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Errorf("page Content-Type = %q", hdr.Get("Content-Type"))
	}
	if strings.Contains(shell, `id="gchat-app"`) || !strings.Contains(shell, `data-plane="blocks"`) {
		t.Errorf("?ui=chat switched the start-time blocks surface: %q", shell[:min(200, len(shell))])
	}
	if hdr.Get("Content-Security-Policy") == "" {
		t.Fatal("page missing Content-Security-Policy header")
	}
	if strings.Contains(shell, "innerHTML") {
		t.Error("rendered shell contains innerHTML")
	}
}

// assertPlainFallbacksWin proves ?mode=plain, /page and /text always win over
// the surface.
func assertPlainFallbacksWin(t *testing.T, it *p3Integration) {
	t.Helper()
	for _, u := range []string{
		"/s/sess-1?mode=plain",
		"/s/sess-1/page",
	} {
		code, _, b := p3HTTPGet(t, it.client, it.ts.URL+u, nil)
		if code != http.StatusOK || bytes.Contains(b, []byte(`id="gchat-app"`)) || !bytes.Contains(b, []byte("<html")) {
			t.Errorf("plain page fallback %s: code=%d containsChatApp=%v", u, code, bytes.Contains(b, []byte(`id="gchat-app"`)))
		}
	}
	code, hdrText, bText := p3HTTPGet(t, it.client, it.ts.URL+"/s/sess-1/text", nil)
	if code != http.StatusOK || !strings.HasPrefix(hdrText.Get("Content-Type"), "text/plain") || bytes.Contains(bText, []byte(`id="gchat-app"`)) {
		t.Errorf("/text did not return plain text: code=%d ct=%q", code, hdrText.Get("Content-Type"))
	}
}

// assertDefaultBlocksShell proves DefaultUI=blocks serves the console shell.
func assertDefaultBlocksShell(t *testing.T, it *p3Integration) {
	t.Helper()
	_, _, bDef := p3HTTPGet(t, it.client, it.ts.URL+"/s/sess-1", nil)
	if bytes.Contains(bDef, []byte(`id="gchat-app"`)) {
		t.Error("DefaultUI=blocks rendered chat shell")
	}
}

// assertRootRedirectDropsUISticker proves the root 302 lands on the session and
// carries no ?ui= sticker along.
func assertRootRedirectDropsUISticker(t *testing.T, it *p3Integration) {
	t.Helper()
	code, hdrRed, _ := p3HTTPGet(t, it.client, it.ts.URL+"/?ui=chat", nil)
	if code != http.StatusFound {
		t.Fatalf("GET /?ui=chat = %d, want 302", code)
	}
	if loc := hdrRed.Get("Location"); loc != "/s/sess-1" {
		t.Fatalf("redirect Location = %q, want /s/sess-1", loc)
	}
}

// assertChatStaticAssetsServed proves the static assets are served with nosniff
// and an immutable cache, chat.html is never served, and app.js tags the plane.
func assertChatStaticAssetsServed(t *testing.T, it *p3Integration) {
	t.Helper()
	for _, name := range chatStaticAssetNames {
		code, h, b := p3HTTPGet(t, it.client, it.ts.URL+"/assets/"+name, nil)
		if code != http.StatusOK || len(b) == 0 {
			t.Errorf("GET /assets/%s = %d len=%d, want 200", name, code, len(b))
			continue
		}
		if h.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(h.Get("Cache-Control"), "immutable") {
			t.Errorf("/assets/%s cache/nosniff headers: %v", name, h)
		}
	}
	code, _, _ := p3HTTPGet(t, it.client, it.ts.URL+"/assets/chat.html", nil)
	if code != http.StatusNotFound {
		t.Errorf("GET /assets/chat.html = %d, want 404", code)
	}
	// app.js tags plane on legacy transport requests so chat plane stays isolated.
	appJS, _, ok := it.srv.page.Asset("app.js")
	if !ok || !bytes.Contains(appJS, []byte("&plane=")) {
		t.Error("app.js does not contain &plane=")
	}
}

// assertSkipCompressionMatrix pins which requests skip compression.
func assertSkipCompressionMatrix(t *testing.T) {
	t.Helper()
	for _, tc := range []struct {
		method, path, upgrade string
		want                  bool
	}{
		{http.MethodGet, "/events", "", true},
		{http.MethodPost, "/chat/actions", "", true},
		{http.MethodGet, "/chat/metrics", "", true},
		{http.MethodPost, "/chat/attachments", "", true},
		{http.MethodGet, "/chat", "", false},
		{http.MethodGet, "/assets/app.js", "", false},
		{http.MethodGet, "/assets/app.js", "websocket", true},
		{http.MethodGet, "/assets/app.js", "WebSocket", true},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		if tc.upgrade != "" {
			r.Header.Set("Upgrade", tc.upgrade)
		}
		if got := skipCompression(r); got != tc.want {
			t.Errorf("skipCompression(%s, upgrade=%q) = %v, want %v", tc.path, tc.upgrade, got, tc.want)
		}
	}
}

// assertLegacyRenderHookGuarded proves the chat plane never triggers the legacy
// render loop while cells/blocks do.
func assertLegacyRenderHookGuarded(t *testing.T, it *p3Integration) {
	t.Helper()
	it.srv.ensureLegacyRender(PlaneChat)
	if n := it.render.load(); n != 0 {
		t.Fatalf("ensureLegacyRender(PlaneChat) invoked EnsureRenderLoop (calls=%d)", n)
	}
	it.srv.ensureLegacyRender(PlaneBlocks)
	it.srv.ensureLegacyRender(PlaneCells)
	if n := it.render.load(); n != 2 {
		t.Fatalf("ensureLegacyRender legacy planes calls = %d, want 2", n)
	}
}

// assertHealthzExposesChatClients proves /healthz exposes chat_clients when Chat
// is enabled.
func assertHealthzExposesChatClients(t *testing.T, it *p3Integration) {
	t.Helper()
	code, _, healthBody := p3HTTPGet(t, it.client, it.ts.URL+"/healthz", nil)
	if code != http.StatusOK {
		t.Fatalf("/healthz = %d", code)
	}
	var health map[string]any
	if err := json.Unmarshal(healthBody, &health); err != nil {
		t.Fatalf("/healthz JSON: %v", err)
	}
	if _, ok := health["chat_clients"]; !ok {
		t.Fatalf("/healthz missing chat_clients: %s", healthBody)
	}
}

// assertChatSSEAttachesThroughSharedHub proves a live chat SSE attach runs
// through the Chat surface (not the legacy render loop) and shares Hub capacity.
func assertChatSSEAttachesThroughSharedHub(t *testing.T, it *p3Integration, sid string) {
	t.Helper()
	csResp, csCancel := openP3ChatSSE(t, it.ts, "/events?plane=chat&s="+url.QueryEscape(sid))
	t.Cleanup(csCancel)
	defer csCancel()

	helloEnv := csResp.nextMatching(t, func(e chat.Envelope) bool { return e.T == chat.TypeChatHelloAck })
	var hello chat.HelloAckData
	if err := json.Unmarshal(helloEnv.Data, &hello); err != nil {
		t.Fatalf("decode chat.hello_ack: %v", err)
	}
	if len(hello.ClientToken) != 64 || hello.Role != "driver" {
		t.Fatalf("unexpected hello_ack data: %+v", hello)
	}
	if got := it.render.load(); got != 2 {
		t.Fatalf("chat SSE attach triggered legacy EnsureRenderLoop (calls=%d, want 2)", got)
	}
	waitHealthzChatClients(t, it, float64(1))
	if it.hub.Clients() != 1 {
		t.Fatalf("shared Hub.Clients() = %d, want 1 (chat slot attached to shared hub)", it.hub.Clients())
	}
	csCancel()
	p3Eventually(t, 3*time.Second, "chat client detaches after SSE close", func() bool {
		return it.chat.Clients() == 0
	})

	// Ensure cs.Close is CAS-idempotent and srv.Close triggers it cleanly.
	_ = it.srv.Close()
	it.chat.Close("session ended")
	if it.chat.Clients() != 0 {
		t.Fatal("cs.Clients() != 0 after Close")
	}
}

// waitHealthzChatClients waits until /healthz reports want chat_clients.
func waitHealthzChatClients(t *testing.T, it *p3Integration, want float64) {
	t.Helper()
	p3Eventually(t, 3*time.Second, "chat_clients reflects attached chat connections", func() bool {
		_, _, hb := p3HTTPGet(t, it.client, it.ts.URL+"/healthz", nil)
		var hm map[string]any
		if json.Unmarshal(hb, &hm) != nil {
			return false
		}
		return hm["chat_clients"] == want
	})
}

type atomicCounter struct {
	mu sync.Mutex
	n  int
}

func (c *atomicCounter) inc() {
	c.mu.Lock()
	c.n++
	c.mu.Unlock()
}

func (c *atomicCounter) load() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

func TestChatDisabledFallbacksInWebUI(t *testing.T) {
	sid := "sess-1"
	srv := NewServer(NewVirtualTerminal(80, 24), 80, 24, ServerOptions{
		SessionID: func() string { return sid },
		DefaultUI: "chat", // default asks for chat, but Chat == nil -> console fallback
		Plane:     PlaneBlocks,
		Chat:      nil,
		Logger:    discardLogger(),
	})
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	assertChatNilFallsBackToConsole(t, client, ts)
	assertChatNilRESTReturnsJSON404(t, srv)
	assertChatNilPlaneStreamsReturn404(t, client, ts)
	assertChatNilHealthzOmitsClients(t, client, ts)
	assertChatShellFixedAtStart(t, client, sid)
}

// assertChatNilFallsBackToConsole proves a chat-default server with Chat == nil
// falls back to the console shell.
func assertChatNilFallsBackToConsole(t *testing.T, client *http.Client, ts *httptest.Server) {
	t.Helper()
	for _, u := range []string{"/s/sess-1?ui=chat", "/s/sess-1"} {
		code, _, b := p3HTTPGet(t, client, ts.URL+u, nil)
		if code != http.StatusOK || bytes.Contains(b, []byte(`id="gchat-app"`)) {
			t.Errorf("Chat==nil GET %s should fall back to console shell: code=%d", u, code)
		}
	}
}

// assertChatNilRESTReturnsJSON404 proves /chat/... REST returns a JSON 404
// not_found when chat is disabled — wrong methods and unknown subpaths alike,
// never HTML 404 or 405.
func assertChatNilRESTReturnsJSON404(t *testing.T, srv *Server) {
	t.Helper()
	for _, tc := range []struct{ method, target string }{
		{http.MethodGet, "/chat/metrics"},
		{http.MethodPost, "/chat/actions"},
		{http.MethodGet, "/chat/actions"},
		{http.MethodDelete, "/chat/actions"},
		{http.MethodGet, "/chat/nope"},
		{http.MethodPost, "/chat/attachments/"},
	} {
		assertChatNilRESTCase(t, srv, tc.method, tc.target)
	}
}

// assertChatNilRESTCase checks one method/target pair of the chat REST 404
// contract.
func assertChatNilRESTCase(t *testing.T, srv *Server, method, target string) {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("Chat==nil %s %s status = %d, want 404", method, target, rec.Code)
		return
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Chat==nil %s %s Content-Type = %q, want JSON", method, target, ct)
	}
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Error.Code != "not_found" {
		t.Errorf("Chat==nil %s %s body = %s (err=%v), want error.code=not_found", method, target, rec.Body.String(), err)
	}
}

// assertChatNilPlaneStreamsReturn404 proves /ws?plane=chat and /events?plane=chat
// answer JSON 404 when chat is disabled.
func assertChatNilPlaneStreamsReturn404(t *testing.T, client *http.Client, ts *httptest.Server) {
	t.Helper()
	for _, path := range []string{"/ws?plane=chat", "/events?plane=chat"} {
		code, hdr, b := p3HTTPGet(t, client, ts.URL+path, map[string]string{"Connection": "keep-alive"})
		if code != http.StatusNotFound || !strings.HasPrefix(hdr.Get("Content-Type"), "application/json") {
			t.Errorf("Chat==nil GET %s = %d ct=%q, want JSON 404", path, code, hdr.Get("Content-Type"))
		}
		if !bytes.Contains(b, []byte(`"not_found"`)) {
			t.Errorf("Chat==nil GET %s body = %s", path, b)
		}
	}
}

// assertChatNilHealthzOmitsClients proves /healthz omits chat_clients when Chat
// is nil.
func assertChatNilHealthzOmitsClients(t *testing.T, client *http.Client, ts *httptest.Server) {
	t.Helper()
	_, _, hb := p3HTTPGet(t, client, ts.URL+"/healthz", nil)
	if bytes.Contains(hb, []byte("chat_clients")) {
		t.Errorf("Chat==nil /healthz contains chat_clients: %s", hb)
	}
}

// assertChatShellFixedAtStart proves a chat-default server with Chat configured
// serves the chat shell for any ?ui= query, and a blocks-default one stays
// blocks even when the query asks for chat.
func assertChatShellFixedAtStart(t *testing.T, client *http.Client, sid string) {
	t.Helper()
	sharedHub := NewHub(4)
	cs := newP3ChatServer(t, sharedHub, nil, t.TempDir(), sid)

	srvChatDef := NewServer(NewVirtualTerminal(80, 24), 80, 24, ServerOptions{
		SessionID: func() string { return sid },
		DefaultUI: "chat",
		Plane:     PlaneChat,
		Chat:      cs,
		ChatHub:   sharedHub,
		Logger:    discardLogger(),
	})
	t.Cleanup(func() { _ = srvChatDef.Close() })
	ts2 := httptest.NewServer(srvChatDef.Handler())
	t.Cleanup(ts2.Close)
	assertChatShellServedForAnyQuery(t, client, ts2)

	srvBlocksDef := NewServer(NewVirtualTerminal(80, 24), 80, 24, ServerOptions{
		SessionID: func() string { return sid },
		DefaultUI: "blocks",
		Plane:     PlaneBlocks,
		Chat:      cs,
		ChatHub:   sharedHub,
		Logger:    discardLogger(),
	})
	t.Cleanup(func() { _ = srvBlocksDef.Close() })
	ts3 := httptest.NewServer(srvBlocksDef.Handler())
	t.Cleanup(ts3.Close)
	assertBlocksShellServedForAnyQuery(t, client, ts3)
}

// assertChatShellServedForAnyQuery proves a chat-default server serves the chat
// shell with a CSP-matching style nonce regardless of the ?ui= query.
func assertChatShellServedForAnyQuery(t *testing.T, client *http.Client, ts *httptest.Server) {
	t.Helper()
	for _, path := range []string{"/s/sess-1", "/s/sess-1?ui=blocks", "/s/sess-1?ui=cells", "/s/sess-1?ui=bogus"} {
		code, hdr, body := p3HTTPGet(t, client, ts.URL+path, nil)
		if code != http.StatusOK || !bytes.Contains(body, []byte(`id="gchat-app"`)) {
			t.Errorf("DefaultUI=chat GET %s = %d: did not serve chat shell", path, code)
			continue
		}
		if !bytes.Contains(body, []byte(`data-plane="chat"`)) {
			t.Errorf("DefaultUI=chat GET %s: missing data-plane=chat", path)
		}
		// Inline <style>/<script> nonce matches the per-response CSP nonce.
		assertStyleNonceMatchesCSP(t, path, hdr.Get("Content-Security-Policy"), string(body))
	}
}

// assertStyleNonceMatchesCSP checks the inline theme style nonce matches the
// per-response CSP header.
func assertStyleNonceMatchesCSP(t *testing.T, path, csp, body string) {
	t.Helper()
	m := regexp.MustCompile(`<style nonce="([^"]+)" id="gchat-theme">`).FindStringSubmatch(body)
	if len(m) != 2 || m[1] == "" || !strings.Contains(csp, "nonce-"+m[1]) {
		t.Errorf("DefaultUI=chat GET %s: style nonce does not match CSP header: m=%v csp=%q", path, m, csp)
	}
}

// assertBlocksShellServedForAnyQuery proves a blocks-default server stays blocks
// even when the query asks for chat.
func assertBlocksShellServedForAnyQuery(t *testing.T, client *http.Client, ts *httptest.Server) {
	t.Helper()
	for _, path := range []string{"/s/sess-1", "/s/sess-1?ui=chat"} {
		_, _, body := p3HTTPGet(t, client, ts.URL+path, nil)
		if bytes.Contains(body, []byte(`id="gchat-app"`)) {
			t.Errorf("DefaultUI=blocks GET %s rendered the chat shell", path)
		}
	}
}

// --- End-to-end D9 attachment flow through webui + chat.Server --------------

func buildP3Multipart(t *testing.T, field, filename string, content []byte) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	part, err := w.CreateFormFile(field, filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), w.FormDataContentType()
}

// p3AttachmentEnv bundles the state shared across the attachment e2e assertions.
type p3AttachmentEnv struct {
	ts     *httptest.Server
	store  *ChatImageStore
	cs     *chat.Server
	root   string
	client *http.Client
	sid    string
	token  string
	png    []byte
	mpBody []byte
	mpCT   string
}

func newP3AttachmentEnv(t *testing.T) *p3AttachmentEnv {
	t.Helper()
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(tmpHome, ".cache"))

	sid := "sess-1"
	root := t.TempDir()
	sharedHub := NewHub(8)
	store := NewChatImageStore()
	cs := newP3ChatServer(t, sharedHub, store, root, sid)

	srv := NewServer(NewVirtualTerminal(80, 24), 80, 24, ServerOptions{
		SessionID: func() string { return sid },
		DefaultUI: "chat",
		Plane:     PlaneChat,
		Chat:      cs,
		ChatHub:   sharedHub,
		Logger:    discardLogger(),
	})
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	stream, cancelStream := openP3ChatSSE(t, ts, "/events?plane=chat&s="+url.QueryEscape(sid))
	t.Cleanup(cancelStream)
	helloEnv := stream.nextMatching(t, func(e chat.Envelope) bool { return e.T == chat.TypeChatHelloAck })
	var hello chat.HelloAckData
	if err := json.Unmarshal(helloEnv.Data, &hello); err != nil {
		t.Fatalf("decode hello_ack: %v", err)
	}

	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0xAB}, 96)...)
	mpBody, mpCT := buildP3Multipart(t, "file", "../..my photo.PNG.", png)
	return &p3AttachmentEnv{
		ts:     ts,
		store:  store,
		cs:     cs,
		root:   root,
		client: &http.Client{Timeout: 10 * time.Second},
		sid:    sid,
		token:  hello.ClientToken,
		png:    png,
		mpBody: mpBody,
		mpCT:   mpCT,
	}
}

func (e *p3AttachmentEnv) post(t *testing.T, target string, body []byte, ct, token string, extra map[string]string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, e.ts.URL+target, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", ct)
	if token != "" {
		req.Header.Set("X-Goa-Client-Token", token)
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", target, err)
	}
	b, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatalf("read POST %s body: %v", target, err)
	}
	return resp, b
}

func TestChatAttachmentEndToEndWebUI(t *testing.T) {
	env := newP3AttachmentEnv(t)
	assertAttachmentUploadGuards(t, env)
	ref := assertAttachmentUploadSucceeds(t, env)
	assertAttachmentDownload(t, env, ref)
	assertAttachmentRejectsBadMagic(t, env)
	assertStoredImageRefParity(t, env)
}

func assertAttachmentUploadGuards(t *testing.T, env *p3AttachmentEnv) {
	t.Helper()
	// Cross-origin POST refused by webui originGuard before reaching chat.
	respX, _ := env.post(t, "/chat/attachments?s="+env.sid, env.mpBody, env.mpCT, env.token, map[string]string{"Origin": "https://evil.example"})
	if respX.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin upload status = %d, want 403", respX.StatusCode)
	}
	// Missing token -> 401 client_token_required JSON error.
	respNoTok, bodyNoTok := env.post(t, "/chat/attachments?s="+env.sid, env.mpBody, env.mpCT, "", nil)
	if respNoTok.StatusCode != http.StatusUnauthorized || !bytes.Contains(bodyNoTok, []byte("client_token_required")) {
		t.Fatalf("no-token upload = %d %s, want 401 client_token_required", respNoTok.StatusCode, bodyNoTok)
	}
}

func assertAttachmentUploadSucceeds(t *testing.T, env *p3AttachmentEnv) chat.AttachmentRef {
	t.Helper()
	// Valid PNG upload (filename is NOT trusted for extension/MIME).
	respUp, bodyUp := env.post(t, "/chat/attachments?s="+url.QueryEscape(env.sid), env.mpBody, env.mpCT, env.token, nil)
	if respUp.StatusCode != http.StatusOK {
		t.Fatalf("valid upload status = %d body=%s", respUp.StatusCode, bodyUp)
	}
	if ct := respUp.Header.Get("X-Content-Type-Options"); ct != "nosniff" {
		t.Errorf("upload response missing nosniff: %q", ct)
	}
	var ref chat.AttachmentRef
	if err := json.Unmarshal(bodyUp, &ref); err != nil {
		t.Fatalf("upload response JSON (%s): %v", bodyUp, err)
	}
	if matched, _ := regexp.MatchString(`^[0-9a-f]{32}$`, ref.AttachmentID); !matched {
		t.Fatalf("attachment_id = %q, want 32 lowercase hex (opaque D9 id)", ref.AttachmentID)
	}
	if ref.MIME != "image/png" || ref.SizeBytes != int64(len(env.png)) {
		t.Errorf("ref MIME/size = %q/%d, want image/png/%d", ref.MIME, ref.SizeBytes, len(env.png))
	}
	if ref.Name != "my photo.PNG" {
		t.Errorf("sanitized ref.Name = %q, want %q", ref.Name, "my photo.PNG")
	}
	wantURL := "/chat/attachments/" + ref.AttachmentID + "?s=" + url.QueryEscape(env.sid)
	if ref.URL != wantURL {
		t.Errorf("ref.URL = %q, want %q (no filesystem path leak)", ref.URL, wantURL)
	}
	return ref
}

func assertAttachmentDownload(t *testing.T, env *p3AttachmentEnv, ref chat.AttachmentRef) {
	t.Helper()
	// Serve back bytes with fixed MIME, nosniff, inline disposition, private cache.
	codeGet, hdrGet, gotBytes := p3HTTPGet(t, env.client, env.ts.URL+ref.URL, nil)
	if codeGet != http.StatusOK {
		t.Fatalf("GET attachment status = %d body=%s", codeGet, gotBytes)
	}
	if !bytes.Equal(gotBytes, env.png) {
		t.Errorf("served attachment bytes mismatch: got %d bytes, want %d", len(gotBytes), len(env.png))
	}
	assertAttachmentDownloadHeaders(t, hdrGet)
}

func assertAttachmentDownloadHeaders(t *testing.T, hdr http.Header) {
	t.Helper()
	if hdr.Get("Content-Type") != "image/png" || hdr.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("GET attachment Content-Type=%q nosniff=%q", hdr.Get("Content-Type"), hdr.Get("X-Content-Type-Options"))
	}
	if hdr.Get("Cache-Control") != "private, max-age=3600" || !strings.Contains(hdr.Get("Content-Disposition"), "inline") {
		t.Errorf("GET attachment cache/disposition: cache=%q disp=%q", hdr.Get("Cache-Control"), hdr.Get("Content-Disposition"))
	}
}

func assertAttachmentRejectsBadMagic(t *testing.T, env *p3AttachmentEnv) {
	t.Helper()
	// Bad magic upload rejected with 415 unsupported_media_type and leaves no file on disk.
	filesBefore, err := os.ReadDir(env.store.Dir())
	if err != nil {
		t.Fatal(err)
	}
	badBody, badCT := buildP3Multipart(t, "file", "evil.png", []byte("<svg><script>alert(1)</script></svg>"))
	respBad, bodyBad := env.post(t, "/chat/attachments?s="+env.sid, badBody, badCT, env.token, nil)
	if respBad.StatusCode != http.StatusUnsupportedMediaType || !bytes.Contains(bodyBad, []byte("unsupported_media_type")) {
		t.Fatalf("SVG-as-png upload = %d %s, want 415 unsupported_media_type", respBad.StatusCode, bodyBad)
	}
	filesAfter, err := os.ReadDir(env.store.Dir())
	if err != nil {
		t.Fatal(err)
	}
	if len(filesAfter) != len(filesBefore) {
		t.Fatalf("rejected upload left files on disk: before=%d after=%d", len(filesBefore), len(filesAfter))
	}
}

func assertStoredImageRefParity(t *testing.T, env *p3AttachmentEnv) {
	t.Helper()
	// RefForStoredImagePath parity and dedup for store-produced paths.
	storedPath, storedSize, err := env.store.Store(bytes.NewReader(env.png))
	if err != nil {
		t.Fatalf("store.Store: %v", err)
	}
	refA, okA := env.cs.RefForStoredImagePath(storedPath)
	if !okA || refA.MIME != "image/png" || refA.SizeBytes != storedSize || refA.AttachmentID == "" {
		t.Fatalf("RefForStoredImagePath = (%+v, %v)", refA, okA)
	}
	refB, okB := env.cs.RefForStoredImagePath(storedPath)
	if !okB || refB.AttachmentID != refA.AttachmentID {
		t.Fatalf("RefForStoredImagePath not deduplicated by canonical path: %+v vs %+v", refA, refB)
	}
	assertAttachmentPromptResolve(t, env, refA)
	// Non-image path refused by RefForStoredImagePath.
	if _, ok := env.cs.RefForStoredImagePath(filepath.Join(env.root, "not-an-image.txt")); ok {
		t.Error("RefForStoredImagePath accepted nonexistent file")
	}
}

func assertAttachmentPromptResolve(t *testing.T, env *p3AttachmentEnv, refA chat.AttachmentRef) {
	t.Helper()
	resolved, err := env.cs.ResolveForPrompt([]string{refA.AttachmentID}, env.sid)
	if err != nil || len(resolved) != 1 || resolved[0].Ref.AttachmentID != refA.AttachmentID {
		t.Fatalf("ResolveForPrompt = (%+v, %v)", resolved, err)
	}
	if resolved[0].Path == "" || filepath.Ext(resolved[0].Path) != ".png" {
		t.Errorf("ResolveForPrompt Path = %q", resolved[0].Path)
	}
}

// --- Deterministic SSE test client for webui integration --------------------

type p3SSEStream struct {
	ctx    context.Context
	resp   *http.Response
	cancel context.CancelFunc
	events chan chat.Envelope
	done   chan struct{}
	once   sync.Once
}

func openP3ChatSSE(t *testing.T, ts *httptest.Server, pathAndQuery string) (*p3SSEStream, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+pathAndQuery, nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	req.Header.Set("Accept", "text/event-stream")
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		cancel()
		t.Fatalf("open chat SSE %s: %v", pathAndQuery, err)
	}
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		cancel()
		t.Fatalf("open chat SSE %s: status %d body %s", pathAndQuery, resp.StatusCode, b)
	}
	s := &p3SSEStream{
		ctx:    ctx,
		resp:   resp,
		cancel: cancel,
		events: make(chan chat.Envelope, 64),
		done:   make(chan struct{}),
	}
	go s.readLoop()
	stop := func() {
		s.once.Do(func() {
			cancel()
			_ = resp.Body.Close()
		})
		select {
		case <-s.done:
		case <-time.After(3 * time.Second):
		}
	}
	return s, stop
}

func (s *p3SSEStream) readLoop() {
	defer close(s.done)
	defer close(s.events)
	defer s.resp.Body.Close()
	r := bufio.NewReader(s.resp.Body)
	var dataLines []string
	flush := func() bool {
		if len(dataLines) == 0 {
			return true
		}
		raw := strings.Join(dataLines, "\n")
		dataLines = dataLines[:0]
		var env chat.Envelope
		if err := json.Unmarshal([]byte(raw), &env); err != nil {
			return true // comment/keepalive/non-envelope payload ignored
		}
		select {
		case s.events <- env:
			return true
		case <-s.ctx.Done():
			return false
		}
	}
	for {
		line, err := r.ReadString('\n')
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "" {
			if !flush() {
				return
			}
		} else if strings.HasPrefix(trimmed, "data:") {
			v := strings.TrimPrefix(trimmed, "data:")
			v = strings.TrimPrefix(v, " ")
			dataLines = append(dataLines, v)
		}
		if err != nil {
			_ = flush()
			return
		}
	}
}

func (s *p3SSEStream) nextMatching(t *testing.T, pred func(chat.Envelope) bool) chat.Envelope {
	t.Helper()
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case env, ok := <-s.events:
			if !ok {
				t.Fatal("chat SSE stream closed before expected event")
			}
			if pred(env) {
				return env
			}
		case <-timeout.C:
			t.Fatal("timed out waiting for expected chat SSE event")
		}
	}
}

func p3Eventually(t *testing.T, budget time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.NewTimer(budget)
	defer deadline.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		if cond() {
			return
		}
		select {
		case <-deadline.C:
			t.Fatalf("condition not met within %s: %s", budget, what)
		case <-tick.C:
		}
	}
}
