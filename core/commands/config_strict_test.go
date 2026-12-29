// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/agentic"
	agenticprovider "github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/multiagent"
	providermgr "github.com/pijalu/goa/provider"
	"github.com/pijalu/goa/tui"
)

func strictConfigRouter(t *testing.T) *core.CommandRouter {
	t.Helper()
	reg := core.NewCommandRegistry()
	if err := reg.Register(&ConfigCommand{}); err != nil {
		t.Fatalf("register config command: %v", err)
	}
	return core.NewCommandRouter(reg, nil)
}

func execStrictSlash(r *core.CommandRouter, ctx core.Context, line string) (string, error) {
	return r.Execute(ctx, r.Parse(line))
}

func readStrictFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return b
}

func reloadStrictCascade(t *testing.T, proj string) *config.Config {
	t.Helper()
	cfg, rep, err := config.NewCascadeLoader(proj, "", nil).LoadWithReport()
	if err != nil || rep == nil || rep.FallbackErr != nil || rep.UsedDefaults || len(rep.Dropped) > 0 {
		t.Fatalf("clean reload failed: err=%v rep=%+v", err, rep)
	}
	return cfg
}

func assertStrictGetOutput(t *testing.T, out, wantPrefix, wantLayer string, wantFileParts ...string) {
	t.Helper()
	firstLine := strings.SplitN(out, "\n", 2)[0]
	if !strings.HasPrefix(firstLine, wantPrefix) {
		t.Errorf("get first line = %q, want prefix %q\nfull output:\n%s", firstLine, wantPrefix, out)
	}
	if !strings.Contains(firstLine, "layer: "+wantLayer) {
		t.Errorf("get first line %q missing layer %q", firstLine, wantLayer)
	}
	for _, part := range wantFileParts {
		if !strings.Contains(firstLine, part) {
			t.Errorf("get first line %q missing file part %q", firstLine, part)
		}
	}
}

type strictGetCase struct {
	key        string
	value      string
	getKey     string
	wantGet    string
	wantLayer  string
	fileSubstr string
}

func runStrictGetRoundTripCase(t *testing.T, r *core.CommandRouter, ctx core.Context, proj, home string, tc strictGetCase) {
	t.Helper()
	homeBefore := readStrictFile(t, filepath.Join(home, ".goa", "config.yaml"))
	_, err := execStrictSlash(r, ctx, "/config:set:"+tc.key+":"+tc.value)
	if err != nil {
		t.Fatalf("set %s=%s: %v", tc.key, tc.value, err)
	}
	got, err := GetConfigValue(ctx, tc.getKey)
	if err != nil || got != tc.wantGet {
		t.Fatalf("GetConfigValue(%s) = (%q, %v), want %q", tc.getKey, got, err, tc.wantGet)
	}
	out, err := execStrictSlash(r, ctx, "/config:get:"+tc.getKey)
	if err != nil {
		t.Fatalf("/config:get %s err: %v", tc.getKey, err)
	}
	assertStrictGetOutput(t, out, tc.getKey+" = "+tc.wantGet, tc.wantLayer, tc.fileSubstr)

	reloaded := reloadStrictCascade(t, proj)
	gv, ok := config.GetConfigField(reloaded, tc.getKey)
	if !ok || config.FormatConfigValue(gv) != tc.wantGet {
		t.Errorf("reloaded %s = (%s, %v), want %s", tc.getKey, config.FormatConfigValue(gv), ok, tc.wantGet)
	}
	homeAfter := readStrictFile(t, filepath.Join(home, ".goa", "config.yaml"))
	if tc.wantLayer != "home" && !bytes.Equal(homeBefore, homeAfter) {
		t.Errorf("%s wrote home layer %s although target layer is %s", tc.key, homeAfter, tc.wantLayer)
	}
}

func TestConfigGetRoundTripsSetValuesAndReportsLayer(t *testing.T) {
	home, proj, cl, cfg := setupBridgeCascade(t)
	am, reg := newSyncLiveAgentManager(t, cfg, nil)
	r := strictConfigRouter(t)
	ctx := core.Context{
		Config:          cfg,
		ConfigSaver:     cl,
		NonInteractive:  true,
		AgentManager:    am,
		ToolRegistry:    reg,
		ToolFactory:     syncProbeToolFactory(),
		ProviderManager: providermgr.NewProviderManager(cfg),
	}

	cases := []strictGetCase{
		{key: "teams.active", value: "proj-team", getKey: "teams.active", wantGet: "proj-team", wantLayer: "local", fileSubstr: "config.local.yaml"},
		{key: "tools.enabled.agent", value: "true", getKey: "tools.enabled.agent", wantGet: "true", wantLayer: "project", fileSubstr: filepath.Join(".goa", "config.yaml")},
		{key: "tools.enabled.ask_user_question", value: "false", getKey: "tools.enabled.ask_user_question", wantGet: "false", wantLayer: "project", fileSubstr: filepath.Join(".goa", "config.yaml")},
		{key: "execution.auto_heal_tool_calls", value: "false", getKey: "execution.auto_heal_tool_calls", wantGet: "false", wantLayer: "project", fileSubstr: filepath.Join(".goa", "config.yaml")},
		{key: "orchestrator.roles.coder.model", value: "m-two", getKey: "orchestrator.roles.coder.model", wantGet: "m-two", wantLayer: "home", fileSubstr: filepath.Join(".goa", "config.yaml")},
		{key: "orchestrator.roles.my.role.prompt", value: "a  b: c", getKey: "orchestrator.roles.my.role.prompt", wantGet: "a  b: c", wantLayer: "home", fileSubstr: filepath.Join(".goa", "config.yaml")},
		{key: "models.qwen2.5-coder.max_tokens", value: "8192", getKey: "models.qwen2.5-coder.max_tokens", wantGet: "8192", wantLayer: "home", fileSubstr: filepath.Join(".goa", "config.yaml")},
		{key: "active_provider", value: "p-two", getKey: "active_provider", wantGet: "p-two", wantLayer: "home", fileSubstr: filepath.Join(".goa", "config.yaml")},
	}
	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) { runStrictGetRoundTripCase(t, r, ctx, proj, home, tc) })
	}

	t.Run("role leaf edit keeps sibling fields on reload", func(t *testing.T) {
		reloaded := reloadStrictCascade(t, proj)
		role := reloaded.Orchestrator.Roles["coder"]
		if role.Provider != "p-one" || role.ThinkingLevel != "high" || role.Prompt != "Keep  prompt: spaces" {
			t.Errorf("coder siblings lost on reload: %+v", role)
		}
	})

	t.Run("canonical clarify_disabled matches inverted alias", func(t *testing.T) {
		v, err := GetConfigValue(ctx, "tools.enabled.clarify_disabled")
		if err != nil || v != "true" {
			t.Errorf("clarify_disabled = (%q, %v), want true", v, err)
		}
	})

	t.Run("active_provider switched paired model to p-two model", func(t *testing.T) {
		reloaded := reloadStrictCascade(t, proj)
		mc := reloaded.GetModelByID(reloaded.ActiveModel)
		if mc == nil || mc.ProviderID != "p-two" {
			t.Errorf("reloaded active_model %q provider mismatch after active_provider p-two", reloaded.ActiveModel)
		}
	})

	t.Run("unknown get key returns error", func(t *testing.T) {
		_, err := execStrictSlash(r, ctx, "/config:get nonexistent.deep.key")
		if err == nil || !strings.Contains(err.Error(), "unknown config key") {
			t.Fatalf("unknown get err = %v, want unknown config key", err)
		}
	})
}

func assertLocalTeamsActivePersisted(t *testing.T, proj, homePath, projPath string, homeBefore, projBefore []byte) {
	t.Helper()
	if !bytes.Equal(readStrictFile(t, homePath), homeBefore) || !bytes.Equal(readStrictFile(t, projPath), projBefore) {
		t.Fatal("teams.active write touched home or project file instead of local only")
	}
	if got := reloadStrictCascade(t, proj).Teams.Active; got != "proj-team" {
		t.Fatalf("reloaded teams.active = %q, want proj-team", got)
	}
}

func assertLocalTeamsActiveCleared(t *testing.T, proj string, ctx core.Context) {
	t.Helper()
	var buf strings.Builder
	ctx.OutputBuffer = &buf
	if err := ApplyConfigSetStrict(ctx, "teams.active", ""); err != nil {
		t.Fatalf("clear teams.active: %v", err)
	}
	if got := reloadStrictCascade(t, proj).Teams.Active; got != "home-team" {
		t.Fatalf("cleared teams.active revealed %q, want home-team", got)
	}
	if !strings.Contains(buf.String(), "local override removed; lower layer teams.active = home-team remains") {
		t.Errorf("clear output missing lower-layer note:\n%s", buf.String())
	}
}

func assertRemoveTeamsActiveRevealsHome(t *testing.T, r *core.CommandRouter, proj, localPath string, ctx core.Context) {
	t.Helper()
	setErr := ApplyConfigSetStrict(ctx, "teams.active", "proj-team")
	if setErr != nil {
		t.Fatalf("set teams.active before remove: %v", setErr)
	}
	_, rmErr := execStrictSlash(r, ctx, "/config:remove:teams.active")
	if rmErr != nil {
		t.Fatalf("/config:remove teams.active: %v", rmErr)
	}
	if got := reloadStrictCascade(t, proj).Teams.Active; got != "home-team" {
		t.Fatalf("after remove teams.active reload = %q, want home-team", got)
	}
	if localAfter := readStrictFile(t, localPath); strings.Contains(string(localAfter), "proj-team") {
		t.Errorf("local config still contains proj-team:\n%s", localAfter)
	}
}

func assertUnknownTeamRejectedCleanly(t *testing.T, ctx core.Context, localPath string) {
	t.Helper()
	beforeGhost := readStrictFile(t, localPath)
	err := ApplyConfigSetStrict(ctx, "teams.active", "ghost-team")
	if err == nil || !strings.Contains(err.Error(), "unknown team") {
		t.Fatalf("ghost team err = %v, want unknown team", err)
	}
	if !bytes.Equal(readStrictFile(t, localPath), beforeGhost) {
		t.Error("unknown team rejection modified local config")
	}
}

func TestApplyConfigSetStrictPersistsLocalTeamsActiveAndReloadsCleanly(t *testing.T) {
	home, proj, cl, cfg := setupBridgeCascade(t)
	ctx := core.Context{Config: cfg, ConfigSaver: cl, NonInteractive: true}
	homePath := filepath.Join(home, ".goa", "config.yaml")
	projPath := filepath.Join(proj, ".goa", "config.yaml")
	localPath := filepath.Join(proj, ".goa", "config.local.yaml")
	homeBefore := readStrictFile(t, homePath)
	projBefore := readStrictFile(t, projPath)

	if err := ApplyConfigSetStrict(ctx, "teams.active", "proj-team"); err != nil {
		t.Fatalf("set teams.active: %v", err)
	}
	assertLocalTeamsActivePersisted(t, proj, homePath, projPath, homeBefore, projBefore)
	assertLocalTeamsActiveCleared(t, proj, ctx)
	assertRemoveTeamsActiveRevealsHome(t, strictConfigRouter(t), proj, localPath, ctx)
	assertUnknownTeamRejectedCleanly(t, ctx, localPath)
}

// strictStateSaver is an in-memory ConfigSaver with deterministic failAt call
// injection, modeling persisted key/value state in vals so rollback tests can
// compare state maps before and after failed transactions.
type strictStateSaver struct {
	config.ConfigSaver
	mu        sync.Mutex
	vals      map[string]any
	calls     int
	failAt    map[int]bool
	reloadCfg *config.Config
	reloadErr error
}

func newStrictStateSaver() *strictStateSaver {
	return &strictStateSaver{vals: map[string]any{}, failAt: map[int]bool{}}
}

func (s *strictStateSaver) put(kind string, p []string, v any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.failAt[s.calls] {
		return fmt.Errorf("injected persist failure on call %d (%s %v)", s.calls, kind, p)
	}
	k := strings.Join(p, ".")
	if strings.HasPrefix(kind, "Delete") {
		delete(s.vals, k)
	} else {
		s.vals[k] = v
	}
	return nil
}

func (s *strictStateSaver) snapshotVals() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]any, len(s.vals))
	for k, v := range s.vals {
		out[k] = v
	}
	return out
}

func (s *strictStateSaver) Save(*config.Config) error { return s.put("Save", nil, nil) }
func (s *strictStateSaver) SaveProjectConfig(*config.Config) error {
	return s.put("SaveProjectConfig", nil, nil)
}
func (s *strictStateSaver) SaveHomeProvidersAndModels(*config.Config) error {
	return s.put("SaveHomeProvidersAndModels", nil, nil)
}
func (s *strictStateSaver) SaveProjectProvidersAndModels(*config.Config) error {
	return s.put("SaveProjectProvidersAndModels", nil, nil)
}
func (s *strictStateSaver) SaveProjectActiveModel(*config.Config) error {
	return s.put("SaveProjectActiveModel", nil, nil)
}
func (s *strictStateSaver) SaveHomeField(p []string, v any) error {
	return s.put("SaveHomeField", p, v)
}
func (s *strictStateSaver) SaveProjectField(p []string, v any) error {
	return s.put("SaveProjectField", p, v)
}
func (s *strictStateSaver) SaveLocalFieldValue(p []string, v any) error {
	return s.put("SaveLocalFieldValue", p, v)
}
func (s *strictStateSaver) SaveHomeFieldValue(p []string, v any) error {
	return s.put("SaveHomeFieldValue", p, v)
}
func (s *strictStateSaver) SaveProjectFieldValue(p []string, v any) error {
	return s.put("SaveProjectFieldValue", p, v)
}
func (s *strictStateSaver) DeleteHomeField(p []string) error { return s.put("DeleteHomeField", p, nil) }
func (s *strictStateSaver) DeleteProjectField(p []string) error {
	return s.put("DeleteProjectField", p, nil)
}
func (s *strictStateSaver) DeleteLocalField(p []string) error {
	return s.put("DeleteLocalField", p, nil)
}
func (s *strictStateSaver) Reload() (*config.Config, error) { return s.reloadCfg, s.reloadErr }

func runStrictMockPartialPersistRollback(t *testing.T) {
	_, proj, _, cfg := setupBridgeCascade(t)
	_ = proj
	saver := newStrictStateSaver()
	live := cfg.DeepCopy()
	ctx := core.Context{Config: live, ConfigSaver: saver}
	if err := ApplyConfigSetStrict(ctx, "active_provider", "p-one"); err != nil {
		t.Fatalf("seed active_provider: %v", err)
	}
	before := saver.snapshotVals()
	beforeProvider := live.ActiveProvider

	// active_provider emits active_provider then active_model: fail on the
	// second write so plan 1 succeeded and must be rolled back on the mock.
	saver.calls = 0
	saver.failAt = map[int]bool{2: true}
	err := ApplyConfigSetStrict(ctx, "active_provider", "p-two")
	if err == nil {
		t.Fatal("persist failure on plan 2 returned nil error")
	}
	if !reflect.DeepEqual(saver.snapshotVals(), before) {
		t.Errorf("mock persisted state not restored after partial persist failure:\nbefore=%v\nafter=%v", before, saver.snapshotVals())
	}
	if live.ActiveProvider != beforeProvider {
		t.Errorf("live config mutated on failed persist: ActiveProvider=%q want %q", live.ActiveProvider, beforeProvider)
	}
}

func runStrictCascadePersistFailureRollback(t *testing.T) {
	_, proj, cl, cfg := setupBridgeCascade(t)
	homePath := filepath.Join(cl.HomeDir(), ".goa", "config.yaml")
	homeBefore := readStrictFile(t, homePath)
	// Occupy local target path with a directory so writing config.local.yaml
	// always fails deterministically regardless of user privileges.
	localPath := filepath.Join(proj, ".goa", "config.local.yaml")
	if err := os.MkdirAll(localPath, 0755); err != nil {
		t.Fatal(err)
	}
	live := cfg.DeepCopy()
	ctx := core.Context{Config: live, ConfigSaver: cl}
	err := ApplyConfigSetStrict(ctx, "teams.active", "proj-team")
	if err == nil {
		t.Fatal("persist to directory-occupied local path returned nil error")
	}
	if !bytes.Equal(readStrictFile(t, homePath), homeBefore) {
		t.Error("failed local persist modified home config")
	}
	if live.Teams.Active != cfg.Teams.Active {
		t.Errorf("failed persist mutated live teams.active: %q", live.Teams.Active)
	}
	if fi, statErr := os.Stat(localPath); statErr != nil || !fi.IsDir() {
		t.Errorf("rollback altered pre-existing local path entry: %v", statErr)
	}
}

func runStrictCascadeSyncFailureRollback(t *testing.T) {
	_, proj, cl, cfg := setupBridgeCascade(t)
	projPath := filepath.Join(proj, ".goa", "config.yaml")
	projBefore := readStrictFile(t, projPath)
	live := cfg.DeepCopy()
	am, reg := newSyncLiveAgentManager(t, live, nil)
	ctx := core.Context{
		Config:       live,
		ConfigSaver:  cl,
		AgentManager: am,
		ToolRegistry: reg,
		ToolFactory:  func(string) (agentic.Tool, bool) { return nil, false },
	}
	live.Tools.Enabled.Agent = false
	amCfgBefore := live.Tools.Enabled.Agent
	err := ApplyConfigSetStrict(ctx, "tools.enabled.agent", "true")
	if err == nil {
		t.Fatal("failed live tool sync returned nil error")
	}
	if !bytes.Equal(readStrictFile(t, projPath), projBefore) {
		t.Errorf("project config not byte-identical after sync failure rollback:\nbefore=%s\nafter=%s", projBefore, readStrictFile(t, projPath))
	}
	if live.Tools.Enabled.Agent != amCfgBefore {
		t.Errorf("live Tools.Enabled.Agent not rolled back: got %v want %v", live.Tools.Enabled.Agent, amCfgBefore)
	}
	reloaded := reloadStrictCascade(t, proj)
	if reloaded.Tools.Enabled.Agent != false {
		t.Errorf("reloaded config kept failed tool toggle: %+v", reloaded.Tools.Enabled)
	}
}

func runStrictProviderSyncFailureRollback(t *testing.T) {
	_, _, cl, cfg := setupBridgeCascade(t)
	homePath := filepath.Join(cl.HomeDir(), ".goa", "config.yaml")
	homeBefore := readStrictFile(t, homePath)
	live := cfg.DeepCopy()
	pm := providermgr.NewProviderManager(live.DeepCopy())
	failing := &strictFailSetActivePM{ProviderManager: pm, failProvider: "p-two"}
	liveSnapshot := live
	ctx := core.Context{
		Config:          live,
		ConfigSaver:     cl,
		ProviderManager: failing,
		LiveConfigSnapshotFunc: func() *config.Config {
			return liveSnapshot
		},
		PublishLiveConfigFunc: func(c *config.Config) {
			liveSnapshot = c
		},
	}
	err := ApplyConfigSetStrict(ctx, "active_provider", "p-two")
	if err == nil {
		t.Fatal("failing SetActive returned nil error")
	}
	if !bytes.Equal(readStrictFile(t, homePath), homeBefore) {
		t.Error("home config not byte-identical after provider sync failure rollback")
	}
	if live.ActiveProvider != "p-one" || live.ActiveModel != "m-one" {
		t.Errorf("original snapshot mutated: %+v / %+v", live.ActiveProvider, live.ActiveModel)
	}
	if liveSnapshot != live || liveSnapshot.ActiveProvider != "p-one" {
		t.Errorf("published snapshot not rolled back to oldSnap: %+v", liveSnapshot)
	}
}

type strictFailSetActivePM struct {
	core.ProviderManager
	failProvider string
}

func (s *strictFailSetActivePM) SetActive(providerID, model string) error {
	if providerID == s.failProvider {
		return errors.New("injected provider SetActive failure")
	}
	return s.ProviderManager.SetActive(providerID, model)
}

func runStrictMockSyncFailureRollback(t *testing.T) {
	_, _, _, cfg := setupBridgeCascade(t)
	saver := newStrictStateSaver()
	live := cfg.DeepCopy()
	live.Tools.Enabled.Agent = false
	am, reg := newSyncLiveAgentManager(t, live, nil)
	ctx := core.Context{
		Config:       live,
		ConfigSaver:  saver,
		AgentManager: am,
		ToolRegistry: reg,
		ToolFactory:  func(string) (agentic.Tool, bool) { return nil, false },
	}
	before := saver.snapshotVals()
	err := ApplyConfigSetStrict(ctx, "tools.enabled.agent", "true")
	if err == nil {
		t.Fatal("mock sync failure returned nil error")
	}
	if !reflect.DeepEqual(saver.snapshotVals(), before) {
		t.Errorf("mock state not rolled back after sync failure:\nbefore=%v\nafter=%v", before, saver.snapshotVals())
	}
	if live.Tools.Enabled.Agent {
		t.Error("mock sync failure left live Tools.Enabled.Agent true")
	}
}

func TestApplyConfigSetAtomicOnPersistFailureAndSyncFailure(t *testing.T) {
	t.Run("mock partial persist failure", func(t *testing.T) { runStrictMockPartialPersistRollback(t) })
	t.Run("cascade persist failure", func(t *testing.T) { runStrictCascadePersistFailureRollback(t) })
	t.Run("cascade tool sync failure", func(t *testing.T) { runStrictCascadeSyncFailureRollback(t) })
	t.Run("cascade provider sync failure", func(t *testing.T) { runStrictProviderSyncFailureRollback(t) })
	t.Run("mock tool sync failure", func(t *testing.T) { runStrictMockSyncFailureRollback(t) })

	t.Run("nil saver fails without mutating live", func(t *testing.T) {
		live := &config.Config{}
		ctx := core.Context{Config: live}
		err := ApplyConfigSetStrict(ctx, "execution.mode", "confirm")
		if err == nil || !strings.Contains(err.Error(), "config persistence unavailable") {
			t.Fatalf("nil saver err = %v, want config persistence unavailable", err)
		}
		if live.Execution.Mode != "" {
			t.Errorf("nil saver mutated live config: %q", live.Execution.Mode)
		}
	})
}

func TestConfigCommandLongHelpDocumentsGetSetSchema(t *testing.T) {
	body := (&ConfigCommand{}).LongHelp()
	for _, want := range []string{
		"/config:get", "/config:set", "/config:schema", "/config:remove", "/config:reload",
		"Orchestrator", "Templates", "default_template", "/config → Orchestrator → Templates",
		"config.local.yaml", ".goa/config.yaml", "teams.active", "tools.enabled.", "verbatim",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("config.long.md missing %q", want)
		}
	}
	for _, stale := range []string{
		"not supported by 'config:set'", "not supported by config:set",
		"re-splits on whitespace", "is not merged from YAML layers",
		"YAML-only orchestrator.defaults.idle_summarize_seconds",
	} {
		if strings.Contains(body, stale) {
			t.Errorf("config.long.md still contains stale claim %q", stale)
		}
	}
}

type rawParseCase struct {
	line      string
	commandLn string // when set, passed as ctx.CommandLine without router
	directArg []string
	key       string
	want      string
}

func runRawParseCase(t *testing.T, r *core.CommandRouter, tc rawParseCase) {
	t.Helper()
	home, proj, cl, cfg := setupBridgeCascade(t)
	_ = home
	ctx := core.Context{Config: cfg, ConfigSaver: cl, NonInteractive: true}
	var err error
	if tc.directArg != nil {
		ctx.CommandLine = tc.commandLn
		err = (&ConfigCommand{}).Run(ctx, tc.directArg)
	} else {
		_, err = execStrictSlash(r, ctx, tc.line)
	}
	if err != nil {
		t.Fatalf("run failed: %v", err)
	}
	reloaded := reloadStrictCascade(t, proj)
	v, ok := config.GetConfigField(reloaded, tc.key)
	if !ok || config.FormatConfigValue(v) != tc.want {
		t.Errorf("key %s = (%q, %v), want %q", tc.key, config.FormatConfigValue(v), ok, tc.want)
	}
}

func TestConfigCommandRawValueParsingThroughRouter(t *testing.T) {
	r := strictConfigRouter(t)
	promptKey := "orchestrator.roles.my.role.prompt"
	cases := []rawParseCase{
		{line: "/config:set:" + promptKey + ":http://x", key: promptKey, want: "http://x"},
		{line: "/config:set " + promptKey + " http://localhost:8080/a:b", key: promptKey, want: "http://localhost:8080/a:b"},
		{line: "/config:set " + promptKey + " value with  spaces", key: promptKey, want: "value with  spaces"},
		{line: "/config:set " + promptKey + "   leading spaces", key: promptKey, want: "  leading spaces"},
		{directArg: []string{"set " + promptKey + " a  b: c"}, key: promptKey, want: "a  b: c"},
		{directArg: []string{"set", promptKey, "a  b"}, key: promptKey, want: "a  b"},
	}
	for i, tc := range cases {
		t.Run(fmt.Sprintf("case-%d", i), func(t *testing.T) { runRawParseCase(t, r, tc) })
	}

	t.Run("json role object with spaces and colons", func(t *testing.T) {
		_, proj, cl, cfg := setupBridgeCascade(t)
		ctx := core.Context{Config: cfg, ConfigSaver: cl, NonInteractive: true}
		_, err := execStrictSlash(r, ctx, `/config:set orchestrator.roles.coder {"model":"m-two","prompt":"a  b: c"}`)
		if err != nil {
			t.Fatalf("json role set: %v", err)
		}
		role := reloadStrictCascade(t, proj).Orchestrator.Roles["coder"]
		if role.Model != "m-two" || role.Prompt != "a  b: c" {
			t.Errorf("json role = %+v", role)
		}
	})

	t.Run("handleConfigSet direct token slice contract", func(t *testing.T) {
		_, proj, cl, cfg := setupBridgeCascade(t)
		ctx := core.Context{Config: cfg, ConfigSaver: cl, NonInteractive: true}
		if err := handleConfigSet(ctx, []string{promptKey, "a  b"}); err != nil {
			t.Fatalf("direct handleConfigSet single value: %v", err)
		}
		if err := handleConfigSet(ctx, []string{promptKey, "a", "b"}); err != nil {
			t.Fatalf("direct handleConfigSet multi token: %v", err)
		}
		v, _ := config.GetConfigField(reloadStrictCascade(t, proj), promptKey)
		if config.FormatConfigValue(v) != "a b" {
			t.Errorf("multi token join = %q, want %q", config.FormatConfigValue(v), "a b")
		}
	})
}

func selectorSpyContext(cfg *config.Config, called *bool) core.Context {
	markCalled := func(string, []tui.SelectorItem, string, func(string, bool)) { *called = true }
	return core.Context{
		Config: cfg, NonInteractive: false,
		SelectOptionFunc: markCalled,
		SelectOptionKeyedFunc: func(string, []tui.SelectorItem, string, tui.SelectorKeymap, func(string, bool)) {
			*called = true
		},
		SelectOptionStickyFunc: markCalled,
	}
}

func assertBareConfigGetSummary(t *testing.T, out string, wantCount int, selectorCalled bool) {
	t.Helper()
	if !strings.Contains(out, "/config:schema") || !strings.Contains(out, "orchestrator") || !strings.Contains(out, "tools") ||
		!strings.Contains(strings.ToLower(out), "settable") || !strings.Contains(out, fmt.Sprint(wantCount)) {
		t.Errorf("bare /config:get summary incomplete:\n%s", out)
	}
	if selectorCalled {
		t.Error("bare /config:get opened an interactive selector")
	}
}

func assertSchemaAndCompletions(t *testing.T, r *core.CommandRouter, ctx core.Context, selectorCalled bool) {
	t.Helper()
	sOut, err := execStrictSlash(r, ctx, "/config:schema")
	if err != nil {
		t.Fatalf("/config:schema err: %v", err)
	}
	if !strings.Contains(sOut, "orchestrator.roles.") || !strings.Contains(sOut, "tools.enabled.") || !strings.Contains(sOut, "—") {
		t.Errorf("/config:schema output missing patterns:\n%.400s", sOut)
	}
	if selectorCalled {
		t.Error("/config:schema opened an interactive selector")
	}
	assertConfigSubCompletions(t)
}

func assertConfigSubCompletions(t *testing.T) {
	t.Helper()
	cmd := &ConfigCommand{}
	getKeys := extractPrefixedCompletionKeys(cmd.CompleteArgs(core.Context{}, "get:"), "get:")
	if len(getKeys) == 0 {
		t.Error("get: key completions empty")
	}
	foundSchema := false
	for _, sc := range cmd.CompleteArgs(core.Context{}, "") {
		if sc.Value == "schema" || sc.Value == "schema:" {
			foundSchema = true
		}
	}
	if !foundSchema {
		t.Error("schema missing from subcommand completions")
	}
}

func TestConfigGetBareSchemaListAndCompletion(t *testing.T) {
	specs := ConfigSchemaList()
	if len(specs) == 0 {
		t.Fatal("ConfigSchemaList returned empty list")
	}
	for _, sp := range specs {
		if sp.Pattern == "" || sp.Summary == "" || sp.ExampleKey == "" {
			t.Fatalf("incomplete spec in ConfigSchemaList: %+v", sp)
		}
	}
	r := strictConfigRouter(t)
	selectorCalled := false
	ctx := selectorSpyContext(bridgeFixtureConfig(t), &selectorCalled)
	out, err := execStrictSlash(r, ctx, "/config:get")
	if err != nil {
		t.Fatalf("bare /config:get err: %v", err)
	}
	assertBareConfigGetSummary(t, out, len(specs), selectorCalled)
	assertSchemaAndCompletions(t, r, ctx, selectorCalled)
}

func TestConfigReloadNonRacyAndErrorPropagating(t *testing.T) {
	ctxNil := core.Context{}
	if err := handleConfigReload(ctxNil); err == nil {
		t.Fatal("handleConfigReload with nil saver returned nil error")
	}

	saver := newStrictStateSaver()
	saver.reloadErr = errors.New("injected reload read failure")
	ctxErr := core.Context{Config: &config.Config{}, ConfigSaver: saver}
	if err := handleConfigReload(ctxErr); err == nil || !strings.Contains(err.Error(), "injected reload read failure") {
		t.Fatalf("reload error not propagated: %v", err)
	}

	home, proj, cl, cfg := setupBridgeCascade(t)
	_ = home
	bootPtr := cfg
	bootCopy := *cfg.DeepCopy()
	freshMode := "yolo"
	writeBridgeTestFile(t, filepath.Join(proj, ".goa", "config.yaml"),
		string(readStrictFile(t, filepath.Join(proj, ".goa", "config.yaml")))+"\nexecution:\n  mode: "+freshMode+"\n")
	saver2 := &reloadDelegateSaver{ConfigSaver: cl}
	var published *config.Config
	ctx := core.Context{
		Config:      bootPtr,
		ConfigSaver: saver2,
		PublishLiveConfigFunc: func(c *config.Config) {
			published = c
		},
	}
	if err := handleConfigReload(ctx); err != nil {
		t.Fatalf("handleConfigReload real cascade: %v", err)
	}
	if !reflect.DeepEqual(*bootPtr, bootCopy) {
		t.Error("reload mutated shared ctx.Config struct in place (*ctx.Config = *fresh race)")
	}
	if published == nil || string(published.Execution.Mode) != freshMode {
		t.Errorf("reloaded snapshot not published: %+v", published)
	}
	reloaded := reloadStrictCascade(t, proj)
	if string(reloaded.Execution.Mode) != freshMode {
		t.Errorf("disk reload mode = %q, want %q", reloaded.Execution.Mode, freshMode)
	}
}

type reloadDelegateSaver struct {
	config.ConfigSaver
}

func (s *reloadDelegateSaver) Reload() (*config.Config, error) {
	return s.ConfigSaver.Reload()
}

type strictTeamSpy struct {
	active        string
	updated       int
	drifted       int
	activations   []string
	deactivations int
}

func (s *strictTeamSpy) Activate(name string) error {
	s.activations = append(s.activations, name)
	s.active = name
	return nil
}
func (s *strictTeamSpy) Deactivate() error           { s.deactivations++; s.active = ""; return nil }
func (s *strictTeamSpy) UpdateConfig(*config.Config) { s.updated++ }
func (s *strictTeamSpy) MarkDrift()                  { s.drifted++ }

func TestSyncRuntimeConfigDiffAppliesWithoutPersisting(t *testing.T) {
	base := bridgeFixtureConfig(t)
	saver := newStrictStateSaver()
	live := base.DeepCopy()
	am, reg := newSyncLiveAgentManager(t, live, nil)
	teamSpy := &strictTeamSpy{}
	poolReconfigs := 0
	ctx := core.Context{
		Config:                   live,
		ConfigSaver:              saver,
		AgentManager:             am,
		ToolRegistry:             reg,
		TeamManager:              teamSpy,
		ReconfigurePoolRolesFunc: func(*config.Config) { poolReconfigs++ },
	}
	ctx.ToolFactory = syncProbeToolFactory()
	wasEnabled := base.Tools.Enabled.Agent
	live.Tools.Enabled.Agent = !wasEnabled
	live.MultiAgent.MaxCompanionCycles = base.MultiAgent.MaxCompanionCycles + 3
	live.Teams.Active = "qa-pair"

	if err := SyncRuntimeConfigDiff(ctx, base, live); err != nil {
		t.Fatalf("SyncRuntimeConfigDiff err: %v", err)
	}
	if got := len(saver.snapshotVals()); got != 0 {
		t.Errorf("SyncRuntimeConfigDiff wrote %d keys to saver, want 0", got)
	}
	if saver.calls != 0 {
		t.Errorf("SyncRuntimeConfigDiff invoked saver %d times, want 0", saver.calls)
	}
	if base.Tools.Enabled.Agent != wasEnabled || base.Teams.Active != "" {
		t.Errorf("SyncRuntimeConfigDiff mutated oldCfg: %+v", base.Tools.Enabled)
	}
	if len(teamSpy.activations) != 1 || teamSpy.activations[0] != "qa-pair" {
		t.Errorf("team activation calls = %v, want [qa-pair]", teamSpy.activations)
	}
	if teamSpy.updated == 0 {
		t.Error("team manager UpdateConfig not called on config diff")
	}
	if poolReconfigs == 0 {
		t.Error("pool roles not reconfigured on config diff")
	}
}

func drainStrictChatEvents(bus *event.Bus) []event.ChatEvent {
	var out []event.ChatEvent
	for {
		select {
		case ev := <-bus.Chat:
			out = append(out, ev)
		default:
			return out
		}
	}
}

func chatEventsContain(evs []event.ChatEvent, substr string) bool {
	for _, ev := range evs {
		if ev.SystemMessage != nil && strings.Contains(ev.SystemMessage.Text, substr) {
			return true
		}
		if ev.Flash != nil && strings.Contains(ev.Flash.Text, substr) {
			return true
		}
	}
	return false
}

func runStrictBusFeedbackCase(t *testing.T, interactive bool, line, wantSubstr string) int {
	t.Helper()
	_, _, cl, cfg := setupBridgeCascade(t)
	bus := event.MakeBus(16, 16, 64, 16)
	ctx := core.Context{
		Config: cfg, ConfigSaver: cl, EventBus: bus, NonInteractive: !interactive,
	}
	r := strictConfigRouter(t)
	_, _ = execStrictSlash(r, ctx, line)
	evs := drainStrictChatEvents(bus)
	if wantSubstr != "" && !chatEventsContain(evs, wantSubstr) {
		t.Errorf("events after %q missing %q: %+v", line, wantSubstr, evs)
	}
	return len(evs)
}

func TestConfigCommandFeedbackOnEventBus(t *testing.T) {
	t.Run("interactive get visible", func(t *testing.T) {
		runStrictBusFeedbackCase(t, true, "/config:get:teams.active", "home-team")
	})
	t.Run("interactive set success visible", func(t *testing.T) {
		runStrictBusFeedbackCase(t, true, "/config:set:teams.active:proj-team", "Set teams.active = proj-team")
	})
	t.Run("interactive set error visible", func(t *testing.T) {
		runStrictBusFeedbackCase(t, true, "/config:set:teams.active:ghost-nope", "ghost-nope")
	})
	t.Run("interactive get unknown visible", func(t *testing.T) {
		runStrictBusFeedbackCase(t, true, "/config:get:nonexistent.key", "unknown config key")
	})
	t.Run("non-interactive emits no chat events", func(t *testing.T) {
		for _, line := range []string{
			"/config:get:teams.active", "/config:set:teams.active:proj-team",
			"/config:set:teams.active:ghost-nope", "/config:get:nonexistent.key",
		} {
			if n := runStrictBusFeedbackCase(t, false, line, ""); n != 0 {
				t.Errorf("non-interactive %q emitted %d chat events, want 0", line, n)
			}
		}
	})
}

type strictToolReconcileCall struct {
	name    string
	enabled bool
}

func TestApplyConfigSetStrictExplicitToolKeyReappliesUnchangedFlag(t *testing.T) {
	base := bridgeFixtureConfig(t)
	base.Tools.Enabled.DelegateTo = false
	cfg := base.DeepCopy()
	saver := newStrictStateSaver()
	pool := multiagent.NewAgentPool(agenticprovider.Model{}, agenticprovider.StreamOptions{}, nil)
	am, reg := newSyncLiveAgentManager(t, cfg, nil)
	var calls []strictToolReconcileCall
	ctx := core.Context{
		Config:         cfg,
		ConfigSaver:    saver,
		NonInteractive: true,
		AgentManager:   am,
		AgentPool:      pool,
		ToolRegistry:   reg,
		ToolFactory:    syncProbeToolFactory(),
		ReconcileAgentDrivenToolsFunc: func(name string, enabled bool) {
			calls = append(calls, strictToolReconcileCall{name: name, enabled: enabled})
		},
	}

	// Config flag is already false, but session agent-driven state has
	// delegate_to live-on: an explicit set must still deliver the toggle.
	if err := ApplyConfigSetStrict(ctx, "tools.enabled.delegate_to", "false"); err != nil {
		t.Fatalf("set delegate_to false: %v", err)
	}
	if len(calls) != 1 || calls[0].name != "delegate_to" || calls[0].enabled {
		t.Fatalf("delegate_to reconcile calls = %+v, want single (delegate_to, false)", calls)
	}
	if pool.GoaConfig() != ctx.Config {
		t.Errorf("pool.GoaConfig() (%p) != live ctx.Config (%p): pool detached from live config", pool.GoaConfig(), ctx.Config)
	}

	// An unrelated tool set must NOT re-send delegate_to (would clobber session
	// explicitOff overrides with a value the user did not ask for).
	calls = nil
	if err := ApplyConfigSetStrict(ctx, "tools.enabled.agent", "true"); err != nil {
		t.Fatalf("set agent true: %v", err)
	}
	for _, c := range calls {
		if c.name == "delegate_to" {
			t.Errorf("unrelated tools.enabled.agent set re-applied delegate_to toggle: %+v", calls)
		}
	}
}
