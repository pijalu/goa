// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tools

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/internal/sshsession"
)

// SSHBashTool runs commands on remote hosts over REUSED SSH sessions.
//
// One session per host is established on first use and kept for the lifetime of
// the goa process: the connect cost — including any interactive gate a host
// imposes — is paid once, and every later command rides the same shell. Sessions
// are never persisted, so nothing outlives the process and StopAll tears them
// down on shutdown.
type SSHBashTool struct {
	agentic.BaseTool
	// Manager owns the live sessions. It is created by the host so a TUI reload
	// that rebuilds the tool reuses the same connections instead of leaking them.
	Manager *sshsession.Manager
}

// sshAction is the tool's action discriminator.
type sshAction string

const (
	// sshActionRun executes a command (default).
	sshActionRun sshAction = "run"
	// sshActionConnect establishes the session without running a command, so
	// the login cost is paid up front.
	sshActionConnect sshAction = "connect"
	// sshActionSessions lists configured hosts and live sessions.
	sshActionSessions sshAction = "sessions"
	// sshActionClose ends one host's session.
	sshActionClose sshAction = "close"
)

// sshBashParams is the tool's input.
type sshBashParams struct {
	Action  string          `json:"action,omitempty"`
	HostID  string          `json:"host_id,omitempty"`
	Command string          `json:"command,omitempty"`
	Workdir string          `json:"workdir,omitempty"`
	Timeout int             `json:"timeout,omitempty"`
	Init    []sshInitParams `json:"init,omitempty"`
}

// sshInitParams is one expect/send step supplied by the caller. It lets the
// model describe how to reach a shell when the host is not configured with a
// recipe; the password is never part of it (${password} is substituted in
// memory).
type sshInitParams struct {
	Expect   string `json:"expect,omitempty"`
	Send     string `json:"send,omitempty"`
	Timeout  int    `json:"timeout,omitempty"`
	Optional bool   `json:"optional,omitempty"`
}

// Schema returns the tool schema for ssh_bash.
func (t *SSHBashTool) Schema() agentic.ToolSchema {
	return agentic.ToolSchema{
		Name: "ssh_bash",
		Description: "Run commands on a remote host over a REUSED SSH session: the first call connects (paying any login cost, driven by an optional expect/send init recipe), later calls ride the same shell until the session is closed or goa exits. " +
			"Actions: run (default), connect, sessions, close. Passwords come from config (password_env / password_command) and are never visible to you; in an init step write ${password} to send one.",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action": map[string]any{
					"type":        "string",
					"enum":        []string{string(sshActionRun), string(sshActionConnect), string(sshActionSessions), string(sshActionClose)},
					"description": "run (default) executes command; connect establishes the session; sessions lists hosts and live sessions; close ends one host's session",
				},
				"host_id": map[string]any{
					"type": "string", "description": "host ID from the ssh hosts configuration",
				},
				"command": map[string]any{
					"type": "string", "description": "remote command (required for action=run)",
				},
				"workdir": map[string]any{
					"type": "string", "description": "remote working directory for this command only",
				},
				"timeout": map[string]any{
					"type": "integer", "description": "timeout in seconds for the command (default 60); a timeout closes the session so the next call reconnects",
				},
				"init": map[string]any{
					"type":        "array",
					"description": "login recipe used when this call has to CONNECT: expect/send steps that drive the host's interactive gate to a shell. Ignored when a session is already live.",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"expect":   map[string]any{"type": "string", "description": "regular expression to wait for in the session output"},
							"send":     map[string]any{"type": "string", "description": "bytes to send once it matches; ${password}, ${user}, ${host}, ${port} are substituted, \\n is a newline"},
							"timeout":  map[string]any{"type": "integer", "description": "seconds to wait for expect (default from config, 30)"},
							"optional": map[string]any{"type": "boolean", "description": "continue when expect never appears"},
						},
					},
				},
			},
			"required": []string{"action"},
		},
	}
}

// Execute runs the tool with a background context.
func (t *SSHBashTool) Execute(input string) (string, error) {
	return t.ExecuteContext(context.Background(), input)
}

// ExecuteContext runs the requested action, honouring turn cancellation so a
// stopped turn tears the exchange down instead of leaving it running.
func (t *SSHBashTool) ExecuteContext(ctx context.Context, input string) (string, error) {
	var p sshBashParams
	if err := json.Unmarshal([]byte(input), &p); err != nil {
		return "", sshErr("invalid_input", fmt.Sprintf("Cannot parse parameters: %v", err),
			"Provide valid JSON with an action and, for run, host_id and command.")
	}
	action := sshAction(strings.TrimSpace(p.Action))
	if action == "" {
		action = sshActionRun
	}
	switch action {
	case sshActionSessions:
		return t.sessions(), nil
	case sshActionRun:
		return t.run(ctx, p)
	case sshActionConnect:
		return t.connect(ctx, p)
	case sshActionClose:
		return t.close(p)
	default:
		return "", sshErr("unknown_action", fmt.Sprintf("Unknown action %q", p.Action),
			"Use one of: run, connect, sessions, close.")
	}
}

// manager returns the session manager, reporting a host wiring bug instead of
// panicking inside a tool call.
func (t *SSHBashTool) manager() (*sshsession.Manager, error) {
	if t.Manager == nil {
		return nil, sshErr("not_configured", "No SSH hosts are configured",
			"Add hosts under tools.ssh.hosts in the configuration.")
	}
	return t.Manager, nil
}

// run executes one command on the host's session.
func (t *SSHBashTool) run(ctx context.Context, p sshBashParams) (string, error) {
	if p.HostID == "" || p.Command == "" {
		return "", sshErr("missing_parameter", "host_id and command are required for action=run",
			"Specify host_id and command.")
	}
	mgr, err := t.manager()
	if err != nil {
		return "", err
	}
	timeout := time.Duration(p.Timeout) * time.Second
	res, runErr := mgr.Run(ctx, p.HostID, p.Command, p.Workdir, timeout, toInitSteps(p.Init))
	if runErr != nil {
		return "", classifySSHError(p.HostID, runErr, timeout)
	}
	// The rendered header echoes the command, which may itself contain the
	// password: redact the whole rendering, not just the remote output.
	return mgr.Redact(p.HostID, formatRun(p.HostID, p.Command, res)), nil
}

// connect establishes the session without running a command.
func (t *SSHBashTool) connect(ctx context.Context, p sshBashParams) (string, error) {
	if p.HostID == "" {
		return "", sshErr("missing_parameter", "host_id is required for action=connect", "Specify host_id.")
	}
	mgr, err := t.manager()
	if err != nil {
		return "", err
	}
	stats, connErr := mgr.Connect(ctx, p.HostID, toInitSteps(p.Init))
	if connErr != nil {
		return "", classifySSHError(p.HostID, connErr, 0)
	}
	return fmt.Sprintf("[ssh_bash: %s] session ready\nHost: %s\nReady for: %s\nCommands: %d\n",
		p.HostID, stats.Host, roundDuration(stats.Since), stats.Runs), nil
}

// close ends one host's session.
func (t *SSHBashTool) close(p sshBashParams) (string, error) {
	if p.HostID == "" {
		return "", sshErr("missing_parameter", "host_id is required for action=close", "Specify host_id.")
	}
	mgr, err := t.manager()
	if err != nil {
		return "", err
	}
	if mgr.Close(p.HostID) {
		return fmt.Sprintf("[ssh_bash: close] %s — session closed\n", p.HostID), nil
	}
	return fmt.Sprintf("[ssh_bash: close] %s — no live session\n", p.HostID), nil
}

// sessions lists the configured hosts and the live sessions.
func (t *SSHBashTool) sessions() string {
	mgr, err := t.manager()
	if err != nil {
		return fmt.Sprintf("[ssh_bash: sessions] %v\n", err)
	}
	var b strings.Builder
	hosts := mgr.Hosts()
	fmt.Fprintf(&b, "[ssh_bash: sessions] %d configured host(s)\n", len(hosts))
	live := make(map[string]sshsession.Stats, len(hosts))
	for _, stats := range mgr.Live() {
		live[stats.HostID] = stats
	}
	for _, spec := range hosts {
		state := "no session"
		if stats, ok := live[spec.ID]; ok {
			state = fmt.Sprintf("live %s, %d command(s), last %s ago",
				roundDuration(stats.Since), stats.Runs, roundDuration(stats.LastUsed))
		}
		fmt.Fprintf(&b, "  %s — %s@%s:%d — %s\n", spec.ID, spec.User, spec.Host, spec.Port, state)
	}
	return b.String()
}

// StopAll closes every live session. The host calls it on shutdown, which is
// what bounds session lifetime to the goa process.
func (t *SSHBashTool) StopAll() {
	if t.Manager != nil {
		t.Manager.CloseAll()
	}
}

// formatRun renders one command's result. The session line is what tells the
// reader whether the connect cost was paid on this call.
func formatRun(hostID, command string, res sshsession.Result) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[ssh_bash: %s — %s]\n", hostID, truncateCommand(command, 60))
	fmt.Fprintf(&b, "Session: %s\n", sessionLine(res))
	fmt.Fprintf(&b, "Exit: %d\n", res.ExitCode)
	fmt.Fprintf(&b, "Duration: %.2fs\n", res.Duration.Seconds())
	if res.Output != "" {
		// Remote output is untrusted: raw ESC bytes must never reach the model
		// context or the TUI renderer.
		fmt.Fprintf(&b, "Output:\n%s\n", ansi.Clean(res.Output))
	}
	return b.String()
}

// sessionLine describes how the command reached the host.
func sessionLine(res sshsession.Result) string {
	if res.Connected {
		return "new connection (login recipe applied)"
	}
	if res.Reused {
		return "reused"
	}
	return "unknown"
}

// classifySSHError maps package errors onto tool errors with actionable hints.
// It never includes the host's password: the package does not put one in an
// error in the first place.
func classifySSHError(hostID string, err error, timeout time.Duration) error {
	switch {
	case errors.Is(err, sshsession.ErrHostNotFound):
		return sshErr("host_not_found", fmt.Sprintf("Host %q is not configured: %v", hostID, err),
			"Use action=sessions to list the configured host IDs, or add the host under tools.ssh.hosts.")
	case errors.Is(err, sshsession.ErrTimeout):
		hint := "Raise the timeout, or split the command; a timeout closes the session so the next call reconnects."
		if timeout > 0 {
			hint = fmt.Sprintf("The command exceeded %s. %s", timeout, hint)
		}
		return sshErr("timeout", "SSH command timed out", hint)
	case errors.Is(err, context.Canceled):
		return sshErr("cancelled", "SSH command cancelled", "")
	default:
		return sshErr("ssh_error", err.Error(),
			"Check the host, credentials and the login recipe (init); rerun with action=connect to see the connect failure on its own.")
	}
}

// sshErr builds a ToolError for the tool.
func sshErr(kind, detail, hint string) error {
	return &internal.ToolError{Tool: "ssh_bash", Type: kind, Detail: detail, HintText: hint}
}

// toInitSteps converts tool input into the package's recipe type.
func toInitSteps(params []sshInitParams) []sshsession.InitStep {
	if len(params) == 0 {
		return nil
	}
	steps := make([]sshsession.InitStep, 0, len(params))
	for _, p := range params {
		steps = append(steps, sshsession.InitStep{
			Expect:   p.Expect,
			Send:     p.Send,
			Timeout:  time.Duration(p.Timeout) * time.Second,
			Optional: p.Optional,
		})
	}
	return steps
}

// roundDuration trims a duration for display.
func roundDuration(d time.Duration) time.Duration {
	return d.Round(time.Second)
}

//go:embed sshbash.short.md sshbash.long.md
var sshbashDocs embed.FS

// ShortDoc returns the one-line tool description.
func (t *SSHBashTool) ShortDoc() string { return readDoc(sshbashDocs, "sshbash.short.md") }

// LongDoc returns the detailed tool documentation.
func (t *SSHBashTool) LongDoc() string { return readDoc(sshbashDocs, "sshbash.long.md") }

// Examples returns sample invocations.
func (t *SSHBashTool) Examples() []string {
	return []string{
		`{"action": "run", "host_id": "prod-web", "command": "uptime"}`,
		`{"action": "connect", "host_id": "gateway", "init": [{"expect": "Press ENTER", "send": "\\n"}, {"expect": "Continuing in \\d+ sec", "send": "\\n", "timeout": 75}]}`,
		`{"action": "sessions"}`,
		`{"action": "close", "host_id": "prod-web"}`,
	}
}

// IsRetryable reports whether a failed call may be retried. A session failure is
// not blindly retryable: the command may have run.
func (t *SSHBashTool) IsRetryable(error) bool { return false }
