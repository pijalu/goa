// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tools

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"time"

	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/ansi"
)

// SSHHostConfig holds SSH connection parameters.
type SSHHostConfig struct {
	ID      string `yaml:"id"`
	Host    string `yaml:"host"`
	Port    int    `yaml:"port"`
	User    string `yaml:"user"`
	KeyFile string `yaml:"key_file"`
}

// SSHBashTool executes commands on remote hosts via the system ssh binary.
type SSHBashTool struct {
	Hosts []SSHHostConfig
}

// Schema returns the tool schema for ssh_bash.
func (t *SSHBashTool) Schema() agentic.ToolSchema {
	return agentic.ToolSchema{
		Name:        "ssh_bash",
		Description: "Run a remote SSH command.",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"host_id": map[string]any{
					"type": "string", "description": "host ID from SSH config",
				},
				"command": map[string]any{
					"type": "string", "description": "remote command",
				},
				"timeout": map[string]any{
					"type": "integer", "description": "timeout in seconds",
				},
				"workdir": map[string]any{
					"type": "string", "description": "remote working directory",
				},
			},
			"required": []string{"host_id", "command"},
		},
	}
}

// sshBashParams holds the parsed input for SSHBashTool.
type sshBashParams struct {
	HostID  string `json:"host_id"`
	Command string `json:"command"`
	Workdir string `json:"workdir"`
	Timeout int    `json:"timeout"`
}

// Execute runs a command on a remote host via SSH.
func (t *SSHBashTool) Execute(input string) (string, error) {
	return t.ExecuteContext(context.Background(), input)
}

// ExecuteContext runs an SSH command and cancels the local ssh process when the
// caller stops the turn or the requested timeout expires. CommandContext waits
// for the process after cancellation, so no command goroutine is left behind.
func (t *SSHBashTool) ExecuteContext(ctx context.Context, input string) (string, error) {
	var p sshBashParams
	if err := json.Unmarshal([]byte(input), &p); err != nil {
		return "", &internal.ToolError{
			Tool: "ssh_bash", Type: "invalid_input",
			Detail:   fmt.Sprintf("Cannot parse parameters: %v", err),
			HintText: "Ensure your input is valid JSON with the required fields.",
		}
	}
	hostID := p.HostID
	cmdStr := p.Command
	workdir := p.Workdir
	timeoutSec := p.Timeout

	if hostID == "" || cmdStr == "" {
		return "", &internal.ToolError{
			Tool: "ssh_bash", Type: "missing_parameter",
			Detail:   "Both host_id and command are required",
			HintText: "Specify host_id and command parameters.",
		}
	}

	// Look up host config
	hostConfig := t.findHost(hostID)
	if hostConfig == nil {
		return "", &internal.ToolError{
			Tool: "ssh_bash", Type: "host_not_found",
			Detail:   fmt.Sprintf("Host %q not found in SSH configuration", hostID),
			HintText: "Check the host ID or add it to tools.ssh.hosts in the config.",
		}
	}

	// Build SSH command
	sshArgs := t.buildSSHArgs(hostConfig, cmdStr, workdir)
	if len(sshArgs) == 0 {
		return "", &internal.ToolError{
			Tool: "ssh_bash", Type: "config_error",
			Detail:   "Failed to build SSH arguments",
			HintText: "Check the SSH host configuration.",
		}
	}

	// Execute under a watchdog we own: CommandContext would kill only the
	// direct ssh process, so a local descendant that inherited the output pipe
	// could keep the call (and the turn) blocked long after the timeout fired.
	// Owning the process group lets the timeout kill the whole tree, and
	// WaitDelay bounds the wait for the pipes afterwards.
	runCtx := ctx
	cancel := func() {}
	if timeoutSec > 0 {
		runCtx, cancel = context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
	}
	defer cancel()
	start := time.Now()
	cmd := exec.CommandContext(runCtx, "ssh", sshArgs...)
	result := runSSHCommand(runCtx, cmd)
	if ctx.Err() != nil {
		return "", &internal.ToolError{
			Tool: "ssh_bash", Type: "cancelled",
			Detail: fmt.Sprintf("SSH command cancelled: %v", ctx.Err()),
		}
	}
	if runCtx.Err() == context.DeadlineExceeded {
		return "", &internal.ToolError{
			Tool: "ssh_bash", Type: "timeout",
			Detail:   fmt.Sprintf("SSH command timed out after %ds", timeoutSec),
			HintText: "Increase the timeout value or check connectivity to the remote host.",
		}
	}

	duration := time.Since(start)

	var buf bytes.Buffer
	fmt.Fprintf(&buf, "[ssh_bash: %s — %s]\n", hostID, truncateCommand(cmdStr, 60))
	fmt.Fprintf(&buf, "Exit: %d\n", exitCode(result.err))
	fmt.Fprintf(&buf, "Duration: %.2fs\n", duration.Seconds())
	if len(result.output) > 0 {
		// Clean: remote command output is untrusted — raw ESC bytes must
		// never reach the model context or the TUI renderer.
		fmt.Fprintf(&buf, "Output:\n%s\n", ansi.Clean(string(result.output)))
	}

	return buf.String(), nil
}

var _ agentic.ContextTool = (*SSHBashTool)(nil)

// runSSHCommand runs cmd to completion, its timeout, or its cancellation, and
// always reaps it before returning: the process group is killed, then Wait is
// awaited so no goroutine and no zombie is left behind. Output keeps stdout
// before stderr, matching the documented result format.
func runSSHCommand(runCtx context.Context, cmd *exec.Cmd) execResult {
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = processWaitDelay
	configureProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		return execResult{err: err}
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var runErr error
	select {
	case runErr = <-done:
	case <-runCtx.Done():
		killProcessTree(cmd)
		runErr = <-done
	}
	output := append(stdout.Bytes(), stderr.Bytes()...)
	if errors.Is(runErr, exec.ErrWaitDelay) {
		// A descendant kept the pipe open after the child exited; the child
		// itself finished, so this is not a failure of the command.
		runErr = nil
	}
	return execResult{output: output, err: runErr}
}

func (t *SSHBashTool) IsRetryable(err error) bool { return false }

//go:embed sshbash.short.md sshbash.long.md
var sshbashDocs embed.FS

func (t *SSHBashTool) ShortDoc() string { return readDoc(sshbashDocs, "sshbash.short.md") }
func (t *SSHBashTool) LongDoc() string  { return readDoc(sshbashDocs, "sshbash.long.md") }

func (t *SSHBashTool) Examples() []string {
	return []string{
		`{"host_id": "prod-web", "command": "uptime"}`,
		`{"host_id": "dev-server", "command": "ls -la /var/log", "workdir": "/home/app"}`,
	}
}

// findHost looks up a host by ID.
func (t *SSHBashTool) findHost(id string) *SSHHostConfig {
	for i := range t.Hosts {
		if t.Hosts[i].ID == id {
			return &t.Hosts[i]
		}
	}
	return nil
}

// execResult holds the SSH command execution result.
type execResult struct {
	output []byte
	err    error
}

// buildSSHArgs constructs the SSH command arguments.
func (t *SSHBashTool) buildSSHArgs(host *SSHHostConfig, cmdStr, workdir string) []string {
	var args []string
	args = append(args, "-q")
	args = append(args, "-o", "StrictHostKeyChecking=yes")
	args = append(args, "-o", "ConnectTimeout=5")
	args = append(args, "-o", "ServerAliveInterval=5")

	if host.Port > 0 && host.Port != 22 {
		args = append(args, "-p", fmt.Sprintf("%d", host.Port))
	}
	if host.KeyFile != "" {
		args = append(args, "-i", host.KeyFile)
	}

	target := host.Host
	if host.User != "" {
		target = host.User + "@" + target
	}
	args = append(args, target)

	remoteCmd := cmdStr
	if workdir != "" {
		remoteCmd = fmt.Sprintf("cd %s && %s", workdir, cmdStr)
	}
	args = append(args, remoteCmd)

	return args
}
