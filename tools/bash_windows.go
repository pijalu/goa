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
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// bashJobs maps a running command to the job object that owns its process tree.
//
// A Windows job object is the equivalent of a POSIX process group: terminating it
// kills the shell AND every descendant, which taskkill /T does not reliably do
// for Git-bash children (measured: two `sleep` processes survived a timeout kill
// and kept the output pipe open).
var bashJobs sync.Map // *exec.Cmd -> windows.Handle

// trackBashProcess puts the started command in a kill-on-close job object so the
// whole tree can be terminated as one unit. Best effort: when the API fails
// (already in a restrictive job, permissions), the taskkill path still runs.
func trackBashProcess(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		_ = windows.CloseHandle(job)
		return
	}
	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		_ = windows.CloseHandle(job)
		return
	}
	defer windows.CloseHandle(proc) //nolint:errcheck // best effort
	if err := windows.AssignProcessToJobObject(job, proc); err != nil {
		_ = windows.CloseHandle(job)
		return
	}
	bashJobs.Store(cmd, job)
}

// releaseBashProcess drops the job after the command finished. KILL_ON_JOB_CLOSE
// is cleared first so a deliberately backgrounded child survives a normally
// finished command, matching Unix where the process group is not killed on
// success. After a timeout kill the job is already terminated, so this only
// frees the handle.
func releaseBashProcess(cmd *exec.Cmd) {
	v, ok := bashJobs.LoadAndDelete(cmd)
	if !ok {
		return
	}
	job, ok := v.(windows.Handle)
	if !ok || job == 0 {
		return
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	_, _ = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	_ = windows.CloseHandle(job)
}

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

// killBashProcessTree kills the shell and any child processes: the job object
// when one was created (authoritative, catches the whole tree), with taskkill and
// Process.Kill as fallbacks.
func killBashProcessTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if v, ok := bashJobs.Load(cmd); ok {
		if job, ok := v.(windows.Handle); ok && job != 0 {
			_ = windows.TerminateJobObject(job, 1)
		}
	}
	kill := exec.Command("taskkill", "/F", "/T", "/PID", strconv.Itoa(cmd.Process.Pid))
	_ = kill.Start()
	_ = cmd.Process.Kill()
}
