// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package auth

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	oauth "github.com/pijalu/goa/internal/agentic/provider/oauth"
)

// mustStore builds a store at path, failing the test on any load error so
// tests do not silently operate on a broken store.
func mustStore(t *testing.T, path string) *Store {
	t.Helper()
	s, err := NewStore(path)
	if err != nil {
		t.Fatalf("NewStore(%q): %v", path, err)
	}
	return s
}

func TestStore_EncryptsOAuthTokens(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "auth.json")
	store := mustStore(t, path)

	tokens := &oauth.Tokens{
		AccessToken: "secret-token",
		TokenType:   "bearer",
		ExpiresAt:   time.Now().Add(time.Hour),
	}
	if err := store.SetOAuth("copilot", tokens); err != nil {
		t.Fatalf("set: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read store: %v", err)
	}
	if string(data) == "" {
		t.Fatal("store file is empty")
	}
	if contains(string(data), "secret-token") {
		t.Fatal("token stored in plaintext")
	}

	store2 := mustStore(t, path)
	got, ok := store2.GetOAuth("copilot")
	if !ok {
		t.Fatal("token not found after reload")
	}
	if got.AccessToken != "secret-token" {
		t.Errorf("token mismatch: got %q", got.AccessToken)
	}
}

func TestStore_EncryptsAPIKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "auth.json")
	store := mustStore(t, path)

	if err := store.SetAPIKey("kimi", "sk-abc123"); err != nil {
		t.Fatalf("set api key: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read store: %v", err)
	}
	if contains(string(data), "sk-abc123") {
		t.Fatal("api key stored in plaintext")
	}

	got, ok := store.GetAPIKey("kimi")
	if !ok {
		t.Fatal("api key not found after reload")
	}
	if got != "sk-abc123" {
		t.Errorf("api key mismatch: got %q", got)
	}
}

// TestStore_SetAPIKeyRejectsSlashCommand pins the guard against the failure
// where the credential prompt stored the user's next command as the key:
// kimi-code ended up with the literal "/provider" and every request to that
// provider 401'd as "The API Key appears to be invalid or may have expired"
// while the user believed a key was set.
func TestStore_SetAPIKeyRejectsSlashCommand(t *testing.T) {
	dir := t.TempDir()
	store := mustStore(t, filepath.Join(dir, "auth.json"))

	if err := store.SetAPIKey("kimi-code", "sk-good-key"); err != nil {
		t.Fatalf("seed api key: %v", err)
	}
	err := store.SetAPIKey("kimi-code", "/provider")
	if err == nil {
		t.Fatal("SetAPIKey(\"/provider\") accepted; want rejection")
	}
	if !strings.Contains(err.Error(), "slash command") {
		t.Errorf("error = %q, want it to name the slash-command shape", err)
	}
	// The rejected write must not have touched the good credential.
	if got, _ := store.GetAPIKey("kimi-code"); got != "sk-good-key" {
		t.Errorf("stored key = %q, want the previous key preserved", got)
	}
}

// TestValidateAPIKey covers the accepted and rejected shapes: real keys (any
// printable ASCII without spaces) pass and are trimmed; empty, whitespace-
// bearing and slash-command values fail.
func TestValidateAPIKey(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    string
		wantErr string
	}{
		{name: "plain key", raw: "sk-abc123", want: "sk-abc123"},
		{name: "surrounding whitespace trimmed", raw: "  sk-abc123\n", want: "sk-abc123"},
		{name: "empty", raw: "", wantErr: "cannot be empty"},
		{name: "whitespace only", raw: "   ", wantErr: "cannot be empty"},
		{name: "embedded space", raw: "sk-abc 123", wantErr: "no spaces"},
		{name: "slash command", raw: "/provider", wantErr: "slash command"},
		{name: "slash command with args", raw: "/login kimi-code apikey", wantErr: "slash command"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ValidateAPIKey(tt.raw)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("ValidateAPIKey(%q) error: %v", tt.raw, err)
				}
				if got != tt.want {
					t.Errorf("ValidateAPIKey(%q) = %q, want %q", tt.raw, got, tt.want)
				}
				return
			}
			if err == nil {
				t.Fatalf("ValidateAPIKey(%q) accepted, want error containing %q", tt.raw, tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("error = %q, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestStore_LegacyOAuthMigration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "auth.json")
	legacy := map[string]*oauth.Tokens{
		"copilot": {AccessToken: "legacy-token", TokenType: "bearer"},
	}
	data, _ := json.Marshal(legacy)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}

	store := mustStore(t, path)
	got, ok := store.GetOAuth("copilot")
	if !ok {
		t.Fatal("legacy token not found")
	}
	if got.AccessToken != "legacy-token" {
		t.Errorf("legacy token mismatch: got %q", got.AccessToken)
	}

	if err := store.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}
	stored, _ := os.ReadFile(path)
	if contains(string(stored), "legacy-token") {
		t.Fatal("legacy token still in plaintext after migration")
	}
}

func TestStore_Delete(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "auth.json")
	store := mustStore(t, path)
	_ = store.SetAPIKey("copilot", "x")
	if err := store.Delete("copilot"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, ok := store.Get("copilot"); ok {
		t.Fatal("credential still present after delete")
	}
}

func TestStore_OverwriteOAuthWithAPIKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "auth.json")
	store := mustStore(t, path)
	_ = store.SetOAuth("kimi", &oauth.Tokens{AccessToken: "tok"})
	_ = store.SetAPIKey("kimi", "key")

	c, ok := store.Get("kimi")
	if !ok {
		t.Fatal("credential missing")
	}
	if !c.IsAPIKey() {
		t.Fatal("expected api key credential")
	}
	if _, ok := store.GetOAuth("kimi"); ok {
		t.Fatal("oauth still present after overwrite")
	}
}

// TestStore_NewStorePropagatesLoadError ensures the constructor does not
// swallow a corrupt-store error (regression for the swallowed _ = Load() bug).
func TestStore_NewStorePropagatesLoadError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "auth.json")
	// Pre-seed a valid key file, then an undecryptable store body.
	store := mustStore(t, path)
	_ = store.SetAPIKey("p", "v")

	// Corrupt the ciphertext so Load() cannot decrypt it.
	if err := os.WriteFile(path, []byte("{\"p\":\"not-valid-base64-%%\"}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewStore(path); err == nil {
		t.Fatal("expected NewStore to return an error for a corrupt store")
	}
}

// TestStore_InMemoryModeNeverTouchesDisk verifies that an empty path yields a
// usable in-memory store that does not create files.
func TestStore_InMemoryModeNeverTouchesDisk(t *testing.T) {
	store, err := NewStore("")
	if err != nil {
		t.Fatalf("in-memory store: %v", err)
	}
	if err := store.SetAPIKey("p", "v"); err != nil {
		t.Fatalf("set: %v", err)
	}
	if got, ok := store.GetAPIKey("p"); !ok || got != "v" {
		t.Fatalf("in-memory get = %q, %v", got, ok)
	}
}

// TestStore_ConcurrentSaveNoRace exercises concurrent Set/Save and read paths
// under -race. Previously Save took an RLock and then wrote s.key via
// loadKey(), racing with readers.
func TestStore_ConcurrentSaveNoRace(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "auth.json")
	store := mustStore(t, path)

	var wg sync.WaitGroup
	for i := 0; i < 30; i++ {
		wg.Add(4)
		go func() { defer wg.Done(); _ = store.SetAPIKey("p", "k") }()
		go func() { defer wg.Done(); _ = store.Save() }()
		go func() { defer wg.Done(); _, _ = store.GetAPIKey("p") }()
		go func() { defer wg.Done(); _ = store.Providers() }()
	}
	wg.Wait()

	// After concurrent writes, the persisted store must still decrypt.
	if _, err := NewStore(path); err != nil {
		t.Fatalf("store unreadable after concurrent writes: %v", err)
	}
}

// TestStore_MutationsPublishOnlyAfterDurableWrite pins the contract every
// consumer of the store relies on: once Get/HasAuth observes a credential (or
// its removal), the matching file write has completed.
//
// Set and Delete used to publish the in-memory map under the lock and write
// the file only after releasing it, so a concurrent HasAuth could return true
// while os.CreateTemp/os.Rename were still running in the file's directory.
// That is the root cause of the intermittent core/commands failure
// "TempDir RemoveAll cleanup: unlinkat … directory not empty": the login test
// used HasAuth as its completion signal and t.TempDir()'s RemoveAll raced the
// in-flight atomic write.
func TestStore_MutationsPublishOnlyAfterDurableWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.json")
	store := mustStore(t, path)
	if err := store.SetAPIKey("seed", "v"); err != nil {
		t.Fatalf("seed: %v", err)
	}

	cases := []struct {
		name         string
		mutate       func() error
		observe      func() bool
		wantObserved bool // value of observe() once the durable write completed
	}{
		{
			name:         "set",
			mutate:       func() error { return store.SetAPIKey("new", "v") },
			observe:      func() bool { return store.HasAuth("new") },
			wantObserved: true,
		},
		{
			name:         "delete",
			mutate:       func() error { return store.Delete("seed") },
			observe:      func() bool { return store.HasAuth("seed") },
			wantObserved: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parked := parkDurableWrite(t)
			done := startMutation(t, parked, tc.mutate)
			parked.waitEntered(t)

			// The durable write is parked. The observation must not come back
			// while it is pending: the mutation may only become visible once the
			// file write has completed.
			observed := assertObservationPends(t, tc.observe)

			parked.release()
			if err := <-done; err != nil {
				t.Fatalf("mutate: %v", err)
			}
			if got := <-observed; got != tc.wantObserved {
				t.Fatalf("observe() after durable write = %v, want %v", got, tc.wantObserved)
			}
		})
	}
}

// parkedWrite holds the store's next durable write open until release is
// called, so a test can inspect what is observable while the write pends.
type parkedWrite struct {
	entered   chan struct{}
	releaseCh chan struct{}
	once      sync.Once
}

// parkDurableWrite swaps writeFileAtomic for a hook that signals entered and
// blocks until release. Cleanup restores the seam; because cleanups run LIFO
// it runs after startMutation's, so the parked write has been released and has
// finished by then (a goroutine parked inside saveLocked holds the store lock).
func parkDurableWrite(t *testing.T) *parkedWrite {
	t.Helper()
	pw := &parkedWrite{entered: make(chan struct{}), releaseCh: make(chan struct{})}
	orig := writeFileAtomic
	writeFileAtomic = func(p string, d []byte, m os.FileMode) error {
		close(pw.entered)
		<-pw.releaseCh
		return orig(p, d, m)
	}
	t.Cleanup(func() { writeFileAtomic = orig })
	return pw
}

func (pw *parkedWrite) release() { pw.once.Do(func() { close(pw.releaseCh) }) }

func (pw *parkedWrite) waitEntered(t *testing.T) {
	t.Helper()
	select {
	case <-pw.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("mutation never reached its file write")
	}
}

// startMutation runs mutate on a goroutine and returns its result channel.
// Cleanup releases the parked write and waits for the goroutine to exit, so a
// failing assertion mid-way cannot leak the lock-holding goroutine into the
// next subtest.
func startMutation(t *testing.T, parked *parkedWrite, mutate func() error) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		done <- mutate()
	}()
	t.Cleanup(func() {
		parked.release()
		select {
		case <-finished:
		case <-time.After(2 * time.Second):
		}
	})
	return done
}

// assertObservationPends runs observe and fails if it returns while the
// durable write is still parked; the observation channel then carries the
// value observed once the write completed.
func assertObservationPends(t *testing.T, observe func() bool) <-chan bool {
	t.Helper()
	observed := make(chan bool, 1)
	go func() { observed <- observe() }()
	select {
	case got := <-observed:
		t.Fatalf("observation returned %v while the durable write was still pending", got)
	case <-time.After(30 * time.Millisecond):
	}
	return observed
}

// TestStore_MutationsStayInMemoryWhenSaveFails pins the failure semantics the
// token-refresh callers depend on (provider/manager_auth.go, internal/app/plugins.go
// ignore SetOAuth's error): a credential whose file write failed stays usable
// for the live session, and Set/Delete still report the error.
func TestStore_MutationsStayInMemoryWhenSaveFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "auth.json")
	store := mustStore(t, path)
	if err := store.SetAPIKey("seed", "v"); err != nil {
		t.Fatalf("seed: %v", err)
	}
	// Replace the directory with a regular file so MkdirAll fails on every
	// platform, including when running as root (where mode bits do not block).
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := store.SetAPIKey("refreshed", "v"); err == nil {
		t.Fatal("SetAPIKey with an unwritable store must fail")
	}
	if !store.HasAuth("refreshed") {
		t.Fatal("credential must stay usable in memory when its file write fails")
	}
	if err := store.Delete("seed"); err == nil {
		t.Fatal("Delete with an unwritable store must fail")
	}
	if store.HasAuth("seed") {
		t.Fatal("deleted credential must stay gone from memory when its file write fails")
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(substr) == 0 || findSubstr(s, substr))
}

func findSubstr(s, substr string) bool {
	for i := 0; i+len(substr) <= len(s); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
