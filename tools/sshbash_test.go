// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/sshsession"
	"github.com/pijalu/goa/internal/sshsession/sshtest"
)

const sshTestPassword = "s3cr3t-pass"

// newSSHTool starts an in-process SSH server and wraps it in the tool the way
// the host wires it.
func newSSHTool(t *testing.T) (*SSHBashTool, *sshtest.Server) {
	t.Helper()
	srv, err := sshtest.Start(sshTestPassword)
	if err != nil {
		t.Fatalf("start ssh test server: %v", err)
	}
	t.Cleanup(srv.Close)
	t.Setenv("GOA_TEST_SSH_PASSWORD", sshTestPassword)
	spec := srv.Spec("box")
	spec.PasswordEnv = "GOA_TEST_SSH_PASSWORD"
	mgr := sshsession.NewManager([]sshsession.HostSpec{spec})
	t.Cleanup(mgr.CloseAll)
	return &SSHBashTool{Manager: mgr}, srv
}

// TestSSHBash_ReusesSessionAcrossCalls is the tool-level contract: two calls, one
// connection, and the second reports reuse instead of a fresh login.
func TestSSHBash_ReusesSessionAcrossCalls(t *testing.T) {
	tool, srv := newSSHTool(t)
	ctx := context.Background()

	first, err := tool.ExecuteContext(ctx, `{"action":"run","host_id":"box","command":"echo one"}`)
	if err != nil {
		t.Fatalf("first call: %v", err)
	}
	if !strings.Contains(first, "Session: new connection") || !strings.Contains(first, "one") {
		t.Fatalf("first call output = %q", first)
	}
	second, err := tool.ExecuteContext(ctx, `{"action":"run","host_id":"box","command":"echo two"}`)
	if err != nil {
		t.Fatalf("second call: %v", err)
	}
	if !strings.Contains(second, "Session: reused") {
		t.Fatalf("second call did not reuse the session: %q", second)
	}
	if got := srv.Connections(); got != 1 {
		t.Fatalf("connections = %d, want 1", got)
	}
}

// TestSSHBash_NeverLeaksThePassword pins that the tool's output — the only thing
// the model sees — carries no secret, even when the remote echoes it.
func TestSSHBash_NeverLeaksThePassword(t *testing.T) {
	tool, _ := newSSHTool(t)
	out, err := tool.ExecuteContext(context.Background(), `{"action":"run","host_id":"box","command":"echo `+sshTestPassword+`"}`)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if strings.Contains(out, sshTestPassword) {
		t.Fatalf("tool output leaked the password: %q", out)
	}
}

// TestSSHBash_InitRecipeConnectAndRun drives the skill-supplied recipe through
// the tool: the model provides the expect/send steps, the tool applies them once.
func TestSSHBash_InitRecipeConnectAndRun(t *testing.T) {
	tool, srv := newSSHTool(t)
	srv.Banner = "Press ENTER to continue...\n"
	initJSON := `[{"expect":"Press ENTER","send":"echo INIT_OK\\n"},{"expect":"INIT_OK"}]`

	connected, err := tool.ExecuteContext(context.Background(),
		`{"action":"connect","host_id":"box","init":`+initJSON+`}`)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if !strings.Contains(connected, "session ready") {
		t.Fatalf("connect output = %q", connected)
	}
	ran, err := tool.ExecuteContext(context.Background(),
		`{"action":"run","host_id":"box","command":"echo work"}`)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.Contains(ran, "Session: reused") || !strings.Contains(ran, "work") {
		t.Fatalf("run output = %q", ran)
	}
	if got := srv.Connections(); got != 1 {
		t.Fatalf("connections = %d, want 1", got)
	}
}

// TestSSHBash_SessionsAndClose covers the lifecycle actions the model uses to
// inspect and drop sessions.
func TestSSHBash_SessionsAndClose(t *testing.T) {
	tool, _ := newSSHTool(t)
	ctx := context.Background()
	if _, err := tool.ExecuteContext(ctx, `{"action":"run","host_id":"box","command":"true"}`); err != nil {
		t.Fatalf("run: %v", err)
	}
	list, err := tool.ExecuteContext(ctx, `{"action":"sessions"}`)
	if err != nil {
		t.Fatalf("sessions: %v", err)
	}
	if !strings.Contains(list, "box") || !strings.Contains(list, "live ") {
		t.Fatalf("sessions output = %q", list)
	}
	closed, err := tool.ExecuteContext(ctx, `{"action":"close","host_id":"box"}`)
	if err != nil {
		t.Fatalf("close: %v", err)
	}
	if !strings.Contains(closed, "session closed") {
		t.Fatalf("close output = %q", closed)
	}
	again, err := tool.ExecuteContext(ctx, `{"action":"close","host_id":"box"}`)
	if err != nil {
		t.Fatalf("second close: %v", err)
	}
	if !strings.Contains(again, "no live session") {
		t.Fatalf("second close output = %q", again)
	}
	// StopAll is the host's shutdown hook: after it, nothing is live.
	tool.StopAll()
	live, err := tool.ExecuteContext(ctx, `{"action":"sessions"}`)
	if err != nil {
		t.Fatalf("sessions after StopAll: %v", err)
	}
	if strings.Contains(live, "live ") {
		t.Fatalf("a session survived StopAll: %q", live)
	}
}

// TestSSHBash_ErrorPaths pins the tool errors: unknown action, missing params,
// unconfigured host, and a command timeout (which must also drop the session).
func TestSSHBash_ErrorPaths(t *testing.T) {
	tool, srv := newSSHTool(t)
	ctx := context.Background()

	cases := []struct {
		name string
		in   string
		kind string
	}{
		{name: "bad json", in: `{`, kind: "invalid_input"},
		{name: "unknown action", in: `{"action":"frobnicate","host_id":"box"}`, kind: "unknown_action"},
		{name: "missing command", in: `{"action":"run","host_id":"box"}`, kind: "missing_parameter"},
		{name: "missing host", in: `{"action":"run","host_id":"nope","command":"true"}`, kind: "host_not_found"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tool.ExecuteContext(ctx, tc.in)
			var toolErr *internal.ToolError
			if !errors.As(err, &toolErr) {
				t.Fatalf("err = %v, want a ToolError", err)
			}
			if toolErr.Type != tc.kind {
				t.Fatalf("error type = %q, want %q (%v)", toolErr.Type, tc.kind, err)
			}
		})
	}

	if _, err := tool.ExecuteContext(ctx, `{"action":"run","host_id":"box","command":"sleep 5","timeout":1}`); err == nil {
		t.Fatal("slow command was not reported")
	} else {
		var toolErr *internal.ToolError
		if !errors.As(err, &toolErr) || toolErr.Type != "timeout" {
			t.Fatalf("slow command error = %v, want a timeout ToolError", err)
		}
	}
	// The timeout drops the session, so the next call reconnects.
	out, err := tool.ExecuteContext(ctx, `{"action":"run","host_id":"box","command":"echo again"}`)
	if err != nil {
		t.Fatalf("run after timeout: %v", err)
	}
	if !strings.Contains(out, "Session: new connection") {
		t.Fatalf("run after timeout = %q, want a new connection", out)
	}
	if got := srv.Connections(); got != 2 {
		t.Fatalf("connections = %d, want 2", got)
	}
}

// TestSSHBash_NoManagerReportsConfigError: an unwired tool must answer with a
// configuration error, not a panic.
func TestSSHBash_NoManagerReportsConfigError(t *testing.T) {
	tool := &SSHBashTool{}
	_, err := tool.ExecuteContext(context.Background(), `{"action":"run","host_id":"box","command":"true"}`)
	var toolErr *internal.ToolError
	if !errors.As(err, &toolErr) || toolErr.Type != "not_configured" {
		t.Fatalf("err = %v, want not_configured", err)
	}
	if out, err := tool.ExecuteContext(context.Background(), `{"action":"sessions"}`); err != nil || !strings.Contains(out, "not_configured") {
		t.Fatalf("sessions without a manager = %q, %v", out, err)
	}
}

// TestSSHBash_Schema pins the wire contract: action-based, with the init recipe
// and without any password field.
func TestSSHBash_Schema(t *testing.T) {
	schema := (&SSHBashTool{}).Schema()
	if schema.Name != "ssh_bash" {
		t.Fatalf("name = %q", schema.Name)
	}
	props, ok := schema.Schema["properties"].(map[string]any)
	if !ok {
		t.Fatal("schema has no properties")
	}
	for _, want := range []string{"action", "host_id", "command", "workdir", "timeout", "init"} {
		if _, ok := props[want]; !ok {
			t.Errorf("schema is missing %q", want)
		}
	}
	if _, ok := props["password"]; ok {
		t.Error("schema must not expose a password parameter")
	}
	required, _ := schema.Schema["required"].([]string)
	if len(required) != 1 || required[0] != "action" {
		t.Errorf("required = %v, want [action]", required)
	}
	encoded, err := json.Marshal(schema.Schema)
	if err != nil {
		t.Fatalf("marshal schema: %v", err)
	}
	for _, banned := range []string{"password\"", "password_env", "password_command"} {
		if strings.Contains(string(encoded), banned) {
			t.Errorf("schema mentions %q: %s", banned, encoded)
		}
	}
}

// TestSSHBash_Formatting pins the human-facing rendering of a result.
func TestSSHBash_Formatting(t *testing.T) {
	out := formatRun("box", strings.Repeat("x", 80), sshsession.Result{
		Output:   "line\n",
		ExitCode: 2,
		Duration: 1500 * time.Millisecond,
		Reused:   true,
	})
	for _, want := range []string{"[ssh_bash: box — ", "...", "Session: reused", "Exit: 2", "Duration: 1.50s", "line"} {
		if !strings.Contains(out, want) {
			t.Errorf("formatRun output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, strings.Repeat("x", 80)) {
		t.Errorf("long command was not truncated:\n%s", out)
	}
	if got := sessionLine(sshsession.Result{Connected: true}); !strings.Contains(got, "new connection") {
		t.Errorf("sessionLine(connected) = %q", got)
	}
}

// TestToInitSteps keeps the tool's recipe conversion faithful, including the
// seconds-to-duration mapping.
func TestToInitSteps(t *testing.T) {
	if got := toInitSteps(nil); got != nil {
		t.Fatalf("toInitSteps(nil) = %+v, want nil", got)
	}
	steps := toInitSteps([]sshInitParams{{Expect: "a", Send: "b", Timeout: 2, Optional: true}})
	if len(steps) != 1 {
		t.Fatalf("steps = %+v", steps)
	}
	if steps[0].Expect != "a" || steps[0].Send != "b" || steps[0].Timeout != 2*time.Second || !steps[0].Optional {
		t.Fatalf("step = %+v", steps[0])
	}
}
