// SPDX-License-Identifier: GPL-3.0-or-later

package tui

import (
	"strings"
	"testing"
)

func TestJoinCommandValue_SingleSeparator(t *testing.T) {
	cases := []struct{ cmd, val, want string }{
		{"/orchestrate", ":template:", "/orchestrate:template:"},
		{"/orchestrate:", "::template:normal", "/orchestrate:template:normal"},
		{"/orchestrate", "template:normal", "/orchestrate:template:normal"},
		{"/cmd", "", "/cmd"},
		{"/cmd:", ":", "/cmd"},
	}
	for _, tc := range cases {
		if got := joinCommandValue(tc.cmd, tc.val); got != tc.want {
			t.Errorf("joinCommandValue(%q, %q) = %q, want %q", tc.cmd, tc.val, got, tc.want)
		}
	}
}

func TestCompleteArgs_DedupesAndJoinsLeadingColonsCleanly(t *testing.T) {
	cc := NewCommandCompleter([]string{"/demo"}, nil)
	cc.SetArgCompleter(func(cmdName, argPrefix string) []Completion {
		switch argPrefix {
		case "scope":
			// Deliberately return leading-colon values, a duplicate, and a
			// nested item that also appears at level 1.
			return []Completion{
				{Value: "scope"},
				{Value: ":scope:sub"},
				{Value: "scope:sub"},
				{Value: ":scope"},
			}
		case "scope:":
			return []Completion{
				{Value: ":scope:sub"},
				{Value: "scope:sub:deep"},
			}
		default:
			return nil
		}
	})

	got := cc.Complete("/demo::scope")
	seen := map[string]bool{}
	wantVals := []string{"/demo:scope", "/demo:scope:sub", "/demo:scope:sub:deep"}
	if len(got) != len(wantVals) {
		t.Fatalf("Complete(/demo::scope) = %v, want %v", got, wantVals)
	}
	for _, item := range got {
		if strings.Contains(item.Value, "::") {
			t.Errorf("item %q contains double colon", item.Value)
		}
		if seen[item.Value] {
			t.Errorf("duplicate item %q", item.Value)
		}
		seen[item.Value] = true
	}
	for _, want := range wantVals {
		if !seen[want] {
			t.Errorf("missing %q in %v", want, got)
		}
	}
}
