//go:build !windows

// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tools

import (
	"os"
	"os/exec"
	"syscall"
)

// configureProcessGroup puts the command in its own process group so that a
// timeout can kill the entire process tree, not just the direct child.
func configureProcessGroup(cmd *exec.Cmd) *exec.Cmd {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	return cmd
}

// killProcessTree kills the command and any processes it spawned by sending
// SIGKILL to its process group.
func killProcessTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = cmd.Process.Kill()
}

// defaultShellPath is the shell the bash tool runs when tools.bash.shell is not
// set to "user": bash, so POSIX command strings behave the same regardless of
// the account's login shell.
func defaultShellPath() string {
	return "/bin/bash"
}

// userLoginShell is the account's login shell, honored only when the user
// explicitly asks for it via tools.bash.shell: user.
func userLoginShell() string {
	return os.Getenv("SHELL")
}

// trackBashProcess is a no-op on Unix: configureProcessGroup already puts the
// command in its own process group, which killProcessTree signals as a unit.
func trackBashProcess(*exec.Cmd) {}

// releaseBashProcess is a no-op on Unix; the kernel reclaims the process group.
func releaseBashProcess(*exec.Cmd) {}
