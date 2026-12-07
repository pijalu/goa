// SPDX-License-Identifier: GPL-3.0-or-later

package tools

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/background"
)

// bgExecSchemaProperty returns a top-level property of the bg_exec schema.
func bgExecSchemaProperty(t *testing.T, name string) map[string]any {
	t.Helper()
	var schema map[string]any
	data, _ := json.Marshal(NewBGExecTool().Schema().Schema)
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatalf("decode schema: %v", err)
	}
	props, _ := schema["properties"].(map[string]any)
	p, ok := props[name].(map[string]any)
	if !ok {
		t.Fatalf("schema has no %q property: %v", name, props)
	}
	return p
}

// The start action exposes a boolean notify request and says what it does.
func TestBGExecTool_SchemaHasNotify(t *testing.T) {
	p := bgExecSchemaProperty(t, "notify")
	if p["type"] != "boolean" {
		t.Errorf("notify type = %v, want boolean", p["type"])
	}
	desc, _ := p["description"].(string)
	if !strings.Contains(desc, "exit") {
		t.Errorf("notify description should say the agent is told when the process exits: %q", desc)
	}
}

// start with notify=true records the request on the task and tells the model
// a notification will follow, so it does not poll.
func TestBGExecTool_StartNotify(t *testing.T) {
	tool := NewBGExecTool()
	out, err := tool.Execute(`{"action": "start", "command": "sleep 30", "notify": true}`)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(strings.ToLower(out), "notification") {
		t.Errorf("start output should promise a completion notification:\n%s", out)
	}
	tasks := tool.Manager().List()
	if len(tasks) != 1 {
		t.Fatalf("registered %d tasks, want 1", len(tasks))
	}
	if !tasks[0].Notify {
		t.Errorf("task.Notify = false, want true")
	}
	tool.StopAll()

	// Default is off: existing callers are unaffected.
	out, err = tool.Execute(`{"action": "start", "command": "sleep 30"}`)
	if err != nil {
		t.Fatalf("Execute (no notify): %v", err)
	}
	if strings.Contains(strings.ToLower(out), "notification") {
		t.Errorf("start without notify must not promise a notification:\n%s", out)
	}
	tasks = tool.Manager().List()
	sawPlain := false
	for _, task := range tasks {
		if task.Command == "sleep 30" && !task.Notify && task.Status == background.StatusRunning {
			sawPlain = true
		}
	}
	if !sawPlain {
		t.Errorf("no plain (Notify=false) running task after a start without notify: %+v", tasks)
	}
	tool.StopAll()
}

// BGNoticeText renders the completion message the agent receives: identity,
// outcome and how to read the output — never the output itself.
func TestBGNoticeText(t *testing.T) {
	end := time.Now().Add(2 * time.Minute)
	task := &background.Task{
		ID: "proc-3", Command: "go test ./...", Status: background.StatusError, ExitCode: 1,
		StartTime: time.Now(), EndTime: &end, Workdir: "/w",
	}
	text := BGNoticeText(task)
	for _, want := range []string{"proc-3", "exit code 1", `"action":"read","id":"proc-3"`, "go test ./..."} {
		if !strings.Contains(text, want) {
			t.Errorf("notice missing %q:\n%s", want, text)
		}
	}
	if len(text) > 600 {
		t.Errorf("notice too long (%d bytes):\n%s", len(text), text)
	}
	if strings.Contains(text, "/w") {
		t.Errorf("notice should not echo the workdir (noise for the model):\n%s", text)
	}

	task.Status, task.ExitCode = background.StatusCompleted, 0
	if got := BGNoticeText(task); !strings.Contains(got, "exit code 0") {
		t.Errorf("completed notice = %q", got)
	}

	// A long multi-line command is flattened and bounded.
	task.Command = strings.Repeat("long ", 100) + "\nsecond line"
	if got := BGNoticeText(task); strings.Contains(got, "\nsecond") || len(got) > 600 {
		t.Errorf("command not sanitised in notice: %q", got)
	}
}
