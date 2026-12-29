// fetchers/kimi.js — Kimi (Moonshot) quota via the coding usages API.
//
// Verified against the live endpoint (2026-07): GET
// https://api.kimi.com/coding/v1/usages accepts the SAME API key used for
// inference (sk-kimi-...), so no separate OAuth dance is required. Response:
//
//	{
//	  "user":   { "membership": { "level": "LEVEL_ADVANCED" } },
//	  "usage":  { "limit": "100", "used": "21", "remaining": "79",
//	              "resetTime": "2026-07-24T07:41:33Z" },
//	  "limits": [ { "window": { "duration": 300, "timeUnit": "TIME_UNIT_MINUTE" },
//	                "detail": { "limit": "100", "used": "4", "remaining": "96",
//	                            "resetTime": "..." } } ]
//	}
//
// Legacy numeric fields are STRINGS. "usage" is the weekly-class window;
// "limits[]" carries the short session window (300 min = 5h) and any extra
// windows the account has. Labels are derived from the window duration so a
// plan change (5h→6h, 7d→30d) still renders correctly.
//
// Verified live 2026-12-27: responses also carry a top-level "usages" map of
// ratio windows with NUMERIC `used_ratio` (0..1) and snake_case `reset_time`:
//   "usages": {
//     "limit_5h":           { "used_ratio": 0.0323, "reset_time": "..." },
//     "limit_month_total":  { "used_ratio": 0.209,  "reset_time": "..." },
//     "limit_month_code":   { "used_ratio": 0.205,  "reset_time": "..." }
//   }
// Those monthly limits are the ones Kimi shows on its dashboard; ignoring
// `usages` dropped them from /quota and the footer segment. Because the two
// monthly ratios overlap closely, only the higher-consumption one of
// `limit_month_total` ("Monthly") and `limit_month_code` ("Monthly code") is
// emitted (ties prefer "Monthly").

var hq = require("../lib/http-quota.js");

var DEFAULT_BASE = "https://api.kimi.com/coding/v1";
var FIVE_H_MS = 5 * 3600000;
var WEEK_MS = 7 * 86400000;
var MONTH_MS = 30 * 86400000;

// Ratio windows reported under `usages` (in priority/tie-break order). Only
// limit_5h duplicates limits[]'s session window when both are returned. The
// `monthly` entries are mutually exclusive: only the higher-consumption one
// is emitted. Labels fit on one line in /quota's narrow Window column
// ("Session (5h)" is the widest at 12 chars; "Monthly code" is 12 chars too).
var USAGES_WINDOWS = [
	{ key: "limit_5h", label: "Session (5h)", periodMs: FIVE_H_MS, sessionSummary: true },
	{ key: "limit_month_total", label: "Monthly", periodMs: MONTH_MS, monthly: true },
	{ key: "limit_month_code", label: "Monthly code", periodMs: MONTH_MS, monthly: true }
];

var desc = {
	auth: hq.apiKeyAuth().auth,
	authError: "no_api_key",
	url: function(ctx) {
		var base = trimSlash(ctx.config.baseUrl || ctx.config.endpoint || DEFAULT_BASE);
		// The inference endpoint is .../coding/v1; the quota API hangs off it.
		return base + (/\/usages$/.test(base) ? "" : "/usages");
	},
	headers: hq.bearerHeaders,
	map: function(body) {
		return { plan: planLabel(body), limits: extractLimits(body) };
	}
};

function fetch(ctx) {
	return hq.runFetch(desc, ctx);
}

// extractLimits maps the usages payload onto the shared {label, used, limit,
// resetsAt} shape, ordered shortest window first (session, weekly, monthly).
function extractLimits(body) {
	var out = [];
	var rows = body.limits || [];
	for (var i = 0; i < rows.length; i++) {
		var item = rows[i] || {};
		var q = quota(item.detail || item);
		if (!q) {
			continue;
		}
		var periodMs = windowMs(item.window);
		out.push({
			label: windowLabel(periodMs),
			used: q.used,
			limit: q.limit,
			resetsAt: q.resetsAt,
			periodMs: periodMs || null
		});
	}
	appendUsagesWindows(out, body.usages);
	// The top-level "usage" object is the long (weekly) window. Append it when
	// it is not a duplicate of an entry already collected.
	var uq = quota(body.usage);
	if (uq && !sameQuotaList(out, uq)) {
		out.push({ label: "Weekly", used: uq.used, limit: uq.limit, resetsAt: uq.resetsAt, periodMs: WEEK_MS });
	}
	return sortByPeriod(out);
}

// appendUsagesWindows maps the `usages` ratio map onto out, skipping limit_5h
// when limits[] already supplied the 5-hour session window, and emitting at
// most one monthly window (the highest-consumption of Monthly / Monthly code).
function appendUsagesWindows(out, usages) {
	if (!usages || typeof usages !== "object") {
		return;
	}
	for (var i = 0; i < USAGES_WINDOWS.length; i++) {
		var spec = USAGES_WINDOWS[i];
		if (spec.monthly) {
			continue;
		}
		var row = usages[spec.key];
		if (!row || typeof row !== "object") {
			continue;
		}
		if (spec.sessionSummary && hasPeriod(out, spec.periodMs)) {
			continue;
		}
		pushRatioWindow(out, spec, ratioQuota(row));
	}
	var best = highestMonthlyWindow(usages);
	if (best) {
		pushRatioWindow(out, best.spec, best.q);
	}
}

// highestMonthlyWindow picks the valid monthly ratio window with the highest
// consumption (ties keep the earlier descriptor, so Monthly beats Monthly code
// on a tie). Returns {spec, q} or null when neither entry is usable.
function highestMonthlyWindow(usages) {
	var best = null;
	for (var i = 0; i < USAGES_WINDOWS.length; i++) {
		var spec = USAGES_WINDOWS[i];
		if (!spec.monthly) {
			continue;
		}
		var row = usages[spec.key];
		if (!row || typeof row !== "object") {
			continue;
		}
		var q = ratioQuota(row);
		if (q && (!best || q.used / q.limit > best.q.used / best.q.limit)) {
			best = { spec: spec, q: q };
		}
	}
	return best;
}

function pushRatioWindow(out, spec, q) {
	if (!q || sameQuotaList(out, q)) {
		return;
	}
	out.push({
		label: spec.label,
		used: q.used,
		limit: q.limit,
		resetsAt: q.resetsAt,
		periodMs: spec.periodMs
	});
}

// ratioQuota normalizes a {used_ratio, reset_time} window onto a 100-point
// used/limit scale (same idiom as opencode.js) so bar/pct render unchanged.
// Falls back to count-shaped quota() rows if a deployment sends counts.
function ratioQuota(row) {
	if (row.used_ratio === undefined || row.used_ratio === null) {
		return quota(row);
	}
	var raw = Number(row.used_ratio);
	if (isNaN(raw) || raw < 0) {
		return null;
	}
	return { used: raw * 100, limit: 100, resetsAt: resetTimeOf(row) };
}

function hasPeriod(list, periodMs) {
	for (var i = 0; i < list.length; i++) {
		if (list[i].periodMs === periodMs) {
			return true;
		}
	}
	return false;
}

// sortByPeriod orders windows shortest-period first with a deterministic
// insertion-order tie-break for equal-length windows.
function sortByPeriod(list) {
	var indexed = [];
	for (var i = 0; i < list.length; i++) {
		indexed.push({ lim: list[i], idx: i });
	}
	indexed.sort(function(a, b) {
		var pa = a.lim.periodMs || 1e15;
		var pb = b.lim.periodMs || 1e15;
		return pa !== pb ? pa - pb : a.idx - b.idx;
	});
	var out = [];
	for (var j = 0; j < indexed.length; j++) {
		out.push(indexed[j].lim);
	}
	return out;
}

// quota normalizes {limit, used | remaining, resetTime} (all string-typed by
// the API) into {used, limit, resetsAt}, or null when unusable.
function quota(row) {
	if (!row) {
		return null;
	}
	var limit = num(row.limit);
	if (limit <= 0) {
		return null;
	}
	var used = num(row.used);
	if (row.used === undefined || row.used === null) {
		var remaining = num(row.remaining);
		used = limit - remaining;
	}
	return { used: used, limit: limit, resetsAt: resetTimeOf(row) };
}

function resetTimeOf(row) {
	return row.resetTime || row.reset_time || row.reset_at || null;
}

// windowMs converts {duration, timeUnit} to milliseconds (0 when unknown).
function windowMs(w) {
	if (!w) {
		return 0;
	}
	var d = num(w.duration);
	if (d <= 0) {
		return 0;
	}
	var unit = String(w.timeUnit || w.time_unit || "").toUpperCase();
	if (unit.indexOf("MINUTE") >= 0) {
		return d * 60000;
	}
	if (unit.indexOf("HOUR") >= 0) {
		return d * 3600000;
	}
	if (unit.indexOf("DAY") >= 0) {
		return d * 86400000;
	}
	if (unit.indexOf("WEEK") >= 0) {
		return d * WEEK_MS;
	}
	if (unit.indexOf("MONTH") >= 0) {
		return d * MONTH_MS;
	}
	if (unit.indexOf("SECOND") >= 0) {
		return d * 1000;
	}
	return 0;
}

// windowLabel names a window from its duration: 5h → "Session (5h)",
// 7d → "Weekly", 30d → "Monthly". Parenthesized durations feed shortTag().
function windowLabel(ms) {
	if (ms <= 0) {
		return "Session";
	}
	var min = ms / 60000;
	if (min < 24 * 60) {
		var h = Math.round(min / 60 * 10) / 10;
		return "Session (" + h + "h)";
	}
	var days = Math.round(min / (24 * 60));
	if (days >= 28) {
		return "Monthly (" + days + "d)";
	}
	if (days >= 7) {
		return "Weekly (" + days + "d)";
	}
	return "Session (" + days + "d)";
}

// planLabel maps "LEVEL_ADVANCED" → "Advanced".
function planLabel(body) {
	var level = body && body.user && body.user.membership && body.user.membership.level;
	if (!level || typeof level !== "string") {
		return null;
	}
	var cleaned = level.replace(/^LEVEL_/, "").replace(/_/g, " ").toLowerCase();
	return cleaned.replace(/\b[a-z]/g, function(c) { return c.toUpperCase(); });
}

// sameQuotaList reports whether q duplicates an entry already in out.
function sameQuotaList(out, q) {
	for (var i = 0; i < out.length; i++) {
		if (out[i].used === q.used && out[i].limit === q.limit && out[i].resetsAt === q.resetsAt) {
			return true;
		}
	}
	return false;
}

function trimSlash(s) { return String(s).replace(/\/+$/, ""); }
function num(v) { var n = Number(v); return isNaN(n) ? 0 : n; }

module.exports = {
	name: "Kimi",
	auth: { type: "api_key" },
	refreshInterval: 300000,
	quotaEndpoint: true,
	fetch: fetch
};
