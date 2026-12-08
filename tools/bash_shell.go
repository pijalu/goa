// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tools

import (
	"os"
	"os/exec"
	"strings"
)

// buildCommandEnv returns an env slice for exec.Cmd: the current process
// environment overlaid with the caller-provided variables.
func buildCommandEnv(extra map[string]string) []string {
	env := os.Environ()
	for k, v := range extra {
		env = append(env, k+"="+v)
	}
	return env
}

// defaultBashShell is the shell the bash tool uses unless the user explicitly
// opts into the login shell via tools.bash.shell: user (B48). It is resolved at
// package init because the binary differs per platform: /bin/bash on Unix,
// bash.exe (Git for Windows, WSL, MSYS) or cmd.exe on Windows.
var defaultBashShell = defaultShellPath()

// resolveShell maps a tools.bash.shell preference to a shell binary path.
// "" and "bash" (the default) always run the platform shell so the model's
// POSIX commands behave identically no matter which login shell the account
// uses; only "user" honors the login shell ($SHELL / %COMSPEC%), falling back to
// the platform shell when unset. Any unrecognized value fails safe to it too.
func resolveShell(preference string) string {
	if preference == "user" {
		if shell := userLoginShell(); shell != "" {
			return shell
		}
	}
	return defaultBashShell
}

// shellInvocationArgs returns the flags that make shell run command as a
// one-shot command string. POSIX shells take -c; cmd.exe takes /c; PowerShell
// takes -Command. Choosing by executable name keeps a hand-configured
// tools.bash.shell working on any platform.
func shellInvocationArgs(shell string) []string {
	// Take the basename by hand: filepath.Base only splits the host OS
	// separator, so a Windows path handed to a Linux build (config shared
	// between machines) would not be recognized.
	base := strings.ToLower(shell)
	if i := strings.LastIndexAny(base, `/\\`); i >= 0 {
		base = base[i+1:]
	}
	switch base {
	case "cmd", "cmd.exe":
		return []string{"/c"}
	case "powershell", "powershell.exe", "pwsh", "pwsh.exe":
		return []string{"-NoProfile", "-Command"}
	default:
		return []string{"-c"}
	}
}

// shellPath resolves the configured shell preference to a binary path.
func (t *BashTool) shellPath() string {
	return resolveShell(t.Shell)
}

func newBashCommand(shell, command string) *exec.Cmd {
	args := append(shellInvocationArgs(shell), command)
	cmd := exec.Command(shell, args...)
	// Never let Wait block on a pipe held by a surviving descendant; see
	// processWaitDelay.
	cmd.WaitDelay = processWaitDelay
	return configureProcessGroup(cmd)
}

// exitCode extracts the exit code from an exec error.
func exitCode(err error) int {
	if err == nil {
		return 0
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		return exitErr.ExitCode()
	}
	return -1
}

// truncateCommand shortens a command for display. The cut is rune-safe so a
// multi-byte character at the boundary never renders as '�'.
func truncateCommand(cmd string, maxLen int) string {
	if maxLen <= 0 {
		return "..."
	}
	if len(cmd) <= maxLen {
		return cmd
	}
	if maxLen <= 3 {
		return string([]rune(cmd)[:maxLen])
	}
	return string([]rune(cmd)[:maxLen-3]) + "..."
}
