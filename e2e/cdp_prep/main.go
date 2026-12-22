// Command cdp_prep prepares an agent-browser owned Chromium page for e2e input:
// foregrounds the page target, enables focus emulation, and explicitly grants
// only the requested browser permissions (none by default). It never reloads the
// page and never touches targets outside the page's origin.
//
// Usage:
//
//	cdp_prep --ws <browser-cdp-ws-url> --url <page-url> [--permissions p1,p2]
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

type targetInfo struct {
	Type     string `json:"type"`
	URL      string `json:"url"`
	TargetID string `json:"targetId"`
}

func originOf(pageURL string) string {
	u, err := url.Parse(pageURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// pickPageTarget matches the exact page URL first, then the same origin only.
func pickPageTarget(infos []targetInfo, pageURL string) string {
	origin := originOf(pageURL)
	fallback := ""
	for _, t := range infos {
		if t.Type != "page" {
			continue
		}
		if t.URL == pageURL {
			return t.TargetID
		}
		if origin != "" && originOf(t.URL) == origin && fallback == "" {
			fallback = t.TargetID
		}
	}
	return fallback
}

func parsePermissions(csv string) []string {
	out := []string{}
	for _, p := range strings.Split(csv, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

type client struct {
	conn    *websocket.Conn
	mu      sync.Mutex
	nextID  int
	pending map[int]chan cdpResult
}

type cdpResult struct {
	result json.RawMessage
	err    error
}

func dial(wsURL string) (*client, error) {
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		return nil, err
	}
	c := &client{conn: conn, pending: map[int]chan cdpResult{}}
	go c.readLoop()
	return c, nil
}

func (c *client) readLoop() {
	for {
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			return
		}
		var msg struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}
		c.mu.Lock()
		ch := c.pending[msg.ID]
		delete(c.pending, msg.ID)
		c.mu.Unlock()
		if ch == nil {
			continue
		}
		if msg.Error != nil {
			ch <- cdpResult{err: fmt.Errorf("%s", msg.Error.Message)}
			continue
		}
		ch <- cdpResult{result: msg.Result}
	}
}

func (c *client) call(method string, params map[string]any, session string) (json.RawMessage, error) {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan cdpResult, 1)
	c.pending[id] = ch
	c.mu.Unlock()

	if params == nil {
		params = map[string]any{}
	}
	payload := map[string]any{"id": id, "method": method, "params": params}
	if session != "" {
		payload["sessionId"] = session
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	if err := c.conn.WriteMessage(websocket.TextMessage, raw); err != nil {
		return nil, err
	}
	select {
	case res := <-ch:
		return res.result, res.err
	case <-time.After(15 * time.Second):
		return nil, fmt.Errorf("timeout: %s", method)
	}
}

func run(wsURL, pageURL, permCSV string) error {
	c, err := dial(wsURL)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	defer func() { _ = c.conn.Close() }()

	raw, err := c.call("Target.getTargets", nil, "")
	if err != nil {
		return fmt.Errorf("Target.getTargets: %w", err)
	}
	var targets struct {
		Infos []targetInfo `json:"targetInfos"`
	}
	if err := json.Unmarshal(raw, &targets); err != nil {
		return err
	}
	tid := pickPageTarget(targets.Infos, pageURL)
	if tid == "" {
		return fmt.Errorf("no page target matching %s", pageURL)
	}
	raw, err = c.call("Target.attachToTarget", map[string]any{"targetId": tid, "flatten": true}, "")
	if err != nil {
		return fmt.Errorf("Target.attachToTarget: %w", err)
	}
	var attached struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(raw, &attached); err != nil || attached.SessionID == "" {
		return fmt.Errorf("attach session decode: %v", err)
	}
	sid := attached.SessionID

	if _, err := c.call("Page.bringToFront", map[string]any{}, sid); err != nil {
		return fmt.Errorf("Page.bringToFront: %w", err)
	}
	if _, err := c.call("Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true}, sid); err != nil {
		return fmt.Errorf("Emulation.setFocusEmulationEnabled: %w", err)
	}
	perms := parsePermissions(permCSV)
	grant := map[string]any{"permissions": perms}
	if o := originOf(pageURL); o != "" {
		grant["origin"] = o
	}
	if _, err := c.call("Browser.grantPermissions", grant, ""); err != nil {
		return fmt.Errorf("Browser.grantPermissions: %w", err)
	}

	out, _ := json.Marshal(map[string]any{
		"target_id":        tid,
		"origin":           originOf(pageURL),
		"granted":          perms,
		"brought_to_front": true,
		"focus_emulation":  true,
	})
	fmt.Println(string(out))
	return nil
}

func main() {
	ws := flag.String("ws", "", "browser CDP websocket URL (agent-browser get cdp-url)")
	page := flag.String("url", "", "owned page URL")
	perms := flag.String("permissions", "", "comma-separated permissions to grant")
	flag.Parse()
	if *ws == "" || *page == "" {
		fmt.Fprintln(os.Stderr, "usage: cdp_prep --ws <ws-url> --url <page-url> [--permissions p1,p2]")
		os.Exit(2)
	}
	if err := run(*ws, *page, *perms); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
