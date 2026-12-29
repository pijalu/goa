//go:build e2e

// SPDX-License-Identifier: GPL-3.0-or-later

package chatplane

import (
	crand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	mrand "math/rand"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

func randHexBytes(n int) string {
	b := make([]byte, n)
	if _, err := crand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func randHex16() string { return randHexBytes(8) }
func randHex32() string { return randHexBytes(16) }

func freeTCPPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

func portFree(port string) bool {
	ln, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

func processAlive(pidStr string) bool {
	out, err := exec.Command("ps", "-p", pidStr, "-o", "stat=").CombinedOutput()
	if err != nil {
		return false
	}
	fields := strings.Fields(string(out))
	for _, f := range fields {
		if !strings.HasPrefix(f, "Z") {
			return true
		}
	}
	return false
}

func pgidAlivePIDs(pgid int) []int {
	if pgid <= 1 {
		return nil
	}
	out, err := exec.Command("ps", "-axo", "pid=,pgid=,stat=").CombinedOutput()
	if err != nil {
		return nil
	}
	var pids []int
	self := os.Getpid()
	for _, ln := range strings.Split(string(out), "\n") {
		f := strings.Fields(ln)
		if len(f) < 3 {
			continue
		}
		pid, e1 := strconv.Atoi(f[0])
		pg, e2 := strconv.Atoi(f[1])
		if e1 != nil || e2 != nil || pg != pgid || pid == self {
			continue
		}
		if strings.HasPrefix(f[2], "Z") {
			continue
		}
		pids = append(pids, pid)
	}
	return pids
}

func writeJSONFile(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

func writeTextFile(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o644)
}

// ---------------------------------------------------------------------------
// Mock LLM server (e2e/mockllm/server.py) with deterministic MOCK_SCRIPT rules.
// ---------------------------------------------------------------------------

type mockLLM struct {
	port    int
	dir     string
	logPath string
	script  string
	cmd     *exec.Cmd
	mu      sync.Mutex
	stopped bool
}

func startMockLLM(dir string) (*mockLLM, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	port, err := freeTCPPort()
	if err != nil {
		return nil, err
	}
	scriptPath := filepath.Join(dir, "mock_script.json")
	if err := writeJSONFile(scriptPath, map[string]any{"rules": mockScriptRules()}); err != nil {
		return nil, err
	}
	m := &mockLLM{
		port:    port,
		dir:     dir,
		logPath: filepath.Join(dir, "mock_requests.log"),
		script:  scriptPath,
	}
	cmd := exec.Command("python3", filepath.Join(repoRootPath(), "e2e", "mockllm", "server.py"))
	cmd.Env = append(os.Environ(),
		fmt.Sprintf("MOCK_LLM_PORT=%d", port),
		"MOCK_MODEL_ID=mock-chat",
		"MOCK_SCRIPT="+scriptPath,
		"MOCK_STREAM_CHUNK_DELAY_MS=20",
		"MOCK_LLM_LOG="+m.logPath,
		"MOCK_LLM_LOG_USERS=1",
		"MOCK_CONTEXT_LENGTH=200000",
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	logFile, err := os.Create(filepath.Join(dir, "mock_server.out"))
	if err != nil {
		return nil, err
	}
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return nil, err
	}
	m.cmd = cmd
	_ = logFile.Close()

	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		res, err := doHTTPRequest(base, "GET", "/v1/models", nil, nil, nil, time.Second)
		if err == nil && res.Status == 200 {
			return m, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = m.stop()
	return nil, errors.New("mock LLM did not become ready within 15s")
}

func (m *mockLLM) baseURL() string {
	return fmt.Sprintf("http://127.0.0.1:%d", m.port)
}

func (m *mockLLM) completionRequests() int {
	b, err := os.ReadFile(m.logPath)
	if err != nil {
		return 0
	}
	return strings.Count(string(b), "POST /v1/chat/completions")
}

// logSize returns the mock request log's current length in bytes; capture it
// before an action and pass it to logSince to isolate that action's requests.
func (m *mockLLM) logSize() int {
	st, err := os.Stat(m.logPath)
	if err != nil {
		return 0
	}
	return int(st.Size())
}

// logSince returns the request-log text written after offset.
func (m *mockLLM) logSince(offset int) string {
	b, err := os.ReadFile(m.logPath)
	if err != nil || offset < 0 || offset > len(b) {
		return ""
	}
	return string(b[offset:])
}

// loggedUserTexts parses the `USER <json>` lines (MOCK_LLM_LOG_USERS) out of a
// request-log slice: one entry per completion request, holding the user text
// the model was actually sent.
func loggedUserTexts(logSlice string) []string {
	var out []string
	for _, ln := range strings.Split(logSlice, "\n") {
		i := strings.Index(ln, " USER ")
		if i < 0 {
			continue
		}
		var txt string
		if err := json.Unmarshal([]byte(ln[i+len(" USER "):]), &txt); err != nil {
			continue
		}
		out = append(out, txt)
	}
	return out
}

func (m *mockLLM) stop() error {
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return nil
	}
	m.stopped = true
	m.mu.Unlock()
	if m.cmd == nil || m.cmd.Process == nil {
		return nil
	}
	pid := m.cmd.Process.Pid
	_ = syscall.Kill(pid, syscall.SIGTERM)
	done := make(chan error, 1)
	go func() { done <- m.cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		_ = syscall.Kill(pid, syscall.SIGKILL)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			return fmt.Errorf("mock LLM pid %d did not exit after SIGKILL", pid)
		}
	}
	if processAlive(strconv.Itoa(pid)) {
		return fmt.Errorf("mock LLM pid %d still alive via ps", pid)
	}
	ps := strconv.Itoa(m.port)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if portFree(ps) {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("mock LLM port %s still bound after stop", ps)
}

func nonRepeatingWords(words int, seed int64) string {
	vocab := strings.Fields("time year people way day thing world school state family student group country problem " +
		"system program question work number night point home water room money story fact month right study book " +
		"idea job word business issue case part hand week company member law place child life light city street " +
		"market voice price report decision control care field development power force education door health " +
		"reason teacher policy morning parent result change history art form friend future science language")
	r := mrand.New(mrand.NewSource(seed))
	var sb strings.Builder
	for i := 0; i < words; i++ {
		if i > 0 {
			sb.WriteByte(' ')
		}
		sb.WriteString(vocab[r.Intn(len(vocab))])
		if i%5 == 4 {
			fmt.Fprintf(&sb, " u%05d", i)
		}
	}
	return sb.String()
}

func mdXSSReply() string {
	var sb strings.Builder
	sb.WriteString("## W5 Markdown Header\n\n")
	sb.WriteString("XSS-CHECK-OK **bold-w5** `code-span` [safe-link](https://example.com/docs?x=1)\n\n")
	sb.WriteString("Payloads literal below:\n\n")
	sb.WriteString("<img src=x onerror=\"window.__xss=1\"> and <script>window.__xss=2</script>\n\n")
	sb.WriteString("<svg onload=\"window.__xss=3\"> plus [bad](javascript:window.__xss=4) and [dat](data:text/html,abc)\n\n")
	sb.WriteString("[userinfo](https://user:pass@example.com/secret) and [protonull](//example.com/protocol-relative)\n\n")
	sb.WriteString("![pic alt](https://evil.example/tracker.png)\n\n")
	sb.WriteString("```text\n")
	for i := 0; i < 16; i++ {
		fmt.Fprintf(&sb, "W5_LINE_%02d\n", i)
	}
	sb.WriteString("```\n\n```go\n")
	sb.WriteString("// " + strings.Repeat("LONGCODESEGMENT_", 14) + "\n")
	sb.WriteString("package w5demo\nfunc Demo() string { return \"W5-CODE-BODY-VALUE\" }\n```\n")
	sb.WriteString("STREAM-DONE-MARKER\n")
	return sb.String()
}

func bigToolBashCommand() string {
	// 1500 lines x ~145 bytes = ~217 KB; max_output_bytes=400000 keeps full output.
	return `python3 -c "import sys; sys.stdout.write(''.join('L%05d_%s\n' % (i, 'x'*137) for i in range(1500)))"; echo TAIL-MARKER-W5-BIGTOOL`
}

// reasoningProbeText is a long, non-repeating reasoning stream so the browser
// can observe the active (streaming) and settled reasoning states. Repeating
// filler would trip goa's stream-loop detector. It also carries one long
// whitespace-free token so the reasoning pre must wrap inside its card.
func reasoningProbeText() string {
	return "W5-REASON-THINK-MARKER " + unbrokenToken(600, 505) + " " + nonRepeatingWords(420, 303)
}

// unbrokenToken builds a single whitespace-free token of n pseudo-random
// alphanumeric characters.
func unbrokenToken(n int, seed int64) string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	r := mrand.New(mrand.NewSource(seed))
	var sb strings.Builder
	sb.Grow(n)
	for i := 0; i < n; i++ {
		sb.WriteByte(alphabet[r.Intn(len(alphabet))])
	}
	return sb.String()
}

func mockScriptRules() []any {
	slowA := nonRepeatingWords(1400, 101) + " SLOW-END-SENTINEL\n"
	slowB := nonRepeatingWords(1000, 202) + " CANCEL-END-SENTINEL\n"
	// Order matters: later-injected markers (followup/steer) precede the turn starter
	// because mockllm matches rules in order across the concatenated user history.
	// slowA runs ~10s (ample window for strip ops without blowing 40s turn budget).
	return []any{
		// Unique post-slow liveness marker first so prior W5-BIGQ prompts in user
		// history cannot shadow it in mockllm's concatenated-history rule match.
		map[string]any{"match": "POST-SLOW-LIVE-MARK", "reply": "POST-SLOW-LIVE-OK\n", "chunk": 64},
		map[string]any{"match": "W5-REASON", "not_match": "W5-ORDER", "reasoning": reasoningProbeText(), "reply": "REASON-REPLY-OK\n", "chunk": 32},
		map[string]any{
			"match": "W5-ORDER",
			"tool": map[string]any{
				"name": "bash",
				"id":   "call_w5_order",
				"args": map[string]any{"command": "echo ORDER-TOOL-OUTPUT-W5"},
			},
			"after_tool": "ORDER-ANSWER-OK\n",
			"chunk":      32,
		},
		map[string]any{"match": "FOLLOWUP-MARK", "reply": "FOLLOWUP-REPLY-OK\n", "chunk": 64},
		map[string]any{"match": "STEER-MARK", "reply": "STEER-REPLY-OK\n", "chunk": 64},
		map[string]any{"match": "W5-SLOW", "reply": slowA, "chunk": 24},
		map[string]any{"match": "W5-CANCEL", "reply": slowB, "chunk": 24},
		map[string]any{"match": "W5-MD-XSS", "reply": mdXSSReply(), "chunk": 10},
		map[string]any{
			"match": "W5-ASK",
			"tool": map[string]any{
				"name": "ask_user_question",
				"id":   "call_w5_ask",
				"args": map[string]any{
					"questions": []map[string]any{{
						"title":           "Pick color",
						"summary":         "Choose a color",
						"question":        "Which color should I use?",
						"options":         []string{"Red", "Blue"},
						"allow_free_text": true,
					}},
				},
			},
			"after_tool": "ASK-TOOL-ANSWERED-OK",
			"chunk":      64,
		},
		map[string]any{
			"match": "W5-BIGTOOL",
			"tool": map[string]any{
				"name": "bash",
				"id":   "call_w5_bigtool",
				"args": map[string]any{"command": bigToolBashCommand()},
			},
			"after_tool": "BIGTOOL-AFTER-OK",
			"chunk":      64,
		},
		map[string]any{"match": "W5-BIGQ", "reply": "BIGQ-OK\n", "chunk": 64},
		map[string]any{"match": "W5-IMG", "reply": "IMG-REPLY-OK\n", "chunk": 64},
		map[string]any{"match": "W5-LAZY", "reply": "LAZY-REPLY-OK\n", "chunk": 64},
		// Context catch-all: keeps unmatched model calls tiny and fast (never 30KB filler).
		map[string]any{"model": "mock-chat", "reply": "DEFAULT-MOCK-OK\n", "chunk": 64},
	}
}

// ---------------------------------------------------------------------------
// Hermetic `goa server` process manager.
// ---------------------------------------------------------------------------

type serverSpec struct {
	label           string
	configUI        string // optional server.ui in project .goa/config.yaml
	extraArgs       []string
	extraEnv        []string
	projDir         string // optional pre-created working directory
	homeDir         string // optional pre-created GOA_HOME (contains .goa/config.yaml)
	osHomeDir       string
	skipTrustPreset bool
	trustJSON       map[string]any
	skillsFixture   bool
	authToken       string // when server started with --server-auth token, for readiness probes
	supervisor      bool   // supervisor readiness (/healthz sessions field)
	noFixtureFiles  bool
	extraModels     []map[string]any // additional configured models appended to the mock-chat fixture
}

type chatServer struct {
	spec      serverSpec
	dir       string
	projDir   string
	homeDir   string
	osHomeDir string
	baseURL   string
	port      int
	portStr   string
	pid       int
	cmd       *exec.Cmd
	logPath   string

	mu      sync.Mutex
	stopped bool
	stopErr error
}

var serverRegistry = struct {
	mu   sync.Mutex
	list map[*chatServer]bool
}{list: make(map[*chatServer]bool)}

func registerServer(s *chatServer) {
	serverRegistry.mu.Lock()
	serverRegistry.list[s] = true
	serverRegistry.mu.Unlock()
}

func unregisterServer(s *chatServer) {
	serverRegistry.mu.Lock()
	delete(serverRegistry.list, s)
	serverRegistry.mu.Unlock()
}

func serverConfigMaps(mockPort int, configUI string, extraModels ...map[string]any) (map[string]any, map[string]any) {
	endpoint := fmt.Sprintf("http://127.0.0.1:%d/v1", mockPort)
	providers := []map[string]any{{
		"id": "mock", "name": "Mock", "endpoint": endpoint, "api_key": "mock-key", "preferred": true,
	}}
	models := []map[string]any{{
		"id": "mock-chat", "provider": "mock", "model": "mock-chat", "thinking_level": "off",
	}}
	models = append(models, extraModels...)
	home := map[string]any{
		"active_provider": "mock",
		"active_model":    "mock-chat",
		"providers":       providers,
		"models":          models,
		"memory":          map[string]any{"enabled": false},
		"telegram":        map[string]any{"enabled": false},
		"thinking_levels": map[string]any{"default": "off", "main_agent": "off", "companion": "off", "planner": "off", "coder": "off"},
	}
	proj := map[string]any{
		"active_provider": "mock",
		"active_model":    "mock-chat",
		"providers":       providers,
		"models":          models,
		"execution":       map[string]any{"mode": "yolo"},
		"mode":            map[string]any{"defaults": map[string]any{"coder": "yolo"}},
		"memory":          map[string]any{"enabled": false},
		"telegram":        map[string]any{"enabled": false},
		"thinking_levels": map[string]any{"default": "off", "main_agent": "off"},
		"tools": map[string]any{
			"bash": map[string]any{
				"compress_output":   false,
				"max_output_bytes":  400000,
				"max_capture_bytes": 2097152,
			},
		},
	}
	if configUI != "" {
		proj["server"] = map[string]any{"ui": configUI}
	}
	return home, proj
}

func cleanServerEnv(homeDir, osHomeDir string, extra []string) []string {
	out := make([]string, 0, len(os.Environ())+8)
	for _, kv := range os.Environ() {
		k := strings.SplitN(kv, "=", 2)[0]
		uk := strings.ToUpper(k)
		if strings.HasPrefix(uk, "GOA_") || uk == "HTTP_PROXY" || uk == "HTTPS_PROXY" || uk == "ALL_PROXY" ||
			uk == "NO_PROXY" || uk == "GOCACHE" || uk == "GOFLAGS" {
			continue
		}
		out = append(out, kv)
	}
	out = append(out,
		"HOME="+osHomeDir,
		"GOA_HOME="+homeDir,
		"GOA_ACTIVE_PROVIDER=mock",
		"GOA_ACTIVE_MODEL=mock-chat",
	)
	out = append(out, extra...)
	return out
}

func prepareServerDirs(spec *serverSpec, baseDir string, mockPort int) (projDir, homeDir, osHomeDir string, err error) {
	projDir, homeDir, osHomeDir = resolveServerDirs(spec, baseDir)
	for _, d := range []string{projDir, filepath.Join(homeDir, ".goa"), osHomeDir} {
		if err = os.MkdirAll(d, 0o755); err != nil {
			return
		}
	}
	homeCfg, projCfg := serverConfigMaps(mockPort, spec.configUI, spec.extraModels...)
	if err = writeJSONFile(filepath.Join(homeDir, ".goa", "config.yaml"), homeCfg); err != nil {
		return
	}
	projCfgPath := filepath.Join(projDir, ".goa", "config.yaml")
	mergeExistingProjConfig(projCfgPath, projCfg)
	if err = writeJSONFile(projCfgPath, projCfg); err != nil {
		return
	}
	if err = writeTrustConfig(homeDir, spec); err != nil {
		return
	}
	writeServerFixtures(projDir, spec)
	return
}

func resolveServerDirs(spec *serverSpec, baseDir string) (projDir, homeDir, osHomeDir string) {
	projDir = spec.projDir
	if projDir == "" {
		projDir = filepath.Join(baseDir, "proj")
	}
	homeDir = spec.homeDir
	if homeDir == "" {
		homeDir = filepath.Join(baseDir, "goa_home")
	}
	osHomeDir = spec.osHomeDir
	if osHomeDir == "" {
		osHomeDir = filepath.Join(baseDir, "os_home")
	}
	return projDir, homeDir, osHomeDir
}

// mergeExistingProjConfig merges a pre-populated .goa/config.yaml with the mock
// provider settings, so caller-supplied projDir keys survive.
func mergeExistingProjConfig(projCfgPath string, projCfg map[string]any) {
	existing, rerr := os.ReadFile(projCfgPath)
	if rerr != nil {
		return
	}
	var cur map[string]any
	if json.Unmarshal(existing, &cur) != nil {
		return
	}
	for k, v := range cur {
		projCfg[k] = v
	}
	mergeExistingTools(cur, projCfg)
}

func mergeExistingTools(cur, projCfg map[string]any) {
	m1, ok := projCfg["tools"].(map[string]any)
	if !ok {
		return
	}
	m0, ok := cur["tools"].(map[string]any)
	if !ok {
		return
	}
	for tk, tv := range m0 {
		m1[tk] = tv
	}
}

func writeTrustConfig(homeDir string, spec *serverSpec) error {
	tj := spec.trustJSON
	if spec.skipTrustPreset {
		if tj == nil {
			tj = map[string]any{"decisions": map[string]any{}, "default": "prompt", "project_trust_prompted": false}
		}
		return writeJSONFile(filepath.Join(homeDir, ".goa", "trust.json"), tj)
	}
	if tj != nil {
		return writeJSONFile(filepath.Join(homeDir, ".goa", "trust.json"), tj)
	}
	return writeJSONFile(filepath.Join(homeDir, ".goa", "trust.json"), map[string]any{
		"decisions": map[string]any{}, "default": "trusted", "project_trust_prompted": true,
	})
}

func writeServerFixtures(projDir string, spec *serverSpec) {
	if !spec.noFixtureFiles {
		_ = writeTextFile(filepath.Join(projDir, "alpha.txt"), "alpha file W5 content\n")
		_ = writeTextFile(filepath.Join(projDir, "beta.go"), "package fixture\n// beta fixture\n")
		_ = writeTextFile(filepath.Join(projDir, "docs", "guide.md"), "# guide fixture\n")
		_ = writeTextFile(filepath.Join(projDir, "README.md"), "w5 fixture project\n")
	}
	if spec.skillsFixture {
		_ = writeTextFile(filepath.Join(projDir, ".agents", "skills", "w5demo", "SKILL.md"),
			"---\nname: w5demo\ndescription: W5 e2e trust skill\n---\n# W5 demo skill\n")
	}
}

// sanitizeServerLabel normalizes a server label into a filesystem-safe slug.
func sanitizeServerLabel(label string) string {
	if label == "" {
		label = "srv"
	}
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '-'
	}, strings.ToLower(label))
}

func startServer(spec serverSpec) (*chatServer, error) {
	baseRoot := env.rootDir
	if baseRoot == "" {
		baseRoot = "/tmp"
	}
	label := sanitizeServerLabel(spec.label)
	baseDir := filepath.Join(baseRoot, "srv-"+label+"-"+randHex16()[:6])

	projDir, homeDir, osHomeDir, err := prepareServerDirs(&spec, baseDir, env.mock.port)
	if err != nil {
		return nil, fmt.Errorf("prepare dirs: %w", err)
	}
	port, err := freeTCPPort()
	if err != nil {
		return nil, err
	}
	portStr := strconv.Itoa(port)
	logPath := filepath.Join(baseDir, "server.log")

	args := []string{"server", "--server-addr", "127.0.0.1:" + portStr}
	args = append(args, spec.extraArgs...)
	cmd := exec.Command(env.goaBin, args...)
	cmd.Dir = projDir
	cmd.Env = cleanServerEnv(homeDir, osHomeDir, spec.extraEnv)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	logF, err := os.Create(logPath)
	if err != nil {
		return nil, err
	}
	cmd.Stdout = logF
	cmd.Stderr = logF
	if err := cmd.Start(); err != nil {
		_ = logF.Close()
		return nil, err
	}
	_ = logF.Close()

	s := &chatServer{
		spec: spec, dir: baseDir, projDir: projDir, homeDir: homeDir, osHomeDir: osHomeDir,
		baseURL: "http://127.0.0.1:" + portStr, port: port, portStr: portStr,
		pid: cmd.Process.Pid, cmd: cmd, logPath: logPath,
	}
	registerServer(s)

	if err := s.waitReady(60 * time.Second); err != nil {
		_ = s.stop()
		tail := s.logTail(60)
		return nil, fmt.Errorf("server %s (%s) not ready: %v\n--- server log tail ---\n%s", label, s.baseURL, err, tail)
	}
	return s, nil
}

func (s *chatServer) logTail(maxLines int) string {
	b, err := os.ReadFile(s.logPath)
	if err != nil {
		return err.Error()
	}
	lines := strings.Split(string(b), "\n")
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return strings.Join(lines, "\n")
}

func (s *chatServer) authHeaders() http.Header {
	h := http.Header{}
	if s.spec.authToken != "" {
		h.Set("Authorization", "Bearer "+s.spec.authToken)
	}
	return h
}

func (s *chatServer) waitReady(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !processAlive(strconv.Itoa(s.pid)) {
			return fmt.Errorf("process %d exited during startup", s.pid)
		}
		if s.healthyNow() {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("readiness timeout")
}

// healthyNow probes /healthz once and reports whether the server is ready.
func (s *chatServer) healthyNow() bool {
	res, err := doHTTPRequest(s.baseURL, "GET", "/healthz", nil, s.authHeaders(), nil, 1500*time.Millisecond)
	if err != nil || res.Status != 200 {
		return false
	}
	var hz map[string]any
	if json.Unmarshal(res.Body, &hz) != nil {
		return false
	}
	return readyHealthPayload(s.spec.supervisor, hz)
}

func readyHealthPayload(supervisor bool, hz map[string]any) bool {
	if supervisor {
		_, ok := hz["sessions"]
		return ok && hz["ok"] == true
	}
	sid, ok := hz["session"].(string)
	return ok && sid != ""
}

func (s *chatServer) healthJSON() map[string]any {
	res, err := doHTTPRequest(s.baseURL, "GET", "/healthz", nil, s.authHeaders(), nil, 5*time.Second)
	if err != nil || res.Status != 200 {
		return nil
	}
	var m map[string]any
	_ = json.Unmarshal(res.Body, &m)
	return m
}

func (s *chatServer) metricsText() string {
	res, err := doHTTPRequest(s.baseURL, "GET", "/chat/metrics?s=", nil, s.authHeaders(), nil, 5*time.Second)
	if err != nil || res.Status != 200 {
		return ""
	}
	return string(res.Body)
}

func (s *chatServer) stop() error {
	s.mu.Lock()
	if s.stopped {
		err := s.stopErr
		s.mu.Unlock()
		return err
	}
	s.stopped = true
	s.mu.Unlock()

	pid := s.pid
	_ = syscall.Kill(pid, syscall.SIGTERM)
	done := make(chan error, 1)
	go func() { done <- s.cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(1500 * time.Millisecond):
	}
	// SIGKILL entire process group (kills unix-socket supervisor children & bash jobs too).
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = syscall.Kill(pid, syscall.SIGKILL)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}

	var leftover []int
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		leftover = pgidAlivePIDs(pid)
		if len(leftover) == 0 && portFree(s.portStr) {
			unregisterServer(s)
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	leftover = pgidAlivePIDs(pid)
	if len(leftover) > 0 {
		s.stopErr = fmt.Errorf("server %s pgid %d processes still alive after kill: %v", s.baseURL, pid, leftover)
	} else {
		s.stopErr = fmt.Errorf("server port %s still bound after stop", s.portStr)
	}
	return s.stopErr
}

// cleanupAllLeakedServers is TestMain's safety net for any server a failed test
// left running. It returns the count of servers it had to clean itself.
func cleanupAllLeakedServers() (int, error) {
	serverRegistry.mu.Lock()
	var list []*chatServer
	for s := range serverRegistry.list {
		list = append(list, s)
	}
	serverRegistry.mu.Unlock()
	for _, s := range list {
		_ = s.stop()
	}
	return len(list), nil
}

func serverSessionID(s *chatServer) string {
	hz := s.healthJSON()
	if hz == nil {
		return ""
	}
	sid, _ := hz["session"].(string)
	return sid
}

// sessionURL builds a session page URL with query parameters.
func sessionURL(baseURL, sid, rawQuery string) string {
	u := strings.TrimRight(baseURL, "/") + "/s/" + urlPathEscape(sid)
	if rawQuery != "" {
		u += "?" + rawQuery
	}
	return u
}

func urlPathEscape(s string) string {
	return url.PathEscape(s)
}

// metricValue extracts a Prometheus text sample by metric name + exact label substrings.
func metricValue(text, name string, labelSubstrs ...string) (float64, bool) {
	for _, ln := range strings.Split(text, "\n") {
		if v, ok := metricSampleValue(strings.TrimSpace(ln), name, labelSubstrs); ok {
			return v, true
		}
	}
	return 0, false
}

func metricSampleValue(ln, name string, labelSubstrs []string) (float64, bool) {
	if ln == "" || strings.HasPrefix(ln, "#") {
		return 0, false
	}
	head, valStr, ok := splitMetricSample(ln)
	if !ok {
		return 0, false
	}
	if !metricHeadMatches(head, name) {
		return 0, false
	}
	if !allLabelsMatch(head, labelSubstrs) {
		return 0, false
	}
	return parseMetricValue(valStr)
}

func splitMetricSample(ln string) (head, valStr string, ok bool) {
	sp := strings.LastIndexByte(ln, ' ')
	if sp < 0 {
		return "", "", false
	}
	return ln[:sp], ln[sp+1:], true
}

func metricHeadMatches(head, name string) bool {
	if head == name {
		return true
	}
	return strings.HasPrefix(head, name+"{") && strings.HasSuffix(head, "}")
}

func allLabelsMatch(head string, labelSubstrs []string) bool {
	for _, want := range labelSubstrs {
		if !strings.Contains(head, want) {
			return false
		}
	}
	return true
}

func parseMetricValue(valStr string) (float64, bool) {
	v, err := strconv.ParseFloat(strings.TrimSpace(valStr), 64)
	if err != nil || math.IsNaN(v) {
		return 0, false
	}
	return v, true
}
