package tools

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// setLoginShell points the platform's login-shell variable at value so the
// "tools.bash.shell: user" paths are testable on every OS: SHELL on Unix,
// %COMSPEC% on Windows. Setting both keeps the tests platform-agnostic without
// weakening them — the resolver only reads the one its platform uses.
func setLoginShell(t *testing.T, value string) {
	t.Helper()
	t.Setenv("SHELL", value)
	t.Setenv("COMSPEC", value)
}

// B48: the bash tool must always run bash unless the user explicitly opts
// into the login shell (tools.bash.shell: user). A user account whose $SHELL
// points at fish/zsh/pwsh must not silently change how goa's own commands
// are interpreted — fish is not POSIX, and non-bash shells break plain
// commands the model emits.

// TestBashTool_DefaultShellIgnoresUserShell pins the B48 default: the bash
// tool executes via bash, never via whatever $SHELL happens to be.
func TestBashTool_DefaultShellIgnoresUserShell(t *testing.T) {
	setLoginShell(t, "/definitely/not/a/real/shell")
	tool := &BashTool{}
	out, err := tool.ExecuteContext(context.Background(), `{"command":"echo b48-ok"}`)
	if err != nil {
		t.Fatalf("default BashTool must execute via bash even when $SHELL is unusable: %v\nout=%q", err, out)
	}
	if !strings.Contains(out, "b48-ok") {
		t.Fatalf("command output missing marker: %q", out)
	}
}

// TestBashTool_UserShellModeHonorsSHELL pins the opt-in: with Shell="user"
// the tool really runs the login shell — a broken $SHELL must surface as a
// command failure instead of being silently swapped for bash.
func TestBashTool_UserShellModeHonorsSHELL(t *testing.T) {
	setLoginShell(t, "/definitely/not/a/real/shell")
	tool := &BashTool{Shell: "user"}
	if _, err := tool.ExecuteContext(context.Background(), `{"command":"echo b48-ok"}`); err == nil {
		t.Fatal("Shell=\"user\" must honor $SHELL (a broken $SHELL must fail the command), got success")
	}
}

// TestResolveShell_DefaultIsBash covers the fail-safe mapping: everything
// except the explicit "user" opt-in resolves to bash.
func TestResolveShell_DefaultIsBash(t *testing.T) {
	setLoginShell(t, "/bin/zsh")
	for _, pref := range []string{"", "bash", "zsh", "/bin/fish", "USER"} {
		if got := resolveShell(pref); got != defaultBashShell {
			t.Fatalf("resolveShell(%q) = %q, want %q (unknown values must fail safe to bash)", pref, got, defaultBashShell)
		}
	}
}

func TestResolveShell_UserHonorsSHELL(t *testing.T) {
	setLoginShell(t, "/bin/zsh")
	if got := resolveShell("user"); got != "/bin/zsh" {
		t.Fatalf("resolveShell(\"user\") = %q, want /bin/zsh", got)
	}
}

func TestResolveShell_UserFallsBackToBash(t *testing.T) {
	setLoginShell(t, "")
	if got := resolveShell("user"); got != defaultBashShell {
		t.Fatalf("resolveShell(\"user\") with empty $SHELL = %q, want %q", got, defaultBashShell)
	}
}

// TestBashTool_DescriptionNamesShellInUserMode: in user-shell mode the tool
// description must name the resolved shell so the LLM emits syntax the
// actual shell understands (B48).
func TestBashTool_DescriptionNamesShellInUserMode(t *testing.T) {
	setLoginShell(t, "/bin/zsh")
	desc := (&BashTool{Shell: "user"}).Schema().Description
	if !strings.Contains(desc, "/bin/zsh") {
		t.Fatalf("user-mode description must name the resolved shell, got: %q", desc)
	}
}

// The default mode stays quiet: bash is the assumption, no shell suffix.
func TestBashTool_DefaultDescriptionOmitsShellName(t *testing.T) {
	setLoginShell(t, "/bin/zsh")
	desc := (&BashTool{}).Schema().Description
	if strings.Contains(desc, "/bin/zsh") {
		t.Fatalf("default description must not advertise the login shell, got: %q", desc)
	}
}

// TestShellInvocationArgs pins the one-shot flag per shell family. The bash tool
// used to hardcode "bash -c", which on Windows meant `/bin/bash -c ...` — a
// binary that does not exist there, so every shell command failed with exit -1.
func TestShellInvocationArgs(t *testing.T) {
	tests := []struct {
		shell string
		want  []string
	}{
		{"/bin/bash", []string{"-c"}},
		{"bash", []string{"-c"}},
		{"/usr/bin/zsh", []string{"-c"}},
		{`C:\Program Files\Git\bin\bash.exe`, []string{"-c"}},
		{"cmd", []string{"/c"}},
		{"cmd.exe", []string{"/c"}},
		{`C:\Windows\System32\cmd.exe`, []string{"/c"}},
		{"CMD.EXE", []string{"/c"}},
		{"powershell.exe", []string{"-NoProfile", "-Command"}},
		{"pwsh", []string{"-NoProfile", "-Command"}},
	}
	for _, tt := range tests {
		t.Run(tt.shell, func(t *testing.T) {
			got := shellInvocationArgs(tt.shell)
			if len(got) != len(tt.want) {
				t.Fatalf("shellInvocationArgs(%q) = %v, want %v", tt.shell, got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Fatalf("shellInvocationArgs(%q) = %v, want %v", tt.shell, got, tt.want)
				}
			}
		})
	}
}

// TestDefaultShellPath_ResolvesToExistingBinary guards the platform default: it
// must name a binary that exists, otherwise every command fails at exec time.
func TestDefaultShellPath_ResolvesToExistingBinary(t *testing.T) {
	shell := defaultShellPath()
	if shell == "" {
		t.Fatal("defaultShellPath() is empty")
	}
	if _, err := exec.LookPath(shell); err != nil {
		if _, statErr := os.Stat(shell); statErr != nil {
			t.Fatalf("default shell %q is neither on PATH nor an existing file: %v", shell, err)
		}
	}
	if args := shellInvocationArgs(shell); len(args) == 0 {
		t.Fatalf("no invocation args for default shell %q", shell)
	}
}

// TestNewBashCommand_RunsOnThisPlatform proves the constructed command actually
// executes on the host OS: the regression was a Windows run dying before the
// command reached any shell.
func TestNewBashCommand_RunsOnThisPlatform(t *testing.T) {
	shell := defaultShellPath()
	command := "echo goa-shell-ok"
	cmd := newBashCommand(shell, command)
	if cmd == nil {
		t.Fatal("newBashCommand returned nil")
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("running %q via %q failed: %v (output: %s)", command, shell, err, out)
	}
	if !strings.Contains(string(out), "goa-shell-ok") {
		t.Fatalf("output %q does not contain the echoed marker (shell %q)", out, shell)
	}
}
