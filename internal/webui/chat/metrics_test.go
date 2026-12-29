package chat

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type parsedProm struct {
	help        map[string]string
	types       map[string]string
	famOrder    []string
	vals        map[string]map[string]string
	seriesCount map[string]int
}

func newParsedProm() *parsedProm {
	return &parsedProm{
		help:        make(map[string]string),
		types:       make(map[string]string),
		vals:        make(map[string]map[string]string),
		seriesCount: make(map[string]int),
	}
}

func parsePromText(t *testing.T, text string) *parsedProm {
	t.Helper()
	p := newParsedProm()
	for _, line := range strings.Split(text, "\n") {
		addPromLine(t, p, line)
	}
	return p
}

func addPromLine(t *testing.T, p *parsedProm, line string) {
	t.Helper()
	if line == "" {
		return
	}
	if strings.HasPrefix(line, "# ") {
		parsePromHeader(p, line)
		return
	}
	parsePromSample(t, p, line)
}

func parsePromHeader(p *parsedProm, line string) {
	fields := strings.Fields(line)
	if len(fields) < 4 {
		return
	}
	rest := strings.TrimPrefix(line, "# "+fields[1]+" "+fields[2]+" ")
	switch fields[1] {
	case "HELP":
		p.help[fields[2]] = rest
		p.famOrder = append(p.famOrder, fields[2])
	case "TYPE":
		p.types[fields[2]] = rest
	}
}

func parsePromSample(t *testing.T, p *parsedProm, line string) {
	t.Helper()
	idx := strings.LastIndexByte(line, ' ')
	if idx < 0 {
		t.Fatalf("malformed prometheus sample line: %q", line)
	}
	key, val := line[:idx], line[idx+1:]
	name, labels := splitMetricKey(key)
	if p.vals[name] == nil {
		p.vals[name] = make(map[string]string)
	}
	p.vals[name][labels] = val
	p.seriesCount[name]++
}

func splitMetricKey(key string) (string, string) {
	if brace := strings.IndexByte(key, '{'); brace >= 0 {
		return key[:brace], key[brace:]
	}
	return key, ""
}

func lookupPromString(p *parsedProm, name, labels string) (string, bool) {
	byLabel, ok := p.vals[name]
	if !ok {
		return "", false
	}
	v, ok := byLabel[labels]
	return v, ok
}

func sampleVal(t *testing.T, p *parsedProm, name, labels string) string {
	t.Helper()
	v, ok := lookupPromString(p, name, labels)
	if !ok {
		t.Fatalf("metric series %s%s missing", name, labels)
	}
	return v
}

func sampleUint(t *testing.T, p *parsedProm, name, labels string) uint64 {
	t.Helper()
	v, err := strconv.ParseUint(sampleVal(t, p, name, labels), 10, 64)
	requireNoError(t, err)
	return v
}

func sampleFloat(t *testing.T, p *parsedProm, name, labels string) float64 {
	t.Helper()
	v, err := strconv.ParseFloat(sampleVal(t, p, name, labels), 64)
	requireNoError(t, err)
	return v
}

func TestMetricsAllowlistsAndDeterminism(t *testing.T) {
	t.Run("empty-family-shape-and-types", checkMetricsEmptyFamilyShape)
	t.Run("label-allowlists-and-normalization", checkMetricsAllowlistsAndCloseReasons)
	t.Run("histogram-buckets-sum-and-determinism", checkMetricsHistogramMathAndDeterminism)
	t.Run("serve-http-headers-and-body", checkMetricsServeHTTP)
	t.Run("gauge-sources-and-nil-receiver", checkMetricsSourcesAndNilReceiver)
	t.Run("lock-free-struct-layout", checkMetricsLockFreeStructLayout)
}

func expectedMetricFamilyNames() []string {
	names := []string{
		"action_duration_seconds", "actions_total", "active_connections", "active_drivers",
		"attachments_total", "bad_frames_total", "connections_total", "disconnects_total",
		"inbound_rate_limited_total", "pending_interactions", "projector_fallback_items_total",
		"resync_requests_total", "slow_clients_dropped_total", "snapshots_total",
	}
	for i := range names {
		names[i] = metricsPrefix + names[i]
	}
	return names
}

func checkMetricsEmptyFamilyShape(t *testing.T) {
	m := newMetrics(nil)
	text := m.String()
	if text != m.String() {
		t.Fatal("empty metrics scrape must be byte-identical across calls")
	}
	p := parsePromText(t, text)
	if !reflect.DeepEqual(p.famOrder, expectedMetricFamilyNames()) {
		t.Fatalf("family order wrong: %v", p.famOrder)
	}
	if len(p.help) != 14 || len(p.types) != 14 {
		t.Fatalf("expected 14 HELP and 14 TYPE, got %d/%d", len(p.help), len(p.types))
	}
	gotTypes := map[string]int{}
	for _, typ := range p.types {
		gotTypes[typ]++
	}
	if !reflect.DeepEqual(gotTypes, map[string]int{"counter": 10, "gauge": 3, "histogram": 1}) {
		t.Fatalf("TYPE distribution = %v", gotTypes)
	}
	assertExpectedSeriesCounts(t, p)
	assertUnlabelledSeriesOnly(t, p)

	kinds := AllowedActionKinds()
	if len(kinds) != 18 || !sort.StringsAreSorted(kinds) {
		t.Fatalf("AllowedActionKinds must be 18 sorted kinds, got %v", kinds)
	}
	for _, k := range kinds {
		leLabels := `{kind="` + k + `",le="0.001"}`
		if sampleUint(t, p, metricsPrefix+"action_duration_seconds_bucket", leLabels) != 0 {
			t.Fatal("initial histogram bucket should be 0")
		}
	}
	if sampleUint(t, p, metricsPrefix+"actions_total", `{kind="ping",result="ok"}`) != 0 {
		t.Fatal("ping/ok initial count must be 0")
	}
}

func assertExpectedSeriesCounts(t *testing.T, p *parsedProm) {
	t.Helper()
	wantSeries := map[string]int{
		metricsPrefix + "action_duration_seconds_bucket": 18 * 13,
		metricsPrefix + "action_duration_seconds_count":  18,
		metricsPrefix + "action_duration_seconds_sum":    18,
		metricsPrefix + "actions_total":                  36,
		metricsPrefix + "connections_total":              3,
		metricsPrefix + "snapshots_total":                4,
		metricsPrefix + "disconnects_total":              15,
		metricsPrefix + "inbound_rate_limited_total":     2,
		metricsPrefix + "resync_requests_total":          2,
		metricsPrefix + "attachments_total":              2,
	}
	for name, want := range wantSeries {
		if got := p.seriesCount[name]; got != want {
			t.Fatalf("%s series count = %d, want %d", name, got, want)
		}
	}
}

func assertUnlabelledSeriesOnly(t *testing.T, p *parsedProm) {
	t.Helper()
	allowed := map[string]bool{
		metricsPrefix + "bad_frames_total":               true,
		metricsPrefix + "slow_clients_dropped_total":     true,
		metricsPrefix + "projector_fallback_items_total": true,
		metricsPrefix + "active_connections":             true,
		metricsPrefix + "active_drivers":                 true,
		metricsPrefix + "pending_interactions":           true,
	}
	seen := map[string]bool{}
	for name, byLabel := range p.vals {
		if _, ok := byLabel[""]; !ok {
			continue
		}
		if !allowed[name] {
			t.Fatalf("unexpected unlabelled series %q", name)
		}
		seen[name] = true
	}
	if len(seen) != 6 {
		t.Fatalf("expected 6 unlabelled series, got %d", len(seen))
	}
}

func checkMetricsAllowlistsAndCloseReasons(t *testing.T) {
	m := newMetrics(nil)
	before := m.String()
	driveInvalidMetricLabels(m)
	if m.String() != before {
		t.Fatal("non-allowlisted label values must not change metrics output")
	}

	m.IncConnection("driver")
	m.IncConnection("driver")
	m.IncConnection("viewer")
	m.IncConnection("refused")
	m.IncAction("ping", "ok")
	m.IncAction("ping", "error")
	m.IncSnapshot("initial")
	m.IncSnapshot("queue_overflow")
	m.IncSnapshot("resync")
	m.IncSnapshot("session_rotated")
	m.IncInboundRateLimited("http")
	m.IncInboundRateLimited("ws")
	m.IncResync("accepted")
	m.IncResync("throttled")
	m.IncAttachment("ok")
	m.IncAttachment("rejected")
	m.IncBadFrame()
	m.IncBadFrame()
	m.IncSlowClient()
	m.IncProjectorFallback()
	m.addProjectorFallback(4)

	p := parsePromText(t, m.String())
	assertAllowlistCounterValues(t, p)
	assertNormalizeCloseReasonTable(t)
	assertCloseCodeForReasonTable(t)
}

func driveInvalidMetricLabels(m *Metrics) {
	m.IncAction("not.a.kind", "ok")
	m.IncAction("ping", "maybe")
	m.IncAction("", "")
	m.IncConnection("bogus")
	m.IncConnection("")
	m.IncSnapshot("weird")
	m.IncInboundRateLimited("tcp")
	m.IncResync("nope")
	m.IncAttachment("meh")
	m.ObserveAction("not.a.kind", true, time.Second)
	m.ObserveActionDuration("not.a.kind", time.Second)
	m.addProjectorFallback(0)
	m.addProjectorFallback(-5)
}

func assertAllowlistCounterValues(t *testing.T, p *parsedProm) {
	t.Helper()
	pfx := metricsPrefix
	gotConns := []uint64{
		sampleUint(t, p, pfx+"connections_total", `{outcome="driver"}`),
		sampleUint(t, p, pfx+"connections_total", `{outcome="viewer"}`),
		sampleUint(t, p, pfx+"connections_total", `{outcome="refused"}`),
	}
	if !reflect.DeepEqual(gotConns, []uint64{2, 1, 1}) {
		t.Fatalf("connections_total values = %v", gotConns)
	}
	gotActions := []uint64{
		sampleUint(t, p, pfx+"actions_total", `{kind="ping",result="ok"}`),
		sampleUint(t, p, pfx+"actions_total", `{kind="ping",result="error"}`),
	}
	if !reflect.DeepEqual(gotActions, []uint64{1, 1}) {
		t.Fatalf("actions_total ping values = %v", gotActions)
	}
	gotSnaps := []uint64{
		sampleUint(t, p, pfx+"snapshots_total", `{reason="initial"}`),
		sampleUint(t, p, pfx+"snapshots_total", `{reason="queue_overflow"}`),
		sampleUint(t, p, pfx+"snapshots_total", `{reason="resync"}`),
		sampleUint(t, p, pfx+"snapshots_total", `{reason="session_rotated"}`),
	}
	if !reflect.DeepEqual(gotSnaps, []uint64{1, 1, 1, 1}) {
		t.Fatalf("snapshots_total values = %v", gotSnaps)
	}
	gotMisc := []uint64{
		sampleUint(t, p, pfx+"inbound_rate_limited_total", `{transport="http"}`),
		sampleUint(t, p, pfx+"inbound_rate_limited_total", `{transport="ws"}`),
		sampleUint(t, p, pfx+"resync_requests_total", `{result="accepted"}`),
		sampleUint(t, p, pfx+"resync_requests_total", `{result="throttled"}`),
		sampleUint(t, p, pfx+"attachments_total", `{result="ok"}`),
		sampleUint(t, p, pfx+"attachments_total", `{result="rejected"}`),
		sampleUint(t, p, pfx+"bad_frames_total", ""),
		sampleUint(t, p, pfx+"slow_clients_dropped_total", ""),
		sampleUint(t, p, pfx+"projector_fallback_items_total", ""),
	}
	if !reflect.DeepEqual(gotMisc, []uint64{1, 1, 1, 1, 1, 1, 2, 1, 5}) {
		t.Fatalf("misc counter values = %v", gotMisc)
	}
}

func assertNormalizeCloseReasonTable(t *testing.T) {
	t.Helper()
	cases := map[string]string{
		"session ended":        "session_ended",
		"session_ended":        "session_ended",
		"viewer limit reached": "viewer_limit_reached",
		"viewer_limit_reached": "viewer_limit_reached",
		"transport_closed":     "transport_closed",
		"write_error":          "write_error",
		"read_timeout":         "read_timeout",
		"ping_timeout":         "ping_timeout",
		"slow_client":          "slow_client",
		"shutdown":             "shutdown",
		"server_close":         "server_close",
		"expected_hello":       "expected_hello",
		"unsupported_version":  "unsupported_version",
		"protocol_violation":   "protocol_violation",
		"binary_not_supported": "binary_not_supported",
		"payload_too_large":    "payload_too_large",
		"":                     "other",
		"totally unknown":      "other",
		"other":                "other",
	}
	m2 := newMetrics(nil)
	seenLabels := map[string]int{}
	for in, want := range cases {
		if got := normalizeCloseReason(in); got != want {
			t.Fatalf("normalizeCloseReason(%q) = %q, want %q", in, got, want)
		}
		m2.IncDisconnect(in)
		seenLabels[want]++
	}
	p := parsePromText(t, m2.String())
	var totalDisconn uint64
	for _, label := range disconnectCloseReasons {
		v := sampleUint(t, p, metricsPrefix+"disconnects_total", `{reason="`+label+`"}`)
		totalDisconn += v
		if uint64(seenLabels[label]) != v {
			t.Fatalf("disconnects_total{%s} = %d, want %d", label, v, seenLabels[label])
		}
	}
	if totalDisconn != uint64(len(cases)) {
		t.Fatalf("disconnects_total sum = %d, want %d", totalDisconn, len(cases))
	}
}

func assertCloseCodeForReasonTable(t *testing.T) {
	t.Helper()
	cases := map[string]int{
		"session ended":        1000,
		"session_ended":        1000,
		"payload_too_large":    1009,
		"protocol_violation":   1008,
		"unsupported_version":  1008,
		"binary_not_supported": 1003,
		"expected_hello":       1002,
		"timeout":              1001,
		"transport_closed":     1001,
		"slow_client":          1001,
		"":                     1001,
	}
	for reason, want := range cases {
		if got := closeCodeForReason(reason); got != want {
			t.Fatalf("closeCodeForReason(%q) = %d, want %d", reason, got, want)
		}
	}
}

func checkMetricsHistogramMathAndDeterminism(t *testing.T) {
	durs := []time.Duration{
		-5 * time.Millisecond,   // clamped to 0 -> le=0.001, sum += 0
		0,                       // le=0.001, sum += 0
		time.Millisecond,        // exact 0.001 boundary -> le=0.001 inclusive, sum += 0.001
		1500 * time.Microsecond, // 0.0015 -> le=0.005, sum += 0.0015
		2500 * time.Millisecond, // 2.5 exact -> le=2.5
		10 * time.Second,        // exact top finite bound 10 -> le=10
		12 * time.Second,        // >10 -> only +Inf and _count
	}
	m := newMetrics(nil)
	var wantSumSec float64
	for _, d := range durs {
		m.ObserveActionDuration("ping", d)
		if d > 0 {
			wantSumSec += d.Seconds()
		}
	}
	p := parsePromText(t, m.String())
	bounds := []string{"0.001", "0.005", "0.01", "0.025", "0.05", "0.1", "0.25", "0.5", "1", "2.5", "5", "10", "+Inf"}
	wantNonCum := [13]uint64{3, 1, 0, 0, 0, 0, 0, 0, 0, 1, 0, 1, 1}
	var cum uint64
	for i, le := range bounds {
		cum += wantNonCum[i]
		labels := `{kind="ping",le="` + le + `"}`
		if got := sampleUint(t, p, metricsPrefix+"action_duration_seconds_bucket", labels); got != cum {
			t.Fatalf("cumulative bucket le=%s = %d, want %d", le, got, cum)
		}
	}
	count := sampleUint(t, p, metricsPrefix+"action_duration_seconds_count", `{kind="ping"}`)
	infBucket := sampleUint(t, p, metricsPrefix+"action_duration_seconds_bucket", `{kind="ping",le="+Inf"}`)
	if count != uint64(len(durs)) || infBucket != count {
		t.Fatalf("_count=%d +Inf=%d want %d", count, infBucket, len(durs))
	}
	sumSec := sampleFloat(t, p, metricsPrefix+"action_duration_seconds_sum", `{kind="ping"}`)
	if diff := sumSec - wantSumSec; diff < -1e-12 || diff > 1e-12 {
		t.Fatalf("_sum = %v, want %v", sumSec, wantSumSec)
	}
	if sampleUint(t, p, metricsPrefix+"action_duration_seconds_count", `{kind="mode.set"}`) != 0 {
		t.Fatal("unobserved kind _count must be 0")
	}
	assertInsertionOrderDeterminism(t, durs)
}

func assertInsertionOrderDeterminism(t *testing.T, durs []time.Duration) {
	t.Helper()
	mA := newMetrics(nil)
	mB := newMetrics(nil)
	mA.IncAction("ping", "ok")
	mB.IncAction("ping", "ok")
	for i := 0; i < len(durs); i++ {
		mA.ObserveAction("prompt.submit", i%2 == 0, durs[i])
	}
	for i := len(durs) - 1; i >= 0; i-- {
		mB.ObserveAction("prompt.submit", i%2 == 0, durs[i])
	}
	if mA.String() != mB.String() {
		t.Fatal("metrics output must be insertion-order independent and deterministic")
	}
}

func checkMetricsServeHTTP(t *testing.T) {
	m := newMetrics(MetricsGauges{
		LiveConns: func() int64 { return 11 },
	})
	m.IncAction("ping", "ok")
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/chat/metrics", nil)
	m.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("ServeHTTP status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "text/plain; version=0.0.4; charset=utf-8" {
		t.Fatalf("Content-Type = %q", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}
	if rec.Body.String() != m.String() {
		t.Fatal("ServeHTTP body must equal String()")
	}
}

type stubMetricsSource struct {
	conns   int64
	drivers int64
	pending int
}

func (s *stubMetricsSource) MetricLiveConns() int64         { return s.conns }
func (s *stubMetricsSource) MetricLiveDrivers() int64       { return s.drivers }
func (s *stubMetricsSource) MetricPendingInteractions() int { return s.pending }

func assertGauges(t *testing.T, m *Metrics, wantConns, wantDrivers, wantPending uint64) {
	t.Helper()
	p := parsePromText(t, m.String())
	got := []uint64{
		sampleUint(t, p, metricsPrefix+"active_connections", ""),
		sampleUint(t, p, metricsPrefix+"active_drivers", ""),
		sampleUint(t, p, metricsPrefix+"pending_interactions", ""),
	}
	if !reflect.DeepEqual(got, []uint64{wantConns, wantDrivers, wantPending}) {
		t.Fatalf("gauges = %v, want [%d %d %d]", got, wantConns, wantDrivers, wantPending)
	}
}

func checkMetricsSourcesAndNilReceiver(t *testing.T) {
	assertGauges(t, newMetrics(&stubMetricsSource{conns: 7, drivers: 3, pending: 2}), 7, 3, 2)
	g := MetricsGauges{
		LiveConns:           func() int64 { return 9 },
		LiveDrivers:         func() int64 { return 4 },
		PendingInteractions: func() int { return 5 },
	}
	assertGauges(t, newMetrics(g), 9, 4, 5)
	assertGauges(t, newMetrics(&g), 9, 4, 5)
	assertGauges(t, newMetrics((*MetricsGauges)(nil)), 0, 0, 0)
	assertGauges(t, newMetrics(MetricsGauges{}), 0, 0, 0)
	assertGauges(t, newMetrics("unsupported-source-type"), 0, 0, 0)

	var nm *Metrics
	nm.IncConnection("driver")
	nm.IncAction("ping", "ok")
	nm.ObserveAction("ping", true, time.Second)
	nm.ObserveActionDuration("ping", time.Second)
	nm.IncSnapshot("initial")
	nm.IncDisconnect("shutdown")
	nm.IncInboundRateLimited("ws")
	nm.IncResync("accepted")
	nm.IncAttachment("ok")
	nm.IncBadFrame()
	nm.IncSlowClient()
	nm.IncProjectorFallback()
	nm.addProjectorFallback(2)
	if nm.String() != "" {
		t.Fatal("nil Metrics String() must be empty")
	}
	var sb strings.Builder
	nm.WritePrometheus(&sb)
	if sb.Len() != 0 {
		t.Fatal("nil Metrics WritePrometheus must write nothing")
	}
	rec := httptest.NewRecorder()
	nm.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatal("nil Metrics ServeHTTP must still respond 200 with empty body")
	}
}

func checkMetricsLockFreeStructLayout(t *testing.T) {
	assertNoMutexFields(t, reflect.TypeOf(Metrics{}), map[reflect.Type]bool{})
}

func assertNoMutexFields(t *testing.T, tp reflect.Type, seen map[reflect.Type]bool) {
	t.Helper()
	if seen[tp] {
		return
	}
	seen[tp] = true
	for i := 0; i < tp.NumField(); i++ {
		ft := tp.Field(i).Type
		if ft.Kind() != reflect.Struct || ft.PkgPath() == "sync/atomic" {
			continue
		}
		if ft.PkgPath() == "sync" && (ft.Name() == "Mutex" || ft.Name() == "RWMutex") {
			t.Fatalf("Metrics struct contains lock field %q (must be lock-free atomics)", tp.Field(i).Name)
		}
		if ft.NumField() > 0 {
			assertNoMutexFields(t, ft, seen)
		}
	}
}

func raceWriterDurations() []time.Duration {
	return []time.Duration{time.Microsecond, time.Millisecond, 5 * time.Millisecond, 100 * time.Millisecond, 20 * time.Second}
}

func TestMetricsLockFreeRaceScrape(t *testing.T) {
	m := newMetrics(&stubMetricsSource{conns: 3, drivers: 2, pending: 1})
	const writers = 8
	const iters = 400

	writersDone := make(chan struct{})
	var scrapeWG sync.WaitGroup
	for s := 0; s < 4; s++ {
		scrapeWG.Add(1)
		go func() {
			defer scrapeWG.Done()
			for {
				assertConcurrentScrapeConsistent(t, m)
				runtime.Gosched()
				select {
				case <-writersDone:
					return
				default:
				}
			}
		}()
	}

	kinds := AllowedActionKinds()
	durs := raceWriterDurations()
	var writeWG sync.WaitGroup
	for w := 0; w < writers; w++ {
		writeWG.Add(1)
		go func(wid int) {
			defer writeWG.Done()
			runMetricsRaceWriter(m, kinds, durs, wid, iters)
		}(w)
	}
	writeWG.Wait()
	close(writersDone)
	scrapeWG.Wait()

	assertFinalMetricsTotals(t, m, kinds, durs, writers, iters)
}

func runMetricsRaceWriter(m *Metrics, kinds []string, durs []time.Duration, wid, iters int) {
	for i := 0; i < iters; i++ {
		kind := kinds[(wid+i)%len(kinds)]
		d := durs[i%len(durs)]
		m.IncConnection("driver")
		m.IncConnection("bogus-dropped")
		m.ObserveAction(kind, i%2 == 0, d)
		m.IncSnapshot("initial")
		m.IncDisconnect("slow_client")
		m.IncDisconnect("custom-unlisted-normalizes-other")
		m.IncInboundRateLimited("ws")
		m.IncResync("accepted")
		m.IncAttachment("ok")
		m.IncBadFrame()
		m.IncSlowClient()
		m.IncProjectorFallback()
	}
}

func assertConcurrentScrapeConsistent(t *testing.T, m *Metrics) {
	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, nil)
	p := parsePromTextNoFail(rec.Body.String())
	if p == nil {
		t.Errorf("concurrent scrape produced malformed line")
		return
	}
	if !reflect.DeepEqual(p.famOrder, expectedMetricFamilyNames()) {
		t.Errorf("concurrent scrape family order wrong")
		return
	}
	checkConcurrentHistograms(t, p)
}

func parsePromTextNoFail(text string) *parsedProm {
	p := newParsedProm()
	for _, line := range strings.Split(text, "\n") {
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "# ") {
			parsePromHeader(p, line)
			continue
		}
		idx := strings.LastIndexByte(line, ' ')
		if idx < 0 {
			return nil
		}
		name, labels := splitMetricKey(line[:idx])
		if p.vals[name] == nil {
			p.vals[name] = make(map[string]string)
		}
		p.vals[name][labels] = line[idx+1:]
	}
	return p
}

func lookupPromUint(p *parsedProm, name, labels string) (uint64, bool) {
	v, ok := lookupPromString(p, name, labels)
	if !ok {
		return 0, false
	}
	u, err := strconv.ParseUint(v, 10, 64)
	return u, err == nil
}

func checkConcurrentHistograms(t *testing.T, p *parsedProm) {
	t.Helper()
	for _, k := range AllowedActionKinds() {
		infV, ok1 := lookupPromUint(p, metricsPrefix+"action_duration_seconds_bucket", `{kind="`+k+`",le="+Inf"}`)
		cntV, ok2 := lookupPromUint(p, metricsPrefix+"action_duration_seconds_count", `{kind="`+k+`"}`)
		if !ok1 || !ok2 {
			t.Errorf("missing histogram series for kind %s", k)
			return
		}
		if infV != cntV {
			t.Errorf("kind %s +Inf(%d) != _count(%d) on concurrent scrape", k, infV, cntV)
		}
		var prev uint64
		for _, le := range actionDurationLE {
			v, ok := lookupPromUint(p, metricsPrefix+"action_duration_seconds_bucket", `{kind="`+k+`",le="`+le+`"}`)
			if !ok || v < prev {
				t.Errorf("kind %s bucket le=%s non-monotonic or missing (%d < %d, ok=%v)", k, le, v, prev, ok)
				return
			}
			prev = v
		}
	}
}

func assertFinalLabelledTotals(t *testing.T, p *parsedProm, total uint64) {
	t.Helper()
	got := []uint64{
		sampleUint(t, p, metricsPrefix+"connections_total", `{outcome="driver"}`),
		sampleUint(t, p, metricsPrefix+"bad_frames_total", ""),
		sampleUint(t, p, metricsPrefix+"slow_clients_dropped_total", ""),
		sampleUint(t, p, metricsPrefix+"projector_fallback_items_total", ""),
		sampleUint(t, p, metricsPrefix+"disconnects_total", `{reason="slow_client"}`),
		sampleUint(t, p, metricsPrefix+"disconnects_total", `{reason="other"}`),
		sampleUint(t, p, metricsPrefix+"inbound_rate_limited_total", `{transport="ws"}`),
		sampleUint(t, p, metricsPrefix+"resync_requests_total", `{result="accepted"}`),
		sampleUint(t, p, metricsPrefix+"attachments_total", `{result="ok"}`),
		sampleUint(t, p, metricsPrefix+"snapshots_total", `{reason="initial"}`),
	}
	want := make([]uint64, len(got))
	for i := range want {
		want[i] = total
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("final aggregate counters = %v, want %v", got, want)
	}
}

type expectedKindStats struct {
	ok    map[string]uint64
	err   map[string]uint64
	raw   map[string][13]uint64
	micro map[string]int64
}

func bumpExpectedKindStats(st *expectedKindStats, k string, d time.Duration, okFlag bool) {
	if okFlag {
		st.ok[k]++
	} else {
		st.err[k]++
	}
	b := sort.SearchFloat64s(actionDurationBounds, d.Seconds())
	raw := st.raw[k]
	raw[b]++
	st.raw[k] = raw
	st.micro[k] += d.Microseconds()
}

func buildExpectedKindStats(kinds []string, durs []time.Duration, writers, iters int) *expectedKindStats {
	st := &expectedKindStats{
		ok:    make(map[string]uint64),
		err:   make(map[string]uint64),
		raw:   make(map[string][13]uint64),
		micro: make(map[string]int64),
	}
	for w := 0; w < writers; w++ {
		for i := 0; i < iters; i++ {
			bumpExpectedKindStats(st, kinds[(w+i)%len(kinds)], durs[i%len(durs)], i%2 == 0)
		}
	}
	return st
}

func assertFinalMetricsTotals(t *testing.T, m *Metrics, kinds []string, durs []time.Duration, writers, iters int) {
	t.Helper()
	p := parsePromText(t, m.String())
	total := uint64(writers * iters)
	assertFinalLabelledTotals(t, p, total)
	st := buildExpectedKindStats(kinds, durs, writers, iters)
	for _, k := range kinds {
		assertKindActionsAndHistogram(t, p, k, st)
	}
}

func assertKindActionsAndHistogram(t *testing.T, p *parsedProm, k string, st *expectedKindStats) {
	t.Helper()
	okV := sampleUint(t, p, metricsPrefix+"actions_total", `{kind="`+k+`",result="ok"}`)
	errV := sampleUint(t, p, metricsPrefix+"actions_total", `{kind="`+k+`",result="error"}`)
	if okV != st.ok[k] || errV != st.err[k] {
		t.Fatalf("kind %s actions_total ok/error = %d/%d, want %d/%d", k, okV, errV, st.ok[k], st.err[k])
	}
	assertKindHistogramExact(t, p, k, st.raw[k], st.micro[k], st.ok[k]+st.err[k])
}

func assertKindHistogramExact(t *testing.T, p *parsedProm, k string, raw [13]uint64, micro int64, total uint64) {
	t.Helper()
	var cum uint64
	for b, le := range actionDurationLE[:12] {
		cum += raw[b]
		got := sampleUint(t, p, metricsPrefix+"action_duration_seconds_bucket", `{kind="`+k+`",le="`+le+`"}`)
		if got != cum {
			t.Fatalf("kind %s bucket le=%s = %d, want %d", k, le, got, cum)
		}
	}
	cnt := sampleUint(t, p, metricsPrefix+"action_duration_seconds_count", `{kind="`+k+`"}`)
	infV := sampleUint(t, p, metricsPrefix+"action_duration_seconds_bucket", `{kind="`+k+`",le="+Inf"}`)
	if cnt != total || infV != total || cum+raw[12] != total {
		t.Fatalf("kind %s _count=%d +Inf=%d cum12+overflow=%d want %d", k, cnt, infV, cum+raw[12], total)
	}
	wantSum := float64(micro) / 1e6
	gotSum := sampleFloat(t, p, metricsPrefix+"action_duration_seconds_sum", `{kind="`+k+`"}`)
	if diff := gotSum - wantSum; diff < -1e-12 || diff > 1e-12 {
		t.Fatalf("kind %s _sum=%v want %v", k, gotSum, wantSum)
	}
}
