// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"reflect"
	"testing"
)

func TestBuildMostUsedSkipsArgsWithoutFrequentSubcommands(t *testing.T) {
	calls := map[string]int{}
	cc := NewCommandCompleter([]string{"/mode", "/login", "/session"}, map[string]string{
		"/mode": "mode", "/login": "login", "/session": "session",
	})
	cc.SetArgCompleter(func(cmd, prefix string) []Completion {
		calls[cmd]++
		if cmd == "/mode" && prefix == "" {
			return []Completion{{Value: "coder", Description: "Coder"}}
		}
		if cmd == "/login" && prefix == "" {
			return []Completion{{Value: "openai", Description: "OpenAI"}, {Value: "anthropic", Description: "Anthropic"}}
		}
		return nil
	})
	cc.SetMinThreshold(5)
	cc.SetFreqOrder(map[string]int{
		"/mode": 20, "/mode:coder": 12,
		"/login": 30,
	})

	got := cc.buildMostUsed([]string{"/mode", "/login"}, "/")
	want := []Completion{
		{Value: "/login", Display: "/login", Description: "login", Category: CatMostUsed, Score: 30},
		{Value: "/mode", Display: "/mode", Description: "mode", Category: CatMostUsed, Score: 20},
		{Value: "/mode:coder", Display: "/mode:coder", Description: "Coder", Category: CatMostUsed, Score: 12},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("buildMostUsed = %#v, want %#v", got, want)
	}
	if calls["/login"] != 0 {
		t.Errorf("argCompleter called %d times for /login without frequent args; want 0", calls["/login"])
	}
	if calls["/mode"] == 0 {
		t.Error("argCompleter never called for /mode which has frequent /mode:coder")
	}
}

func TestBuildMostUsedFindsNestedFreqEntries(t *testing.T) {
	cc := NewCommandCompleter([]string{"/session"}, map[string]string{"/session": "session"})
	cc.SetArgCompleter(func(cmd, prefix string) []Completion {
		if prefix == "" {
			return []Completion{{Value: "restore", Description: "Restore"}}
		}
		if prefix == "restore:" {
			return []Completion{{Value: "restore:all", Description: "All sessions"}}
		}
		return nil
	})
	cc.SetMinThreshold(5)
	cc.SetFreqOrder(map[string]int{"/session:restore:all": 15})

	got := cc.buildMostUsed([]string{"/session"}, "/")
	want := []Completion{
		{Value: "/session:restore:all", Display: "/session:restore:all", Description: "All sessions", Category: CatMostUsed, Score: 15},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("buildMostUsed = %#v, want %#v", got, want)
	}
}
