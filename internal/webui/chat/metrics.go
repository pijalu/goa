package chat

import (
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const metricsPrefix = "goa_webui_chat_"

var (
	actionDurationBounds = []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}
	actionDurationLE     = []string{"0.001", "0.005", "0.01", "0.025", "0.05", "0.1", "0.25", "0.5", "1", "2.5", "5", "10", "+Inf"}

	disconnectCloseReasons = []string{
		"session_ended",
		"viewer_limit_reached",
		"transport_closed",
		"write_error",
		"read_timeout",
		"ping_timeout",
		"slow_client",
		"shutdown",
		"server_close",
		"expected_hello",
		"unsupported_version",
		"protocol_violation",
		"binary_not_supported",
		"payload_too_large",
		"other",
	}
)

// MetricsSource supplies scrape-time gauges from the live Server.
type MetricsSource interface {
	MetricLiveConns() int64
	MetricLiveDrivers() int64
	MetricPendingInteractions() int
}

// MetricsGauges adapts plain functions into a MetricsSource (handy in tests and
// when wiring pieces independently before *Server exists).
type MetricsGauges struct {
	LiveConns           func() int64
	LiveDrivers         func() int64
	PendingInteractions func() int
}

func (g MetricsGauges) MetricLiveConns() int64 {
	if g.LiveConns == nil {
		return 0
	}
	return g.LiveConns()
}

func (g MetricsGauges) MetricLiveDrivers() int64 {
	if g.LiveDrivers == nil {
		return 0
	}
	return g.LiveDrivers()
}

func (g MetricsGauges) MetricPendingInteractions() int {
	if g.PendingInteractions == nil {
		return 0
	}
	return g.PendingInteractions()
}

// Metrics implements lock-free Prometheus text 0.0.4 metrics for the 14 chat
// families using preallocated atomic counters and immutable lookup tables.
// No mutex is ever acquired on observe or scrape paths.
type Metrics struct {
	connections [3]atomic.Uint64  // outcome sorted: driver, refused, viewer
	actions     [36]atomic.Uint64 // kind sorted * 2 + result (error=0, ok=1)
	snapshots   [4]atomic.Uint64  // reason sorted: initial, queue_overflow, resync, session_rotated
	disconnects [15]atomic.Uint64 // 15 sorted labels
	inboundRate [2]atomic.Uint64  // transport sorted: http, ws
	resyncReq   [2]atomic.Uint64  // result sorted: accepted, throttled
	attachments [2]atomic.Uint64  // result sorted: ok, rejected

	badFrames         atomic.Uint64
	slowClients       atomic.Uint64
	projectorFallback atomic.Uint64

	histBuckets  [18][13]atomic.Uint64 // non-cumulative internal buckets (12 bounds + +Inf overflow)
	histSumMicro [18]atomic.Int64

	kinds           []string // 18 sorted action kinds
	kindIdx         map[string]int
	connOutcomes    []string // sorted
	snapshotReasons []string // sorted
	disconnReasons  []string // 15 sorted
	transports      []string // sorted
	resyncResults   []string // sorted
	attachResults   []string // sorted

	source MetricsSource
}

func sortedStrings(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

func indexOfStringMap(values []string) map[string]int {
	m := make(map[string]int, len(values))
	for i, v := range values {
		m[v] = i
	}
	return m
}

func (m *Metrics) buildKindTable(kinds []string) {
	m.kinds = sortedStrings(kinds)
	m.kindIdx = indexOfStringMap(m.kinds)
}

// newMetrics accepts a MetricsSource (*Server implements it), MetricsGauges (or
// *MetricsGauges), or nil. Lookup tables are built once and never mutated.
func newMetrics(src any) *Metrics {
	m := &Metrics{
		connOutcomes:    []string{"driver", "refused", "viewer"},
		snapshotReasons: sortedStrings([]string{"initial", "queue_overflow", "resync", "session_rotated"}),
		disconnReasons:  sortedStrings(disconnectCloseReasons),
		transports:      []string{"http", "ws"},
		resyncResults:   []string{"accepted", "throttled"},
		attachResults:   []string{"ok", "rejected"},
	}
	m.buildKindTable(AllowedActionKinds())
	switch s := src.(type) {
	case *MetricsGauges:
		if s != nil {
			m.source = *s
		}
	case MetricsGauges:
		m.source = s
	case MetricsSource:
		m.source = s
	}
	return m
}

func (m *Metrics) IncConnection(outcome string) {
	if m == nil {
		return
	}
	switch outcome {
	case "driver":
		m.connections[0].Add(1)
	case "refused":
		m.connections[1].Add(1)
	case "viewer":
		m.connections[2].Add(1)
	}
}

// IncAction increments actions_total{kind,result} for allowlisted labels only.
func (m *Metrics) IncAction(kind, result string) {
	if m == nil {
		return
	}
	ki, ok := m.kindIdx[kind]
	if !ok || (result != "ok" && result != "error") {
		return
	}
	ri := 1 // ok
	if result == "error" {
		ri = 0
	}
	m.actions[ki*2+ri].Add(1)
}

// ObserveAction records actions_total and action_duration_seconds once.
func (m *Metrics) ObserveAction(kind string, ok bool, d time.Duration) {
	if m == nil {
		return
	}
	res := "ok"
	if !ok {
		res = "error"
	}
	m.IncAction(kind, res)
	m.ObserveActionDuration(kind, d)
}

// ObserveActionDuration observes d into the kind histogram (monotonic caller time).
func (m *Metrics) ObserveActionDuration(kind string, d time.Duration) {
	if m == nil {
		return
	}
	ki, ok := m.kindIdx[kind]
	if !ok {
		return
	}
	if d < 0 {
		d = 0
	}
	sec := d.Seconds()
	b := sort.SearchFloat64s(actionDurationBounds, sec)
	m.histBuckets[ki][b].Add(1)
	m.histSumMicro[ki].Add(d.Microseconds())
}

func (m *Metrics) IncSnapshot(reason string) {
	if m == nil {
		return
	}
	switch reason {
	case "initial":
		m.snapshots[0].Add(1)
	case "queue_overflow":
		m.snapshots[1].Add(1)
	case "resync":
		m.snapshots[2].Add(1)
	case "session_rotated":
		m.snapshots[3].Add(1)
	}
}

func (m *Metrics) IncDisconnect(reason string) {
	if m == nil {
		return
	}
	norm := normalizeCloseReason(reason)
	for i, label := range m.disconnReasons {
		if label == norm {
			m.disconnects[i].Add(1)
			return
		}
	}
}

func (m *Metrics) IncInboundRateLimited(transport string) {
	if m == nil {
		return
	}
	switch transport {
	case "http":
		m.inboundRate[0].Add(1)
	case "ws":
		m.inboundRate[1].Add(1)
	}
}

func (m *Metrics) IncResync(result string) {
	if m == nil {
		return
	}
	switch result {
	case "accepted":
		m.resyncReq[0].Add(1)
	case "throttled":
		m.resyncReq[1].Add(1)
	}
}

func (m *Metrics) IncAttachment(result string) {
	if m == nil {
		return
	}
	switch result {
	case "ok":
		m.attachments[0].Add(1)
	case "rejected":
		m.attachments[1].Add(1)
	}
}

func (m *Metrics) IncBadFrame() {
	if m != nil {
		m.badFrames.Add(1)
	}
}

func (m *Metrics) IncSlowClient() {
	if m != nil {
		m.slowClients.Add(1)
	}
}

func (m *Metrics) IncProjectorFallback() { m.addProjectorFallback(1) }

func (m *Metrics) addProjectorFallback(n int) {
	if m != nil && n > 0 {
		m.projectorFallback.Add(uint64(n))
	}
}

// normalizeCloseReason maps arbitrary close reasons to the closed 15 labels.
func normalizeCloseReason(reason string) string {
	switch reason {
	case "session ended", "session_ended":
		return "session_ended"
	case "viewer limit reached", "viewer_limit_reached":
		return "viewer_limit_reached"
	}
	switch reason {
	case "transport_closed", "write_error", "read_timeout", "ping_timeout",
		"slow_client", "shutdown", "server_close", "expected_hello",
		"unsupported_version", "protocol_violation", "binary_not_supported",
		"payload_too_large":
		return reason
	}
	return "other"
}

// closeCodeForReason maps detach reasons to default WS close codes (§9.10).
func closeCodeForReason(reason string) int {
	switch reason {
	case "session ended", "session_ended":
		return 1000
	case "payload_too_large":
		return 1009
	case "protocol_violation", "unsupported_version":
		return 1008
	case "binary_not_supported":
		return 1003
	case "expected_hello":
		return 1002
	default:
		return 1001
	}
}

// ServeHTTP serves Prometheus text 0.0.4 with required content/cache headers.
func (m *Metrics) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	m.WritePrometheus(w)
}

// String renders the current Prometheus exposition text.
func (m *Metrics) String() string {
	var sb strings.Builder
	m.WritePrometheus(&sb)
	return sb.String()
}

type metricFamilyOut struct {
	name string
	help string
	typ  string
	body func(*Metrics, *strings.Builder)
}

// WritePrometheus writes the 14 families sorted alphabetically, deterministic.
func (m *Metrics) WritePrometheus(w io.Writer) {
	if m == nil {
		return
	}
	fams := m.families()
	var sb strings.Builder
	for _, f := range fams {
		sb.Reset()
		full := metricsPrefix + f.name
		sb.WriteString("# HELP ")
		sb.WriteString(full)
		sb.WriteByte(' ')
		sb.WriteString(f.help)
		sb.WriteByte('\n')
		sb.WriteString("# TYPE ")
		sb.WriteString(full)
		sb.WriteByte(' ')
		sb.WriteString(f.typ)
		sb.WriteByte('\n')
		f.body(m, &sb)
		_, _ = io.WriteString(w, sb.String())
	}
}

func counterLine(sb *strings.Builder, name, labels string, val uint64) {
	sb.WriteString(name)
	sb.WriteString(labels)
	sb.WriteByte(' ')
	sb.WriteString(strconv.FormatUint(val, 10))
	sb.WriteByte('\n')
}

func gaugeLine(sb *strings.Builder, name string, val int64) {
	sb.WriteString(name)
	sb.WriteByte(' ')
	sb.WriteString(strconv.FormatInt(val, 10))
	sb.WriteByte('\n')
}

func (m *Metrics) families() []metricFamilyOut {
	// Build and sort by name once per scrape (14 tiny structs; zero locks).
	fams := []metricFamilyOut{
		{"action_duration_seconds", "Duration of Processor.Execute calls in seconds.", "histogram", writeHistogramFamily},
		{"actions_total", "Total number of processed chat actions.", "counter", writeActionsTotal},
		{"active_connections", "Current number of registered live chat connections.", "gauge", writeGaugeConns},
		{"active_drivers", "Current number of live chat driver connections.", "gauge", writeGaugeDrivers},
		{"attachments_total", "Total attachment upload payload outcomes.", "counter", writeAttachmentsTotal},
		{"bad_frames_total", "Total malformed or invalid chat frames.", "counter", func(m *Metrics, sb *strings.Builder) {
			counterLine(sb, metricsPrefix+"bad_frames_total", "", m.badFrames.Load())
		}},
		{"connections_total", "Total chat connection outcomes by initial mode.", "counter", writeConnectionsTotal},
		{"disconnects_total", "Total chat disconnects by normalized reason.", "counter", writeDisconnectsTotal},
		{"inbound_rate_limited_total", "Total inbound rate-limited requests by transport.", "counter", writeInboundRateTotal},
		{"pending_interactions", "Current number of pending broker interactions.", "gauge", writeGaugePending},
		{"projector_fallback_items_total", "Total projector fallback items projected.", "counter", func(m *Metrics, sb *strings.Builder) {
			counterLine(sb, metricsPrefix+"projector_fallback_items_total", "", m.projectorFallback.Load())
		}},
		{"resync_requests_total", "Total resync requests by outcome.", "counter", writeResyncTotal},
		{"slow_clients_dropped_total", "Total slow chat clients detached.", "counter", func(m *Metrics, sb *strings.Builder) {
			counterLine(sb, metricsPrefix+"slow_clients_dropped_total", "", m.slowClients.Load())
		}},
		{"snapshots_total", "Total snapshot envelopes built by reason.", "counter", writeSnapshotsTotal},
	}
	sort.Slice(fams, func(i, j int) bool { return fams[i].name < fams[j].name })
	return fams
}

func writeActionsTotal(m *Metrics, sb *strings.Builder) {
	name := metricsPrefix + "actions_total"
	idx := 0
	for _, kind := range m.kinds {
		for _, res := range []string{"error", "ok"} {
			counterLine(sb, name, `{kind="`+kind+`",result="`+res+`"}`, m.actions[idx].Load())
			idx++
		}
	}
}

func writeConnectionsTotal(m *Metrics, sb *strings.Builder) {
	name := metricsPrefix + "connections_total"
	for i, outcome := range m.connOutcomes {
		counterLine(sb, name, `{outcome="`+outcome+`"}`, m.connections[i].Load())
	}
}

func writeDisconnectsTotal(m *Metrics, sb *strings.Builder) {
	name := metricsPrefix + "disconnects_total"
	for i, reason := range m.disconnReasons {
		counterLine(sb, name, `{reason="`+reason+`"}`, m.disconnects[i].Load())
	}
}

func writeInboundRateTotal(m *Metrics, sb *strings.Builder) {
	name := metricsPrefix + "inbound_rate_limited_total"
	for i, tr := range m.transports {
		counterLine(sb, name, `{transport="`+tr+`"}`, m.inboundRate[i].Load())
	}
}

func writeResyncTotal(m *Metrics, sb *strings.Builder) {
	name := metricsPrefix + "resync_requests_total"
	for i, r := range m.resyncResults {
		counterLine(sb, name, `{result="`+r+`"}`, m.resyncReq[i].Load())
	}
}

func writeAttachmentsTotal(m *Metrics, sb *strings.Builder) {
	name := metricsPrefix + "attachments_total"
	for i, r := range m.attachResults {
		counterLine(sb, name, `{result="`+r+`"}`, m.attachments[i].Load())
	}
}

func writeSnapshotsTotal(m *Metrics, sb *strings.Builder) {
	name := metricsPrefix + "snapshots_total"
	for i, r := range m.snapshotReasons {
		counterLine(sb, name, `{reason="`+r+`"}`, m.snapshots[i].Load())
	}
}

func writeHistogramFamily(m *Metrics, sb *strings.Builder) {
	base := metricsPrefix + "action_duration_seconds"
	for ki, kind := range m.kinds {
		// Load non-cumulative buckets once so cumulative series + +Inf agree.
		var raw [13]uint64
		var total uint64
		for b := 0; b < 13; b++ {
			raw[b] = m.histBuckets[ki][b].Load()
			total += raw[b]
		}
		var cum uint64
		for b := 0; b < 12; b++ {
			cum += raw[b]
			counterLine(sb, base+"_bucket", fmt.Sprintf(`{kind="%s",le="%s"}`, kind, actionDurationLE[b]), cum)
		}
		counterLine(sb, base+"_bucket", fmt.Sprintf(`{kind="%s",le="+Inf"}`, kind), total)
		counterLine(sb, base+"_count", fmt.Sprintf(`{kind="%s"}`, kind), total)
		sumSec := float64(m.histSumMicro[ki].Load()) / 1e6
		sb.WriteString(base + "_sum" + fmt.Sprintf(`{kind="%s"} `, kind) + strconv.FormatFloat(sumSec, 'f', -1, 64) + "\n")
	}
}

func writeGaugeConns(m *Metrics, sb *strings.Builder) {
	var v int64
	if m.source != nil {
		v = m.source.MetricLiveConns()
	}
	gaugeLine(sb, metricsPrefix+"active_connections", v)
}

func writeGaugeDrivers(m *Metrics, sb *strings.Builder) {
	var v int64
	if m.source != nil {
		v = m.source.MetricLiveDrivers()
	}
	gaugeLine(sb, metricsPrefix+"active_drivers", v)
}

func writeGaugePending(m *Metrics, sb *strings.Builder) {
	var v int64
	if m.source != nil {
		v = int64(m.source.MetricPendingInteractions())
	}
	gaugeLine(sb, metricsPrefix+"pending_interactions", v)
}
