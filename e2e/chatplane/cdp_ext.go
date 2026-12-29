// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

//go:build e2e

// Extended CDP surfaces used by the WebUI fix acceptance tests: screenshots,
// viewport/color-scheme emulation, target enumeration, adopting a tab opened
// by a target=_blank link, and file-input attachment. Kept in a separate file
// from the core CDP client so both stay under the repository file-size cap.

package chatplane

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// screenshot captures the visible viewport as PNG and writes it to path.
func (p *page) screenshot(path string) error {
	raw, err := p.br.client.call("Page.captureScreenshot", map[string]any{
		"format": "png", "fromSurface": true,
	}, p.sessID)
	if err != nil {
		return fmt.Errorf("Page.captureScreenshot: %w", err)
	}
	var res struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(raw, &res); err != nil || res.Data == "" {
		return fmt.Errorf("captureScreenshot decode: %v", err)
	}
	png, err := base64.StdEncoding.DecodeString(res.Data)
	if err != nil {
		return fmt.Errorf("screenshot base64: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, png, 0o644)
}

// setViewport resizes the page viewport for responsive-layout assertions.
func (p *page) setViewport(width, height int, mobile bool) error {
	_, err := p.br.client.call("Emulation.setDeviceMetricsOverride", map[string]any{
		"width": width, "height": height, "deviceScaleFactor": 1, "mobile": mobile,
	}, p.sessID)
	return err
}

// emulateColorScheme overrides prefers-color-scheme for the page.
func (p *page) emulateColorScheme(scheme string) error {
	_, err := p.br.client.call("Emulation.setEmulatedMedia", map[string]any{
		"features": []map[string]any{{"name": "prefers-color-scheme", "value": scheme}},
	}, p.sessID)
	return err
}

// cdpTarget is one entry from Target.getTargets.
type cdpTarget struct {
	TargetID string `json:"targetId"`
	Type     string `json:"type"`
	URL      string `json:"url"`
	Title    string `json:"title"`
}

func (b *browser) targets() ([]cdpTarget, error) {
	raw, err := b.client.call("Target.getTargets", map[string]any{}, "")
	if err != nil {
		return nil, err
	}
	var res struct {
		TargetInfos []cdpTarget `json:"targetInfos"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	return res.TargetInfos, nil
}

// knownTargetIDs snapshots the currently registered page target ids.
func (b *browser) knownTargetIDs() map[string]bool {
	out := make(map[string]bool)
	b.mu.Lock()
	defer b.mu.Unlock()
	for id := range b.pages {
		out[id] = true
	}
	return out
}

// attachPage adopts an already-existing page target (for example a tab opened
// by a target=_blank link) into the shared page registry.
func (b *browser) attachPage(targetID string) (*page, error) {
	raw, err := b.client.call("Target.attachToTarget", map[string]any{
		"targetId": targetID, "flatten": true,
	}, "")
	if err != nil {
		return nil, fmt.Errorf("Target.attachToTarget(%s): %w", targetID, err)
	}
	var att struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(raw, &att); err != nil || att.SessionID == "" {
		return nil, fmt.Errorf("attach decode: %v", err)
	}
	pg := &page{br: b, targetID: targetID, sessID: att.SessionID}
	b.mu.Lock()
	b.pages[pg.targetID] = pg
	b.bySess[pg.sessID] = pg
	b.mu.Unlock()
	if err := pg.enableDomains(); err != nil {
		_ = pg.close()
		return nil, err
	}
	if _, err := b.client.call("Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": initScript}, pg.sessID); err != nil {
		_ = pg.close()
		return nil, err
	}
	// A target adopted after its document already parsed never ran the init
	// script: addScriptToEvaluateOnNewDocument only applies from the next
	// document onward. Reload once so every assertion made through this handle
	// (CSP reports, console errors, fetch/WS capture) sees a fully installed
	// probe, and so it covers the page load itself rather than only later calls.
	if err := pg.reloadForProbe(); err != nil {
		_ = pg.close()
		return nil, err
	}
	return pg, nil
}

// enableDomains turns on the CDP domains the page helpers rely on.
func (p *page) enableDomains() error {
	for _, m := range []string{"Page.enable", "Runtime.enable", "DOM.enable", "Network.enable"} {
		if _, err := p.br.client.call(m, map[string]any{}, p.sessID); err != nil {
			return fmt.Errorf("%s: %w", m, err)
		}
	}
	return nil
}

// reloadForProbe reloads the document when the init probe is absent, which is
// the case for any target adopted after its document finished parsing.
func (p *page) reloadForProbe() error {
	if p.evalBool(`!!window.__w5`) {
		return nil
	}
	if _, err := p.br.client.call("Page.reload", map[string]any{"ignoreCache": false}, p.sessID); err != nil {
		return fmt.Errorf("Page.reload: %w", err)
	}
	return p.waitFor("init probe installed after reload", 20*time.Second, `!!window.__w5`)
}

// newTargetFor returns the first page target that did not exist in `before`,
// whose URL contains urlSubstr, or nil when none has appeared yet.
func (b *browser) newTargetFor(urlSubstr string, before map[string]bool) (*cdpTarget, error) {
	targets, err := b.targets()
	if err != nil {
		return nil, err
	}
	for i := range targets {
		t := targets[i]
		if t.Type != "page" || before[t.TargetID] || !strings.Contains(t.URL, urlSubstr) {
			continue
		}
		return &t, nil
	}
	return nil, nil
}

// waitNewPage waits for a page target that did not exist in `before` and whose
// URL contains urlSubstr, then attaches to it.
func (b *browser) waitNewPage(urlSubstr string, before map[string]bool, timeout time.Duration) (*page, error) {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		target, err := b.newTargetFor(urlSubstr, before)
		if err == nil && target != nil {
			pg, attachErr := b.attachPage(target.TargetID)
			if attachErr == nil {
				return pg, nil
			}
			lastErr = attachErr
		} else if err != nil {
			lastErr = err
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil, fmt.Errorf("timeout after %s waiting for new tab containing %q (lastErr=%v)", timeout, urlSubstr, lastErr)
}

func (p *page) setFileInput(sel, filePath string) error {
	docRaw, err := p.br.client.call("DOM.getDocument", map[string]any{"depth": 0}, p.sessID)
	if err != nil {
		return err
	}
	var docRes struct {
		Root struct {
			NodeID int `json:"nodeId"`
		} `json:"root"`
	}
	if err := json.Unmarshal(docRaw, &docRes); err != nil {
		return err
	}
	qRaw, err := p.br.client.call("DOM.querySelector", map[string]any{
		"nodeId": docRes.Root.NodeID, "selector": sel,
	}, p.sessID)
	if err != nil {
		return err
	}
	var qRes struct {
		NodeID int `json:"nodeId"`
	}
	if err := json.Unmarshal(qRaw, &qRes); err != nil || qRes.NodeID == 0 {
		return fmt.Errorf("DOM.querySelector %s failed: %v", sel, err)
	}
	_, err = p.br.client.call("DOM.setFileInputFiles", map[string]any{
		"nodeId": qRes.NodeID, "files": []string{filePath},
	}, p.sessID)
	return err
}
