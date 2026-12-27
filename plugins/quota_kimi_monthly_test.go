// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package plugins

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/ansi"
)

// kimiWindow mirrors one entry of fetchers/kimi.js out.limits.
type kimiWindow struct {
	Label    string   `json:"label"`
	Used     float64  `json:"used"`
	Limit    float64  `json:"limit"`
	ResetsAt *string  `json:"resetsAt"`
	PeriodMs *float64 `json:"periodMs"`
}

// runKimiFetchLimits invokes fetchers/kimi.js directly against a mocked HTTP
// body for urlMatch and returns the parsed limits plus the raw JSON result.
func runKimiFetchLimits(t *testing.T, urlMatch, body, ctxJSON string) ([]kimiWindow, string) {
	t.Helper()
	env := newQuotaTestEnv(t)
	env.respond(urlMatch, 200, body)
	restore := setHTTPDo(env.mockDo())
	defer restore()

	bridge := NewJSBridge(PluginDef{ID: "q", Permissions: []string{"network"}}, env.context())
	bridge.installRequire(quotaPluginDir)
	unlock := bridge.enterFrame()
	defer unlock()
	bridge.vm.Set("__require", bridge.vm.Get("require"))
	v, err := bridge.vm.RunString(`
		(function() {
			var fetcher = globalThis.__require("fetchers/kimi.js");
			var out = fetcher.fetch(` + ctxJSON + `);
			return JSON.stringify(out);
		})()
	`)
	if err != nil {
		t.Fatal(err)
	}
	raw := v.String()
	var res struct {
		Limits []kimiWindow `json:"limits"`
	}
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("decode fetcher result %q: %v", raw, err)
	}
	return res.Limits, raw
}

// kimiLiveLikePayload builds the response shape observed live from
// GET https://api.kimi.com/coding/v1/usages (2026-12-27): legacy `usage` +
// `limits[]` alongside the `usages` ratio map (`limit_5h`, `limit_month_total`,
// `limit_month_code`) whose entries carry `used_ratio` and snake_case
// `reset_time`, and with no `user.membership` block. Timestamps are relative to
// now so window countdown/projection assertions never go stale.
func kimiLiveLikePayload(sessionRatio, monthTotalRatio, monthCodeRatio float64) string {
	now := time.Now().UTC()
	fiveReset := now.Add(4 * time.Hour).Format("2006-01-02T15:04:05Z")
	weekReset := now.Add(5 * 24 * time.Hour).Format("2006-01-02T15:04:05Z")
	monthReset := now.Add(22 * 24 * time.Hour).Format("2006-01-02T00:00:00Z")
	return fmt.Sprintf(`{
		"usage": {"limit": "100", "used": "10", "remaining": "90", "resetTime": %q},
		"limits": [
			{"window": {"duration": 300, "timeUnit": "TIME_UNIT_MINUTE"},
			 "detail": {"limit": "100", "used": "4", "remaining": "96", "resetTime": %q}}
		],
		"usages": {
			"limit_5h": {"used_ratio": %g, "reset_time": %q},
			"limit_month_total": {"used_ratio": %g, "reset_time": %q},
			"limit_month_code": {"used_ratio": %g, "reset_time": %q}
		}
	}`, weekReset, fiveReset, sessionRatio, fiveReset, monthTotalRatio, monthReset, monthCodeRatio, monthReset)
}

func findKimiWindow(t *testing.T, limits []kimiWindow, label string) kimiWindow {
	t.Helper()
	var found *kimiWindow
	count := 0
	for i := range limits {
		if limits[i].Label == label {
			w := limits[i]
			found = &w
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected exactly one %q window, found %d in %+v", label, count, limits)
	}
	return *found
}

func TestFetcherKimi_ParsesUsagesMonthlyRatioWindows(t *testing.T) {
	limits, raw := runKimiFetchLimits(t, "api.kimi.com", kimiLiveLikePayload(0.04, 0.209, 0.55),
		`{ config: { apiKey: "sk-kimi-x", endpoint: "https://api.kimi.com/coding/v1" }, session: {} }`)

	if len(limits) != 3 {
		t.Fatalf("expected 3 distinct windows (5h, weekly, highest monthly), got %d: %s", len(limits), raw)
	}

	sess := findKimiWindow(t, limits, "Session (5h)")
	if sess.Used != 4 || sess.Limit != 100 {
		t.Fatalf("session window = %v/%v, want 4/100 from limits[] (not a duplicate ratio row)", sess.Used, sess.Limit)
	}
	mCode := findKimiWindow(t, limits, "Monthly code")
	if mCode.Limit != 100 || fmt.Sprintf("%.2f", mCode.Used) != "55.00" {
		t.Fatalf("monthly code = %v/%v, want 55/100", mCode.Used, mCode.Limit)
	}
	if mCode.ResetsAt == nil || *mCode.ResetsAt == "" {
		t.Fatalf("monthly code missing reset_time from usages entry: %+v", mCode)
	}
	if mCode.PeriodMs == nil || *mCode.PeriodMs != 30*86400000 {
		t.Fatalf("monthly code periodMs = %v, want 30d", mCode.PeriodMs)
	}
	for _, l := range limits {
		if l.Label == "Monthly" {
			t.Fatalf("lower-consumption Monthly window must not be emitted when Monthly code is higher: %+v", limits)
		}
	}
	findKimiWindow(t, limits, "Weekly")
}

// TestFetcherKimi_ShowsOnlyHighestMonthlyWindow pins the monthly display rule:
// between usages.limit_month_total ("Monthly") and usages.limit_month_code
// ("Monthly code"), only the window with the highest consumption is emitted,
// keeping that window's own label and reset_time.
func TestFetcherKimi_ShowsOnlyHighestMonthlyWindow(t *testing.T) {
	totalReset := "2099-01-18T00:00:00Z"
	codeReset := "2099-01-25T00:00:00Z"
	monthEntry := func(ratio any, reset string) map[string]any {
		return map[string]any{"used_ratio": ratio, "reset_time": reset}
	}
	cases := []struct {
		name      string
		usages    map[string]any
		wantLabel string
		wantUsed  string
		wantReset string
	}{
		{
			name: "monthly total higher",
			usages: map[string]any{
				"limit_month_total": monthEntry(0.209, totalReset),
				"limit_month_code":  monthEntry(0.205, codeReset),
			},
			wantLabel: "Monthly", wantUsed: "20.90", wantReset: totalReset,
		},
		{
			name: "monthly code higher",
			usages: map[string]any{
				"limit_month_total": monthEntry(0.21, totalReset),
				"limit_month_code":  monthEntry(0.55, codeReset),
			},
			wantLabel: "Monthly code", wantUsed: "55.00", wantReset: codeReset,
		},
		{
			name: "equal consumption prefers Monthly",
			usages: map[string]any{
				"limit_month_total": monthEntry(0.3, totalReset),
				"limit_month_code":  monthEntry(0.3, codeReset),
			},
			wantLabel: "Monthly", wantUsed: "30.00", wantReset: totalReset,
		},
		{
			name: "both untouched still reports one Monthly window",
			usages: map[string]any{
				"limit_month_total": monthEntry(0, totalReset),
				"limit_month_code":  monthEntry(0, codeReset),
			},
			wantLabel: "Monthly", wantUsed: "0.00", wantReset: totalReset,
		},
		{
			name: "only limit_month_total present",
			usages: map[string]any{
				"limit_month_total": monthEntry(0.12, totalReset),
			},
			wantLabel: "Monthly", wantUsed: "12.00", wantReset: totalReset,
		},
		{
			name: "only limit_month_code present",
			usages: map[string]any{
				"limit_month_code": monthEntry(0.34, codeReset),
			},
			wantLabel: "Monthly code", wantUsed: "34.00", wantReset: codeReset,
		},
		{
			name: "malformed total ignored in favor of valid code",
			usages: map[string]any{
				"limit_month_total": monthEntry("not-a-number", totalReset),
				"limit_month_code":  monthEntry(0.25, codeReset),
			},
			wantLabel: "Monthly code", wantUsed: "25.00", wantReset: codeReset,
		},
		{
			name: "null code ignored in favor of valid total",
			usages: map[string]any{
				"limit_month_total": monthEntry(0.18, totalReset),
				"limit_month_code":  nil,
			},
			wantLabel: "Monthly", wantUsed: "18.00", wantReset: totalReset,
		},
		{
			name:      "no monthly windows present",
			usages:    map[string]any{},
			wantLabel: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bodyBytes, err := json.Marshal(map[string]any{"usages": tc.usages})
			if err != nil {
				t.Fatal(err)
			}
			limits, raw := runKimiFetchLimits(t, "api.kimi.com", string(bodyBytes),
				`{ config: { apiKey: "k" }, session: {} }`)
			assertKimiSingleMonthlyWindow(t, limits, raw, tc.wantLabel, tc.wantUsed, tc.wantReset)
		})
	}
}

func assertKimiSingleMonthlyWindow(t *testing.T, limits []kimiWindow, raw, wantLabel, wantUsed, wantReset string) {
	t.Helper()
	monthlyCount := 0
	for _, l := range limits {
		if l.Label == "Monthly" || l.Label == "Monthly code" {
			monthlyCount++
		}
	}
	if wantLabel == "" {
		if monthlyCount != 0 {
			t.Fatalf("expected no monthly windows, got %+v", limits)
		}
		return
	}
	if monthlyCount != 1 {
		t.Fatalf("expected exactly 1 monthly window, got %d in %s", monthlyCount, raw)
	}
	w := findKimiWindow(t, limits, wantLabel)
	if fmt.Sprintf("%.2f", w.Used) != wantUsed || w.Limit != 100 {
		t.Fatalf("%s used/limit = %.2f/%v, want %s/100", wantLabel, w.Used, w.Limit, wantUsed)
	}
	if w.ResetsAt == nil || *w.ResetsAt != wantReset {
		t.Fatalf("%s resetsAt = %v, want winner's reset_time %q", wantLabel, w.ResetsAt, wantReset)
	}
}

func TestFetcherKimi_ParsesUsagesOnlyPayloadWithoutLegacyLimits(t *testing.T) {
	reset5h := time.Now().UTC().Add(3 * time.Hour).Format(time.RFC3339)
	resetMo := time.Now().UTC().Add(20 * 24 * time.Hour).Format(time.RFC3339)
	body := fmt.Sprintf(`{
		"usages": {
			"limit_5h": {"used_ratio": 0.0323, "reset_time": %q},
			"limit_month_total": {"used_ratio": 0, "reset_time": %q},
			"limit_month_code": {"used_ratio": 0.205, "reset_time": %q}
		}
	}`, reset5h, resetMo, resetMo)

	limits, raw := runKimiFetchLimits(t, "api.kimi.com", body,
		`{ config: { apiKey: "k" }, session: {} }`)
	if len(limits) != 2 {
		t.Fatalf("expected 2 windows from usages-only payload (5h + highest monthly), got %d: %s", len(limits), raw)
	}
	sess := findKimiWindow(t, limits, "Session (5h)")
	if sess.ResetsAt == nil || *sess.ResetsAt != reset5h {
		t.Fatalf("session resetsAt = %v, want %q (snake_case reset_time)", sess.ResetsAt, reset5h)
	}
	mCode := findKimiWindow(t, limits, "Monthly code")
	if mCode.Limit != 100 || fmt.Sprintf("%.2f", mCode.Used) != "20.50" {
		t.Fatalf("monthly code window = %v/%v, want 20.5/100", mCode.Used, mCode.Limit)
	}
}

func TestFetcherKimi_SkipsMalformedUsagesRatioEntries(t *testing.T) {
	body := `{
		"usages": {
			"limit_month_total": {"used_ratio": "not-a-number"},
			"limit_month_code": null
		}
	}`
	limits, raw := runKimiFetchLimits(t, "api.kimi.com", body,
		`{ config: { apiKey: "k" }, session: {} }`)
	if len(limits) != 0 {
		t.Fatalf("malformed ratios must not fabricate windows, got: %s", raw)
	}
}

func TestFetcherKimi_MonthAndWeekTimeUnitLabels(t *testing.T) {
	body := `{
		"limits": [
			{"window": {"duration": 1, "timeUnit": "TIME_UNIT_MONTH"},
			 "detail": {"limit": "100", "used": "12", "resetTime": "2099-08-01T00:00:00Z"}},
			{"window": {"duration": 1, "timeUnit": "TIME_UNIT_WEEK"},
			 "detail": {"limit": "100", "used": "30", "resetTime": "2099-08-08T00:00:00Z"}}
		]
	}`
	limits, raw := runKimiFetchLimits(t, "api.kimi.com", body,
		`{ config: { apiKey: "k" }, session: {} }`)
	if len(limits) != 2 {
		t.Fatalf("expected 2 windows, got %d: %s", len(limits), raw)
	}
	// Sorted shortest-period first: week (7d) before month (~30d).
	if !strings.HasPrefix(limits[0].Label, "Weekly") {
		t.Fatalf("first window = %q, want Weekly label for TIME_UNIT_WEEK (%s)", limits[0].Label, raw)
	}
	if !strings.HasPrefix(limits[1].Label, "Monthly") {
		t.Fatalf("second window = %q, want Monthly label for TIME_UNIT_MONTH (%s)", limits[1].Label, raw)
	}
}

func TestQuota_KimiHighestMonthlyWindowRendersInCommandAndFooterSegment(t *testing.T) {
	env := newQuotaTestEnv(t)
	// Mirror pluginProvidersMap (internal/app/plugins.go): provider is "" when
	// omitted in YAML, baseUrl is "" when base_url is unset, apiKey is camelCase.
	env.setProvider("kimi-code", map[string]any{
		"id":       "kimi-code",
		"name":     "Kimi Code",
		"provider": "",
		"apiKey":   "sk-kimi-test",
		"baseUrl":  "",
		"endpoint": "https://api.kimi.com/coding/v1",
	})
	env.setActiveProvider("kimi-code")
	env.respond("api.kimi.com/coding/v1/usages", 200, kimiLiveLikePayload(0.04, 0.21, 0.55))
	env.load(t)
	env.warmCache(t)

	out := env.callCommand("quota")
	if strings.Contains(out, "| Monthly |") || !strings.Contains(out, "| Monthly code |") {
		t.Fatalf("/quota must render only the higher Monthly code window, not Monthly:\n%s", out)
	}
	var codeRow string
	for _, ln := range strings.Split(out, "\n") {
		if strings.Contains(ln, "| Monthly code |") {
			codeRow = ln
		}
	}
	if !strings.Contains(codeRow, "55%") || strings.Contains(codeRow, "| — |") {
		t.Fatalf("monthly code row missing 55%% usage or reset countdown: %s", codeRow)
	}

	// Three non-zero windows exist (5h 4%, weekly 10%, month_code 55%).
	seg := ansi.Strip(env.renderSegment())
	if seg != "[4%|10%|55%]" {
		t.Fatalf("footer segment = %q, want [4%%|10%%|55%%]", seg)
	}

	// When legacy weekly usage is untouched (0%, as on the live account), the
	// footer omits it and surfaces session + the highest monthly window.
	payload := strings.Replace(kimiLiveLikePayload(0.04, 0.21, 0.55),
		`"used": "10", "remaining": "90"`, `"remaining": "100"`, 1)
	env.respond("api.kimi.com/coding/v1/usages", 200, payload)
	env.warmCache(t)
	seg = ansi.Strip(env.renderSegment())
	if seg != "[4%|55%]" {
		t.Fatalf("footer segment with 0%% weekly = %q, want [4%%|55%%] (session + highest monthly)", seg)
	}

	// Flip consumption so Monthly (30%) beats Monthly code (12%).
	flip := strings.Replace(kimiLiveLikePayload(0.04, 0.30, 0.12),
		`"used": "10", "remaining": "90"`, `"remaining": "100"`, 1)
	env.respond("api.kimi.com/coding/v1/usages", 200, flip)
	env.warmCache(t)
	out = env.callCommand("quota")
	if !strings.Contains(out, "| Monthly |") || strings.Contains(out, "| Monthly code |") {
		t.Fatalf("/quota must render only Monthly when its consumption is higher:\n%s", out)
	}
	seg = ansi.Strip(env.renderSegment())
	if seg != "[4%|30%]" {
		t.Fatalf("footer segment after flip = %q, want [4%%|30%%]", seg)
	}
}

func TestQuota_KimiLiveRatiosShownInCommandAndSegment(t *testing.T) {
	// Exact ratios observed live: 5h 0.0323 (3%), month total 0.209 (21%),
	// month code 0.205 (21%); legacy usage has remaining == limit (used omitted).
	now := time.Now().UTC()
	body := fmt.Sprintf(`{
		"usage": {"limit": "100", "remaining": "100", "resetTime": %q},
		"limits": [
			{"window": {"duration": 300, "timeUnit": "TIME_UNIT_MINUTE"},
			 "detail": {"limit": "100", "used": "3", "remaining": "97", "resetTime": %q}}
		],
		"usages": {
			"limit_5h": {"used_ratio": 0.0323, "reset_time": %q},
			"limit_month_total": {"used_ratio": 0.209, "reset_time": "2099-01-18T00:00:00Z"},
			"limit_month_code": {"used_ratio": 0.205, "reset_time": "2099-01-18T00:00:00Z"}
		}
	}`, now.Add(5*24*time.Hour).Format(time.RFC3339), now.Add(4*time.Hour).Format(time.RFC3339), now.Add(4*time.Hour).Format(time.RFC3339))

	env := newQuotaTestEnv(t)
	env.setProvider("kimi-code", map[string]any{
		"id": "kimi-code", "provider": "", "apiKey": "sk-kimi-test",
		"baseUrl": "", "endpoint": "https://api.kimi.com/coding/v1",
	})
	env.setActiveProvider("kimi-code")
	env.respond("api.kimi.com/coding/v1/usages", 200, body)
	env.load(t)
	env.warmCache(t)

	out := env.callCommand("quota")
	if strings.Count(out, "| Kimi | Session (5h) |") != 1 {
		t.Fatalf("/quota must render exactly one Session (5h) row (no duplicate from usages.limit_5h):\n%s", out)
	}
	if !strings.Contains(out, "| Monthly |") || strings.Contains(out, "| Monthly code |") {
		t.Fatalf("/quota must render only Monthly (20.9%% > 20.5%%) for live payload:\n%s", out)
	}
	seg := ansi.Strip(env.renderSegment())
	if seg != "[3%|21%]" {
		t.Fatalf("footer segment = %q, want [3%%|21%%] (session + highest monthly only)", seg)
	}
}

func TestQuota_KimiProviderIdentitiesBindToUsagesEndpoint(t *testing.T) {
	cases := []struct {
		name      string
		configID  string
		provider  string
		baseURL   string
		endpoint  string
		wantURL   string
		wantMatch string
	}{
		{
			name: "kimi id", configID: "kimi", provider: "kimi",
			endpoint: "https://api.kimi.com/coding/v1",
			wantURL:  "https://api.kimi.com/coding/v1/usages", wantMatch: "api.kimi.com/coding/v1/usages",
		},
		{
			name: "kimi-code id without provider field (user config)", configID: "kimi-code", provider: "",
			endpoint: "https://api.kimi.com/coding/v1",
			wantURL:  "https://api.kimi.com/coding/v1/usages", wantMatch: "api.kimi.com/coding/v1/usages",
		},
		{
			name: "moonshot provider identity", configID: "moonshot-sub", provider: "moonshot",
			endpoint: "https://api.kimi.com/coding/v1",
			wantURL:  "https://api.kimi.com/coding/v1/usages", wantMatch: "api.kimi.com/coding/v1/usages",
		},
		{
			name: "kimi-for-coding id without provider field", configID: "kimi-for-coding", provider: "",
			endpoint: "https://api.kimi.com/coding/v1",
			wantURL:  "https://api.kimi.com/coding/v1/usages", wantMatch: "api.kimi.com/coding/v1/usages",
		},
		{
			name: "models.dev kimi-code-plan-global id", configID: "kimi-code-plan-global", provider: "kimi-code-plan-global",
			endpoint: "https://api.kimi.ai/coding/v1",
			wantURL:  "https://api.kimi.ai/coding/v1/usages", wantMatch: "api.kimi.ai/coding/v1/usages",
		},
		{
			name: "custom id via provider alias and baseUrl override with trailing slash", configID: "work-kimi", provider: "kimi-code",
			baseURL: "https://kimi-relay.example.com/coding/v1/", endpoint: "",
			wantURL: "https://kimi-relay.example.com/coding/v1/usages", wantMatch: "kimi-relay.example.com/coding/v1/usages",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newQuotaTestEnv(t)
			env.setProvider(tc.configID, map[string]any{
				"id": tc.configID, "provider": tc.provider,
				"apiKey": "sk-kimi-bind-test", "baseUrl": tc.baseURL, "endpoint": tc.endpoint,
			})
			env.setActiveProvider(tc.configID)
			env.respond(tc.wantMatch, 200, kimiLiveLikePayload(0.04, 0.21, 0.55))
			env.load(t)
			env.warmCache(t)

			// The mock answers ONLY on wantMatch (everything else 404s), so
			// rendering monthly rows proves the fetcher queried tc.wantURL.
			out := env.callCommand("quota")
			if strings.Contains(out, "error:") {
				t.Fatalf("%s: fetch failed (wrong URL queried, expected %s):\n%s", tc.name, tc.wantURL, out)
			}
			if !strings.Contains(out, "| Monthly code |") || strings.Contains(out, "| Monthly |") {
				t.Fatalf("%s: /quota missing Kimi highest monthly row for provider id %q:\n%s", tc.name, tc.configID, out)
			}
			if !strings.Contains(strings.ToLower(env.seenAuthHeaders()), "bearer sk-kimi-bind-test") {
				t.Fatalf("%s: provider apiKey was not sent as Bearer token: %q", tc.name, env.seenAuthHeaders())
			}
		})
	}
}
