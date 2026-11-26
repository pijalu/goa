//go:build windows

// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tools

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// defaultShellPath resolves the shell the bash tool runs on Windows. There is
// no /bin/bash. Git for Windows (and MSYS2) ship a bash whose POSIX command
// strings and paths behave the way the tool's contract expects, so those are
// preferred. The `bash.exe` on PATH is often the WSL stub in WindowsApps, which
// reports /mnt/c/... paths and therefore breaks workdir/jail semantics — it is
// only used when it is the sole option. Without any bash, cmd.exe keeps the
// tool functional (POSIX syntax then fails loudly instead of every command
// dying with "executable not found").
func defaultShellPath() string {
	if p := firstExistingFile(
		`C:\Program Files\Git\bin\bash.exe`,
		`C:\Program Files\Git\usr\bin\bash.exe`,
		`C:\Program Files (x86)\Git\bin\bash.exe`,
		`C:\msys64\usr\bin\bash.exe`,
		`C:\cygwin64\bin\bash.exe`,
	); p != "" {
		return p
	}
	if p := lookPathNonWSL(); p != "" {
		return p
	}
	// Only the WSL stub is on PATH: still a working shell, better than none.
	if p, err := exec.LookPath("bash.exe"); err == nil {
		return p
	}
	if p := firstExistingFile(os.Getenv("COMSPEC"), filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")); p != "" {
		return p
	}
	if p, err := exec.LookPath("cmd.exe"); err == nil {
		return p
	}
	return "cmd.exe"
}

// firstExistingFile returns the first argument that names an existing file.
func firstExistingFile(paths ...string) string {
	for _, p := range paths {
		if p == "" {
			continue
		}
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

// lookPathNonWSL resolves the first bash spelling on PATH whose binary is not
// the WSL launcher.
func lookPathNonWSL() string {
	for _, name := range []string{"bash.exe", "bash"} {
		if p, err := exec.LookPath(name); err == nil && !isWSLStub(p) {
			return p
		}
	}
	return ""
}

// isWSLStub reports whether path is the WindowsApps bash launcher, which runs
// inside WSL and therefore sees /mnt/c paths instead of native ones.
func isWSLStub(path string) bool {
	return strings.Contains(strings.ToLower(path), `\windowsapps\`)
}

// userLoginShell is the account's login shell, honored only when the user
// explicitly asks for it via tools.bash.shell: user. On Windows that is
// %COMSPEC% (usually cmd.exe).
func userLoginShell() string {
	return os.Getenv("COMSPEC")
}

// configureBashCommand leaves the shell in its default process group on
// Windows.  Process-tree termination is handled by taskkill in
// killBashProcessTree.
func configureBashCommand(cmd *exec.Cmd) *exec.Cmd {
	return cmd
}

// killBashProcessTree kills the shell and any child processes using
// Windows taskkill to kill the shell and its child processes.
func killBashProcessTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	kill := exec.Command("taskkill", "/F", "/T", "/PID", strconv.Itoa(cmd.Process.Pid))
	_ = kill.Start()
	_ = cmd.Process.Kill()
}
