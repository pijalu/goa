# Kimi monthly quota review — why Kimi shows a monthly limit and Goa `/quota` did not

- **Review date**: 2026-12-27 (requested report filename `docs/kimi-monthly-quota-review.2026-12-26.md`)
- **User note (verbatim)**: `note: Kimi show a monthly limit / not shown on quota => review`
- **Verdict**: Confirmed bug in Goa's bundled `provider-quota` plugin — **Kimi's API does return monthly limits, and Goa was fetching them from the right endpoint but dropping them during parsing**.
  - Kimi's live `GET /coding/v1/usages` response carries the monthly limits in a top-level `usages` ratio map (`limit_month_total`, `limit_month_code`, plus `limit_5h`), alongside legacy `limits[]` and `usage` fields.
  - `fetchers/kimi.js` only read `body.limits` and `body.usage` and ignored `body.usages` completely. Neither `/quota` nor the footer segment filtered out monthly rows — the monthly limits never entered `entry.limits` in the first place.
  - Fixed with TDD (`-race` green on `./plugins`, `./provider`, `./internal/app`), verified end-to-end in the real TUI via a Filmstrip test, logged in `bugs.md` and closed/archived into `docs/archive/`.
  - A pre-existing data race in `ProviderManager.Active()` vs `SetActive`/`SetConfig` was also reproduced under `-race` during filmstrip validation and fixed with a TDD race regression test.

No API keys, tokens, or PII appear in this document, tests, or commits. The only external network call made to Kimi was **one read-only HTTP GET** to the usage endpoint; all other verification ran against local mocks or `127.0.0.1` test servers.

---

## 1. Complete quota path trace for Kimi (criterion 1)

All line numbers below refer to `HEAD` (`8d7b5e42`) for pre-fix code; post-fix locations are given in §4.

### 1.1 How the bundled quota plugin is packaged and loaded

1. **Embedded at build time**: `plugins/bundled/bundled.go:20-24` embeds `provider-quota` via `//go:embed provider-quota` (`embed.FS`), `ProviderQuotaID = "provider-quota"`. `ProviderQuotaSource` reads `version` from the embedded `plugin.yaml` manifest (`plugins/bundled/provider-quota/plugin.yaml`, bumped here `1.4.0` → `1.4.1`).
   - Consequence: updating JS on disk alone does not change an already-built `goa` binary — the binary must be rebuilt so the new JS is embedded.
2. **Materialization and stale-version cleanup**: `plugins/bundled_load.go:54` `Manager.MaterializeBundled` copies the embedded tree to `<managerRoot>/bundled/provider-quota@<version>/` (in practice `~/.goa/plugins/bundled/provider-quota@...`). Before this fix the user's machine had `~/.goa/plugins/bundled/provider-quota@1.4.0` (`version: 1.4.0`). `bundledContentIntact` (`plugins/bundled_load.go:140+`) re-materializes if content differs from the embed FS, and `pruneBundledVersions` (`plugins/bundled_load.go:120-138`) removes older `<id>@<ver>` directories so a stale copy can never win command registration.
3. **Manifest permissions**: `plugins/bundled/provider-quota/plugin.yaml` declares `provider-keys`, `oauth-token`, `account-write`, `ui-confirm`, `network`.

### 1.2 Go host → plugin JS bridge: config, provider map, and API key exposure

`internal/app/plugins.go`:

- `pluginConfigFor` (`internal/app/plugins.go:366-376`) supplies `goa.config()`:
  ```go
  activeProvider, activeModel := sessionModelSelection(s)
  return map[string]any{
      "providers":      pluginProvidersMap(s),
      "activeProvider": activeProvider,
      "activeModel":    activeModel,
  }
  ```
- `sessionModelSelection` (`internal/app/models.go:125-141`) resolves the **session's actual** `(providerID, modelID)`:
  - If a session model is bound (`boundSessionModel`), it maps `mdl.BaseURL` back to the provider profile ID via `providerIDForBoundModel(subs.liveConfig(), mdl.BaseURL)` (`internal/app/models.go:162-173`, matching normalized endpoints after trimming `/chat/completions`), falling back to `sessionProviderID(subs)` (`internal/app/models.go:26-39`, which asks `providerMgr.Active()` first, then `liveConfig().ActiveProvider`).
  - Otherwise `unboundSessionModelSelection` (`internal/app/models.go:143-154`) uses `sessionProviderID` + live config model.
- `pluginProvidersMap` (`internal/app/plugins.go:391-422`) converts `cfg.Providers` (`config.ProviderConfig`, `config/config_types.go:244-266`) into a JS map keyed by `p.ID`:
  - `id` = `p.ID`, `name` = `p.Name`, `provider` = `p.Provider` (`""` when omitted in YAML — the `provider:` field is optional in `ProviderConfig`!)
  - `apiKey` = `p.APIKey` (fallback `s.providerMgr.ResolveAPIKey(p.ID)`), `baseUrl` = `p.BaseURL` (`base_url` in YAML, `""` when unset), `endpoint` = `p.Endpoint` (`endpoint` in YAML), plus `p.Extra` keys merged underneath structural fields.

### 1.3 Provider detection, fetcher binding, and footer segment binding

- **Fetcher registry** (`plugins/bundled/provider-quota/plugin.js:45-53`): `register("kimi", require("./fetchers/kimi.js"))` registers one fetcher id `"kimi"`, `fetcher.name = "Kimi"` (`fetchers/kimi.js`).
- **Session-model-aware footer binding** (commit `807121ba` — `fix(quota,plugins): bind quota status segment and session usage view to session model/provider`, on this branch; note the handover's hash `e90b058c` is an unrelated commit):
  - Plugin segment registration (`plugin.js:1852-1862`): `goa.ui.addSegment({ id: "quota", priority: 10, render: function() { return statusRender(); } })`.
  - Explicit-provider status surface (`plugin.js:1866-1870`): `goa.ui.registerProviderStatus("quota", function(providerId) { return statusRenderForProvider(providerId); })` — consumed by orchestration footer role rows via `internal/app/orch_quota.go:72` (`ui.RenderProviderStatus("quota", pid)`).
  - `plugins/quota_session_model_test.go`:
    - `TestQuotaStatusSegmentTracksSessionProviderSwitch` (`:40-67`) verifies the footer quota segment follows the session's active provider when `goa.config().activeProvider` changes.
    - `TestQuotaSessionUsageShowsSessionModel` (`:14-38`) verifies `/quota`'s `## Session Usage (current)` table renders `modelDisplay || model` via `renderSessionTable()` (`plugin.js:885-899`).
- **Active provider → fetcher id** (`plugin.js`):
  - `activeFetcherId()` (`:286-289`): `fetcherIdForProvider(goa.config().activeProvider) || "local"` (`_fallbackId = "local"`).
  - `fetcherIdForProvider(providerId)` (`:297-317`): normalizes `providerId` via `normalizeId` (`:122-124`, strips `.`, `-`, `_`, lowercases), tries `fetcherIdForNormIdentity` (`:321-334`, matches `normalizeId(id) === wantedNorm || fetcherAliases(normalizeId(id), wantedNorm)` over non-fallback fetchers), then looks up the provider config entry by `key`/`p.id` and tries its `p.provider || p.id || key` identity.
  - `fetcherIdForProvider` returns `""` when nothing matches → `activeFetcherId()` falls back to `"local"`. For a non-local provider `appendUnsupportedNote` (`plugin.js:1009-1018`) adds `_Quota tracking is not supported for provider ..._` in `/quota`, and `statusRenderForProvider` (`plugin.js:396-402`) returns `""` (footer shows no quota segment). This is exactly what happened for `kimi-code-plan-global` in the RED test before the alias fix.
- **Fetcher id → provider config for the HTTP call**: `sessionContext(fetcherId)` (`plugin.js:150-155`) passes `config: providerConfigFor(fetcherId)` to `fetcher.fetch`.
  - `providerConfigFor(fetcherId)` (`plugin.js:72-92`):
    1. Direct id hit: `if (providers[fetcherId]) return providers[fetcherId];` (`:75-77`).
    2. Identity scan over `providers`: `ident = (p.provider || p.id || key).toLowerCase()` — matches when `ident === fetcherId`, `normalizeId(ident) === normalizeId(fetcherId)`, or `fetcherAliases(normalizeId(fetcherId), normalizeId(ident))`.
  - `normalizeId` (`:122-124`) and `fetcherAliases` (`:130-146`, pre-fix Kimi rule at `:132`): pre-fix Kimi aliases were `ident === "kimicode" || ident === "kimiforcoding" || ident === "moonshot"`.

#### Provider/config matching matrix (verified by tests in `plugins/quota_kimi_monthly_test.go`)

| Config shape | Pre-fix binding | Post-fix binding | Notes |
| --- | --- | --- | --- |
| `id: kimi`, `provider: "kimi"`, `endpoint: https://api.kimi.com/coding/v1` | `kimi` | `kimi` | Direct id match |
| `id: kimi-code` with `provider` omitted (`""`), `endpoint: https://api.kimi.com/coding/v1` (**exact user config**) | `kimi` via `ident = p.id` → `kimicode` alias | `kimi` | User's case binds and authenticates correctly |
| `id: moonshot-sub`, `provider: moonshot`, Kimi coding endpoint | `kimi` via `moonshot` alias | `kimi` | Alias path |
| `id: kimi-for-coding`, `provider` omitted | `kimi` via `kimiforcoding` alias | `kimi` | Alias path |
| `id: kimi-code-plan-global` / `kimi-code-plan-cn` (models.dev presets in `internal/agentic/provider/models/api.json`: `https://api.kimi.ai/coding/v1` and `https://api.kimi.com/coding/v1`), `provider` omitted or equal to id | **No match** (`kimicodeplanglobal` not in alias list) → "Quota tracking is not supported" | `kimi` via `ident.indexOf("kimicode") === 0` | Fixed in `plugin.js` `fetcherAliases` |
| Custom id (e.g. `work-kimi`), `provider: kimi-code`, custom `baseUrl` (trailing slash trimmed) or `endpoint` | `kimi` | `kimi` | Fetcher queries `<baseUrl||endpoint>/usages` (§1.4) |

**Important preset distinction (`config/` + `internal/agentic/provider/schema/catalog.go`)**:
- Curated preset `kimi` (`catalog.go:419-430`) is named **"Moonshot"** and points at `https://api.moonshot.cn/v1` — the **Moonshot open platform** (pay-as-you-go API), `Provider: "kimi"`. Its `Extra` map also merges `reasoning_key` etc. into `pluginProvidersMap` entries (structural fields win).
- Curated preset `kimi-code` (`catalog.go:432-444`) is named **"Kimi Code"** and points at `https://api.kimi.com/coding/v1` — the **Kimi for Coding subscription** endpoint that serves `/usages` with coding plan windows.
- Both map to fetcher id `"kimi"`. If a user configures **both** `id: kimi` (Moonshot platform) **and** `id: kimi-code` (Kimi for Coding) at once, `providerConfigFor("kimi")`'s direct-id check (`plugin.js:75`) returns `providers["kimi"]` for every `"kimi"` fetcher refresh — even when `activeProvider` is `"kimi-code"`. That is a pre-existing multi-provider aliasing edge case in shared `providerConfigFor` logic; it does **not** affect this user's environment (only `kimi-code` exists; no `api.moonshot.*` endpoint in `~/.goa/config.yaml`). See §7 recommendations.

### 1.4 HTTP endpoint and headers queried for Kimi

From `plugins/quota_kimi_test.go` (`TestFetcherKimi_ParsesRealAPIShape`, `TestFetcherKimi_NoAPIKey`, `TestFetcherKimi_AuthFailed`, `TestQuota_KimiCodeConfigMatchesKimiFetcher`) and source under test:

- **URL**: `plugins/bundled/provider-quota/fetchers/kimi.js:28-32`:
  ```js
  var base = trimSlash(ctx.config.baseUrl || ctx.config.endpoint || DEFAULT_BASE);
  // base = trimSlash(...); appends "/usages" unless base already ends with "/usages"
  return base + (/\/usages$/.test(base) ? "" : "/usages");
  ```
  - `DEFAULT_BASE = "https://api.kimi.com/coding/v1"` (`kimi.js:23`).
  - `baseUrl` is falsy (`""`) in the user's config so `endpoint` (`https://api.kimi.com/coding/v1`) is used → `GET https://api.kimi.com/coding/v1/usages`.
  - Trailing slashes are stripped; custom `baseUrl` or `endpoint` overrides work (verified by custom baseUrl test case).
- **Auth**: `auth: hq.apiKeyAuth().auth`, `authError: "no_api_key"` (`lib/http-quota.js:31-36`): reads `ctx.config.apiKey`; if missing returns `{error: "no_api_key", plan: null, limits: []}` before any HTTP call.
- **Headers**: `headers: hq.bearerHeaders` (`lib/http-quota.js:49-51`):
  ```js
  { "Authorization": "Bearer " + token, "Accept": "application/json" }
  ```
  No special headers (`X-Device-Mid`, org id, etc.) are required — inference API key authenticates directly.
- **Transport & error mapping**: `lib/http-quota.js:55-70` `runFetch` → `getJSON` → `requestJSON` (`:95-116`): `goa.http.fetch(url, { method: "GET", headers: ..., timeoutMs: 15000 })`.
  - Transport error → `error` string; `401`/`403` → `auth_required`; other non-200 → `http_<status>`; unparseable JSON → `bad_response` (wrapped into `{error, plan: null, limits: []}`).
  - Refresh scheduler: `plugin.js:1886-1889` refreshes every 60s (`refreshInterval` on `kimi.js` is 300000 ms = 5 min per fetcher, checked in `refreshDue` `plugin.js:162-191`), and primes once at startup via `setTimeout(..., 0)` (`plugin.js:1898-1903`).

### 1.5 Raw JSON fields parsed vs ignored (pre-fix `kimi.js`)

Pre-fix `plugins/bundled/provider-quota/fetchers/kimi.js` (line numbers at `HEAD`):

| Field | Pre-fix handling | Location |
| --- | --- | --- |
| `body.user.membership.level` | `planLabel` strips `LEVEL_`, title-cases (`"LEVEL_ADVANCED"` → `"Advanced"`); `null` when absent | `planLabel` `:144-151` |
| `body.limits[]` (array) | Iterated into `candidates`; each item reads `item.detail || item` via `quota()` and `item.window` via `windowMs()` | `extractLimits` `:46-69` |
| `limits[].detail.limit` / `used` / `remaining` | `limit <= 0` skipped; `used` from `row.used`, else `limit - num(remaining)` (note: `row.used === undefined` → computed from `remaining`) | `quota` `:81-95` |
| `limits[].detail.resetTime` / `reset_at` | `row.resetTime || row.reset_at || null` | `quota` `:94` |
| `limits[].window.duration` / `timeUnit` (`time_unit`) | `windowMs` handled `MINUTE`, `HOUR`, `DAY`, `SECOND` **only** — `MONTH` and `WEEK` fell through to `0` (`:107-119`) | `windowMs` `:98-120` |
| `body.usage` (`limit`, `used`, `remaining`, `resetTime`) | Appended **last** with hardcoded `label: "Weekly"`, `periodMs: 7*86400000` unless `sameQuotaList` (exact `used`/`limit`/`resetsAt` equality with an existing entry) matched | `:70-75`, `:154-161` |
| **`body.usages` (top-level map)** | **COMPLETELY IGNORED** — never referenced anywhere in `kimi.js` (or anywhere else in `provider-quota` JS) | `extractLimits` `:46-77` |
| **`usages.*.used_ratio`** | **Ignored** (parser only knew integer/string `used` and `remaining`, not `0..1` ratios) | `quota` `:81-95` |
| **`usages.*.reset_time` (snake_case)** | **Ignored** (`quota` only checked `resetTime` and `reset_at`, not `reset_time`) | `quota` `:94` |

`windowLabel` (`:124-141`) itself already knew how to label monthly durations (`days >= 28` → `"Monthly (" + days + "d)"`), and `TestFetcherKimi_MonthlyWindow` (`plugins/quota_kimi_test.go:93-108`) passed — but only for synthetic 30-day `limits[]` entries, which Kimi's real response does not send.

### 1.6 Window filtering and label formatting into `/quota` and footer

- **`/quota` dispatch** (`plugin.js` `quotaCommand` `:584-624`):
  - `/quota` (`""`): warm cache → `renderFull(false)`; cold cache → `scheduleAsyncQuotaRender()` returns `"Fetching quotas…"` immediately (non-blocking).
  - `/quota:refresh`: `refreshAllDue(true)` synchronously, `goa.ui.refreshSegment("quota")`, returns `"Quota refreshed."`.
  - `/quota:json`: `renderJSON()` (`:1024-1041`) — `refreshAllDue(true)` then JSON with `providers.<id>.limits` (each enriched with `exhaustedAt`). Monthly windows appear here too once extracted.
  - `/quota:kimi` (`sub` matching `_fetchers[sub]`, `:617-619`): force-refreshes `kimi` then calls `renderFull(false)` (renders the full provider table, same as `/quota` warm render).
- **`/quota` row generation — no label/window-kind filter drops monthly**:
  - `renderFull` (`:650-695`) builds `## Session Usage (current)` and `## Provider Quotas` markdown tables (`| Provider | Window | Usage | At reset | Resets in | Status |`).
  - `appendProviderRows` (`:904-951`) iterates **every** `entry.limits[i]` in order (`:936-938`) and calls `renderLimitRow` (`:959-973`):
    - `format.pct(lim.used, lim.limit)` = `Math.round(used/limit*100)` (`lib/format.js:6-11`, integer percent), bar = `format.bar(p, 8)`.
    - `At reset` = `Math.round(projectedRatio(lim)*100)` (`plugin.js:539-552`, `978-980`) — projects window-end usage from elapsed fraction `(periodMs - (resetsAt - now)) / periodMs` when `resetsAt` + `periodMs` are known, else raw ratio.
    - `Resets in` = `format.durationUntil(lim.resetsAt)` (`lib/format.js:94-104` — returns `""` when `resetsAt` is missing/unparseable, so snake_case `reset_time` support matters for the countdown and projection).
    - `Status` = `windowStatus` (`:989-1002`): `"plenty of room"` / `"close to limit"` / `"over budget — exhausted at HH:MM"`.
  - `plan` is null on the user's live payload (`user` block absent), so the Provider cell renders `"Kimi"` (`display = entry.plan ? name + " (" + entry.plan + ")" : name`, `:935`).
- **Footer segment rendering — compact filters do apply here (by design)**:
  - `statusRender()` (`:376`) → `statusRenderForProvider("")` (`:384-408`, uses `activeFetcherId()` and `_cache`) → `statusEntryRender` (`:412-430`, handles `error` states and `local` `[∞]`) → `colorizedSegment(entry)` (`:441-480`):
    - Copies and sorts `entry.limits` by `periodMs` ascending (`:445-447`, unknown `periodMs` sorts last at `1e15`).
    - Iterates up to `parts.length < 3` (`:448`): **at most 3 windows**.
    - Skips `!lim.limit || lim.limit <= 0` and `pct === 0` (`:450-456`): **0% (untouched) windows are omitted** (`TestQuota_SegmentOmitsZeroWindows`, `plugins/quota_plugin_test.go:135`).
    - Each remaining part is `<pct>%` wrapped in ANSI color from `ratioColor(projectedRatio(lim))` (`ok` < 0.8, `warn` ≤ 1.0, `critical` > 1.0), joined with `|` inside `[...]` (or plain single-color when `goa.segmentColor` is unavailable).

---

## 2. Evidence-backed determination & live read-only endpoint check (criterion 2)

### 2.1 User environment inspection (names and non-secret fields only)

Inspected without printing secret values:
- `~/.goa/config.yaml`:
  - `active_provider: kimi-code`, `active_model: k3-2-flash`
  - Provider entry: `id: kimi-code`, `name: Kimi Code`, `endpoint: https://api.kimi.com/coding/v1`, `api_key` **set** (length 72, value redacted), `provider` key **absent** (so `p.Provider == ""` in Go → `provider: ""` in `pluginProvidersMap`), `base_url` absent (`BaseURL == ""`).
  - Several `models[]` entries reference `provider: kimi-code` (`k3-256k`, `kimi-for-coding`, `k3-1-pro`, `k3-2-flash`).
  - No `api.moonshot.*` provider entry configured.
- `.goa/config.yaml`: `active_provider: "kimi-code"`, `providers: []`.
- `.goa/config.local.yaml`: no Kimi/moonshot overrides.
- Environment variables matching `KIMI` or `MOONSHOT`: **none set**.
- `~/.goa/auth.json` top-level keys (values not read/printed): `mistral`, `openai`, `zai` — Kimi credential comes from YAML `api_key`, not `auth.json`.

Provider binding for this environment works: `activeProvider: "kimi-code"` → `activeFetcherId()` = `"kimi"`; `providerConfigFor("kimi")` finds the `kimi-code` entry via `ident = p.provider || p.id` = `"kimi-code"` → `normalizeId` `"kimicode"` → `fetcherAliases("kimi", "kimicode")` = true. It supplies the real `apiKey` and `endpoint`.

### 2.2 Single read-only live GET performed

Performed **one** read-only HTTP `GET` to `https://api.kimi.com/coding/v1/usages` using the `api_key` read into a Python variable from `~/.goa/config.yaml` (never echoed or written to a file) and header `Authorization: Bearer <key>`, `Accept: application/json`.
- **Result**: HTTP **200 OK**.
- Top-level keys returned: `['usage', 'limits', 'usages']`. **No `user` / membership block and no PII fields** were present in the response body at all.
- Raw response saved temporarily outside the repo at `/tmp/kimi_usages_live_raw.json` (never committed); sanitized copy at `/tmp/kimi_usages_live_sanitized.json`.

**Sanitized live payload (verbatim structure, numbers, ratios, and timestamps — nothing sensitive to redact inside the body):**

```json
{
  "usage": {
    "limit": "100",
    "remaining": "100",
    "resetTime": "2027-01-01T07:41:33.862985Z"
  },
  "limits": [
    {
      "window": {
        "duration": 300,
        "timeUnit": "TIME_UNIT_MINUTE"
      },
      "detail": {
        "limit": "100",
        "used": "3",
        "remaining": "97",
        "resetTime": "2026-12-27T10:41:33.862985Z"
      }
    }
  ],
  "usages": {
    "limit_5h": {
      "used_ratio": 0.0323,
      "reset_time": "2026-12-27T10:41:32Z"
    },
    "limit_month_total": {
      "used_ratio": 0.209,
      "reset_time": "2027-01-18T00:00:00Z"
    },
    "limit_month_code": {
      "used_ratio": 0.205,
      "reset_time": "2027-01-18T00:00:00Z"
    }
  }
}
```

### 2.3 Interpretation of the payload

- **Monthly limits (what Kimi shows and Goa was missing)**:
  - `usages.limit_month_total`: `used_ratio: 0.209` → **20.9%** of monthly total limit used, resets `2027-01-18T00:00:00Z` (monthly billing cycle anchored on day 18).
  - `usages.limit_month_code`: `used_ratio: 0.205` → **20.5%** of monthly code/coding limit used, same reset `2027-01-18T00:00:00Z`.
- **5-hour session window (reported twice in the payload)**:
  - Legacy `limits[0]` (`duration: 300 TIME_UNIT_MINUTE`, `detail.used: "3"`, `limit: "100"`, `resetTime` ≈ now+5h) and `usages.limit_5h` (`used_ratio: 0.0323` ≈ 3.23%, `reset_time` ≈ now+5h) describe the **same 5-hour rolling window**. A correct mapper must show **one** `Session (5h)` row, not two.
- **Legacy `usage` summary**:
  - `limit: "100", remaining: "100"` → `used` derived as `0`, labeled `"Weekly"` (`periodMs` 7d), `resetTime` `2027-01-01...` (distinct from the Jan 18 monthly billing reset). Existing unit tests (`plugins/quota_kimi_test.go:64`) explicitly assert the `Weekly` label for `body.usage`, so its handling is kept; because its `used` is 0, the footer omits it while `/quota` lists it at `0%`.

### 2.4 Exact root cause (file:line evidence at `HEAD`)

1. **Primary cause — `body.usages` ignored**: `plugins/bundled/provider-quota/fetchers/kimi.js:46-77` (`extractLimits`) builds `limits` only from `body.limits` (`:49`) and `body.usage` (`:72-75`). `body.usages` is never read, so `limit_month_total` and `limit_month_code` never become limit objects.
2. **Supporting parser gaps for `usages` entries**:
   - `quota(row)` (`kimi.js:81-95`) only knows `row.used` / `row.remaining` and `row.resetTime || row.reset_at` (`:94`) — it cannot parse `used_ratio` or `reset_time`.
   - `windowMs(w)` (`kimi.js:98-120`) lacks `TIME_UNIT_WEEK` and `TIME_UNIT_MONTH` (`:107-119` → returns `0` → `windowLabel(0)` = `"Session"`).
3. **Not the cause for this user — binding and `/quota` filtering**:
   - Endpoint and headers are correct (live GET to the exact URL `kimi.js` builds with the exact header `kimi.js` sends returned HTTP 200 and the monthly fields).
   - Provider id `kimi-code` binds to `kimi` (`plugins/quota_kimi_test.go:114-143` and RED matrix cases).
   - `/quota` renders every `entry.limits` item (`plugin.js:936-938`) with no monthly filter; the footer `colorizedSegment` never received monthly items either. In the pre-fix RED run the user's exact payload produced:

     ```text
     | Provider | Window | Usage | At reset | Resets in | Status |
     | --- | --- | --- | ---: | --- | --- |
     | Kimi | Session (5h) | ░░░░░░░░ 3% | 15% | +3h 59m | plenty of room |
     | Kimi | Weekly | ░░░░░░░░ 0% | 0% | +4d 23h | plenty of room |
     ```

     and the footer segment showed only the session window (0% weekly omitted).
4. **Secondary confirmed binding gap**: `fetcherAliases` (`plugin.js:132` at `HEAD`) lacked `kimi-code-plan-*` (models.dev Kimi for Coding provider ids `kimi-code-plan-cn` / `kimi-code-plan-global` from `internal/agentic/provider/models/api.json`, surfaced by `config.AllProviderPresets` → `presetFromModelsDev` in `config/presets.go:132-148` with `Provider` = `md.Identity` = `kimi-code-plan-global`). Those provider ids produced `_Quota tracking is not supported for provider 'kimi-code-plan-global'_` and no footer quota segment.

---

## 3. Expected display behavior after the fix

1. **`/quota` (and `/quota:kimi`, `/quota:json`)** lists every distinct window Kimi reports, sorted shortest period first:
   - `Session (5h)` (from `limits[]` when present, otherwise from `usages.limit_5h`) — shown once, never duplicated.
   - `Weekly` (from legacy `body.usage` when non-duplicate).
   - `Monthly` (from `usages.limit_month_total`) — usage bar + rounded % (`21%` for live `0.209`), `At reset` projection, `Resets in` countdown derived from `reset_time` (`2027-01-18T00:00:00Z`), `Status`.
   - `Monthly code` (from `usages.limit_month_code`) — same columns (`21%` for live `0.205`, disambiguated from `Monthly` by its label).
   - Labels `Monthly` (7 chars) and `Monthly code` (12 chars) are chosen so they read cleanly and avoid parenthesized fragments; a 0% monthly limit still renders its row in `/quota` (only the compact footer omits 0% windows). Malformed `used_ratio` (NaN/negative/non-numeric) is skipped rather than fabricating a `0%` row.
2. **Footer segment** (`colorizedSegment`, unchanged generic policy: shortest-period first, omit `0%`, at most 3 windows):
   - For the user's live account state (5h 3%, weekly 0%, both monthly ~21%): `[3%|21%|21%]` (session + both monthly windows; `Weekly` 0% omitted).
   - When weekly is also non-zero (e.g. 4% session, 10% weekly, 21% month total, 55% month code): `[4%|10%|21%]` (3-window cap shows 5h, weekly, monthly total; all four remain visible in `/quota`).
3. **Plan label**: `plan` is `null` because this live payload has no `user.membership.level`; header renders `Kimi` without a parenthesized tier. When an account's response includes `user.membership.level`, `planLabel` still renders e.g. `Kimi (Advanced)` as before.

---

## 4. Fix implemented (smallest clean change, SOLID primitives)

### 4.1 `plugins/bundled/provider-quota/fetchers/kimi.js`

- **`USAGES_WINDOWS` descriptor table** (`kimi.js:42-46`):
  - `{ key: "limit_5h", label: "Session (5h)", periodMs: FIVE_H_MS, sessionSummary: true }`
  - `{ key: "limit_month_total", label: "Monthly", periodMs: MONTH_MS, sessionSummary: false }`
  - `{ key: "limit_month_code", label: "Monthly code", periodMs: MONTH_MS, sessionSummary: false }`
  - Constants `FIVE_H_MS = 5*3600000`, `WEEK_MS = 7*86400000`, `MONTH_MS = 30*86400000` (`periodMs` feeds only the at-reset pace projection, same `30d` convention as `opencode.js` and `zai.js`).
- **`extractLimits(body)`** (`:68-95`): collects `limits[]` rows via `quota`/`windowMs`/`windowLabel`, calls `appendUsagesWindows(out, body.usages)`, appends `body.usage` (`Weekly`) when not a `sameQuotaList` duplicate, and returns `sortByPeriod(out)`.
- **`appendUsagesWindows`** (`:98-122`): maps descriptor rows; skips `limit_5h` when `hasPeriod(out, FIVE_H_MS)` already found a 5h window from `limits[]` (deduplication without discarding `limits[]`'s exact integer counts); skips null/non-object rows, invalid ratios, and `sameQuotaList` duplicates.
- **`ratioQuota(row)`** (`:128-137`): converts `used_ratio` (`0..1` numeric/string) to `{ used: raw*100, limit: 100, resetsAt: resetTimeOf(row) }` (same 100-point normalization idiom as `opencode.js`), rejecting `isNaN(raw) || raw < 0`; falls back to `quota(row)` for count-shaped rows.
- **`resetTimeOf(row)`** (`:185-187`): `row.resetTime || row.reset_time || row.reset_at || null` — shared by `quota()` and `ratioQuota()`.
- **`windowMs`** (`:190-219`): added `WEEK` (`d * WEEK_MS`, `:208`) and `MONTH` (`d * MONTH_MS`, `:211`) unit branches.

### 4.2 `plugins/bundled/provider-quota/plugin.js` and `plugin.yaml`

- `fetcherAliases` (`plugin.js:131-133`): Kimi branch now `ident.indexOf("kimicode") === 0 || ident === "kimiforcoding" || ident === "moonshot"` — covers `kimi-code`, `kimi-code-plan-cn`, `kimi-code-plan-global` while leaving Moonshot open-platform identities (`moonshotai`, `moonshotai-cn`) untouched.
- `plugin.yaml:3`: `version: 1.4.1`.

---

## 5. Secondary bug found and fixed during `-race` TUI filmstrip validation

Writing a real TUI Filmstrip test with the production plugin scheduler running exposed a pre-existing data race in `ProviderManager.Active()`.

### Root cause

- `ProviderManager.SetActive` (`provider/manager.go:180`) and `SetConfig` (`:123`) hold `pm.selMu` and call `applySelectionLocked` (`:82`), which writes `cfg.ActiveProvider` and `cfg.ActiveModel` **in place** on the shared config object.
- `ProviderManager.Active()` (pre-fix `provider/manager.go:143-160`) read `cfg.ActiveProvider` and called `resolveModelName` → `ResolveModelName` (`provider/manager_connect.go:81`) which reads `pm.cfg.Load().ActiveModel` — **none of which held `pm.selMu`**.
- Production path: the quota plugin's 60s scheduler timer calls `goa.config()` → `pluginConfigFor` → `sessionModelSelection` (`internal/app/models.go:125`) → `sessionProviderID` (`:26`) → `providerMgr.Active()` on a timer goroutine, concurrently with a user switching model/provider (`SetActive`) or a config hot reload (`SetConfig`).

### TDD and fix

- **Regression test (RED first)**: `TestProviderManagerActiveIsRaceFreeDuringConcurrentSetActive` in `provider/active_selection_concurrency_test.go`. Run on unfixed code:
  `go test -count=1 -race -timeout 60s ./provider -run TestProviderManagerActiveIsRaceFreeDuringConcurrentSetActive` → **FAIL** with `WARNING: DATA RACE` (captured in `/tmp/kimi_provider_race_red.log`), including write at `applySelectionLocked` (`provider/manager.go:85`) racing read at `resolveModelName` (`provider/manager_connect.go:81` from `Active` `provider/manager.go:158`), and write `manager.go:82` racing read `manager.go:151`.
- **Fix**: `ProviderManager.Active()` (`provider/manager.go:145-165`) acquires `pm.selMu.Lock()` / `defer pm.selMu.Unlock()` (`:152-153`) before reading `pm.cfg.Load()`, `cfg.ActiveProvider`, and `resolveModelName`. `selMu` comment updated to document this invariant.
- **Deadlock safety**: `selMu` is a non-reentrant `sync.Mutex`; its only lock sites are `SetConfig`, `SetActive`, `SessionSelection`, and now `Active()`. None of those call `Active()`, and `ResolveModelName`/`resolveModelName` do not lock `selMu` — verified by green `-race` suites including concurrent load. Complexity unchanged (0 new branches).

---

## 6. Test and validation evidence (criterion 4)

### 6.1 TDD RED (captured before implementing the fix)

Command:
```sh
go test -count=1 -timeout 120s ./plugins -run 'TestFetcherKimi_|TestQuota_Kimi'
```
(on unfixed `kimi.js` / `plugin.js`; full log `/tmp/kimi_monthly_red.log`)

New behavior-named regression tests in `plugins/quota_kimi_monthly_test.go` and their RED failures:
1. `TestFetcherKimi_ParsesUsagesMonthlyRatioWindows` — FAIL: `expected 4 distinct windows (5h, weekly, month total, month code), got 2` (`Session (5h)` and `Weekly` only).
2. `TestFetcherKimi_ParsesUsagesOnlyPayloadWithoutLegacyLimits` — FAIL: `expected 3 windows from usages-only payload, got 0`.
3. `TestFetcherKimi_SkipsMalformedUsagesRatioEntries` — passed on RED (0 windows) and kept green after fix.
4. `TestFetcherKimi_MonthAndWeekTimeUnitLabels` — FAIL: `first window = "Session", want Weekly label for TIME_UNIT_WEEK` (`periodMs: null` for both).
5. `TestQuota_KimiMonthlyWindowsRenderInCommandAndFooterSegment` — FAIL: `/quota missing monthly rows` (table showed only `Session (5h)` and `Weekly`).
6. `TestQuota_KimiLiveRatiosShownInCommandAndSegment` — FAIL: `/quota missing monthly rows for live payload` (exact live-shaped fixture showed `Session (5h)` 3% + `Weekly` 0% only).
7. `TestQuota_KimiProviderIdentitiesBindToUsagesEndpoint` — FAIL across all 6 subtests (`kimi`, `kimi-code` without `provider`, `moonshot`, `kimi-for-coding` lacked monthly rows; `kimi-code-plan-global` additionally rendered `_Quota tracking is not supported...` and `(no provider quota APIs configured)`).

Provider race RED (`-race`): `TestProviderManagerActiveIsRaceFreeDuringConcurrentSetActive` failed on unfixed `provider/manager.go` with `DATA RACE` (`/tmp/kimi_provider_race_red.log`), plus the race trace reproduced in the filmstrip run.

### 6.2 GREEN (after fix, all with `-race`)

| Command | Result |
| --- | --- |
| `go test -count=1 -race -cover -timeout 300s ./plugins ./provider` | `ok github.com/pijalu/goa/plugins` (`25.569s`, coverage `79.8%`) / `ok github.com/pijalu/goa/provider` (`2.920s` / `2.787s` across runs, coverage `84.6%`) — exit 0 (`/tmp/kimi_plugins_provider_final.log`) |
| `go test -count=1 -race -timeout 300s ./internal/app` (full package, includes all filmstrip tests) | `ok github.com/pijalu/goa/internal/app` (`51.399s`) — exit 0 (`/tmp/kimi_internal_app_final.log`) |

### 6.3 Filmstrip / actual terminal output verification (`bugs.md` guideline 5)

`TestQuotaPlugin_KimiMonthlyLimitsInTUI_Filmstrip` (`internal/app/plugins_quota_filmstrip_test.go`) loads the **real embedded** `provider-quota` plugin via `loadEnabledPlugins` + `MaterializeBundled` into `t.TempDir()`, serves Kimi's live payload shape from a local `httptest.NewServer` on `127.0.0.1` (asserts `GET /coding/v1/usages` and `Authorization: Bearer <fake test key>`; closed via `t.Cleanup`), dispatches `/quota` via `handleSlashCommand`, pumps app events on the engine loop, and captures `tui.Filmstrip`.

Command:
```sh
go test -count=1 -race -timeout 120s -v ./internal/app -run 'TestQuotaPlugin_KimiMonthlyLimitsInTUI_Filmstrip'
```
Result: `PASS` (`0.07s`, `-race` clean; log `/tmp/kimi_filmstrip_transcript_final.log`).

Visible terminal frame (`ChatViewport` + `Footer` DOM node) from the captured filmstrip:

```text
╭──────────────────────────────────────────────────────────────────────────────────────────────────╮
│ │ /quota                                                                                         │
╰──────────────────────────────────────────────────────────────────────────────────────────────────╯
╭──────────────────────────────────────────────────────────────────────────────────────────────────╮
│ ## Session Usage (current)                                                                       │
│ ┌─────────────┬──────┬───────┬────────┐                                                          │
│ │ Model       │ Msgs │ Input │ Output │                                                          │
│ ├─────────────┼──────┼───────┼────────┤                                                          │
│ │ (kimi-code) │ 0    │ 0     │ 0      │                                                          │
│ └─────────────┴──────┴───────┴────────┘                                                          │
│ ## Provider Quotas                                                                               │
│ ┌───────────┬─────────────┬─────────────┬──────────┬───────────┬───────────────────────────────┐ │
│ │ Provider  │ Window      │ Usage       │ At reset │ Resets in │ Status                        │ │
│ │ Kimi      │ Session     │ ░░░░░░░░ 3% │ 15%      │ +3h 59m   │ plenty of room                │ │
│ │           │ (5h)        │             │          │           │                               │ │
│ │ Kimi      │ Weekly      │ ░░░░░░░░ 0% │ 0%       │ ...       │ plenty of room                │ │
│ │ Kimi      │ Monthly     │ ██░░░░░░    │ 21%      │ ...       │ plenty of room                │ │
│ │           │             │ 21%         │          │           │                               │ │
│ │ Kimi      │ Monthly     │ ████░░░░    │ 55%      │ ...       │ plenty of room                │ │
│ │           │ code        │ 55%         │          │           │                               │ │
│ └───────────┴─────────────┴─────────────┴──────────┴───────────┴───────────────────────────────┘ │
╰──────────────────────────────────────────────────────────────────────────────────────────────────╯
                                                                             no-model • [3%|21%|55%]
```
(`...` replaces only the long `+26319d ...` countdown cells in the `2099` fixture timestamps; multi-line cells are TUI markdown table word-wrapping at 100 columns.)

### 6.4 Replay of actual captured live wire bytes (offline, no second network call)

Ran the fixed `fetchers/kimi.js` under goja with `goa.http.fetch` returning the saved real response body from `/tmp/kimi_usages_live_raw.json`. Mapped output:

```text
Session (5h)    | used=3/100    | pct=3%  | resetsAt=2026-12-27T10:41:33.862985Z | periodMs=18000000
Weekly          | used=0/100    | pct=0%  | resetsAt=2027-01-01T07:41:33.862985Z | periodMs=604800000
Monthly         | used=20.9/100 | pct=21% | resetsAt=2027-01-18T00:00:00Z        | periodMs=2592000000
Monthly code    | used=20.5/100 | pct=21% | resetsAt=2027-01-18T00:00:00Z        | periodMs=2592000000
```
Exactly one `Session (5h)` window (deduplicated `limit_5h`), exact monthly `reset_time` preserved, and both monthly limits surfaced at 20.9% / 20.5% (`21%` integer display).

### 6.5 Code quality gates

Run separately (per `bugs.md` guideline 6):

- `go vet ./...` → **exit 0**, no output (`/tmp/kimi_vet_final.log`).
- `staticcheck ./plugins ./provider ./internal/app` (all packages touched by this change) → **exit 0**, no output.
- `staticcheck ./...` → exit 1 with **11 pre-existing findings in unrelated files at `HEAD` (`8d7b5e42`)**, none in any file touched by this change (`/tmp/kimi_staticcheck_all_final.log`):
  - `core/sessionstore_meta_test.go:18:6` (`writeSessionJSONL` unused U1000), `:33:6` (`jsonStringForTest` unused U1000)
  - `internal/webui/chat/actions_test.go` lines `306`, `313`, `322`, `328`, `1802` (`SA1012` nil `Context`)
  - `internal/webui/chat/broker_policy.go:467` (`buildInteractionResolvedOp` unused U1000)
  - `internal/webui/chat/transport_test_helpers_test.go:37` (`closeSeen` unused U1000)
  - `internal/webui/chat/transport_ws_sse_test.go:151` (`once` unused U1000)
  - `internal/webui/chat_phase3_test.go:1356` (`S1017` `strings.TrimPrefix`)
  These belong to the Phase 1–6 native chat commits already at `HEAD` (`8d7b5e42`); left untouched to keep this fix scoped. **0 new staticcheck findings introduced.**
- `gocognit -over 15` and `gocyclo -over 12`:
  - All new/touched Go files (`plugins/quota_kimi_monthly_test.go`, `provider/active_selection_concurrency_test.go`, `internal/app/plugins_quota_filmstrip_test.go`, `provider/manager.go`): **0 findings** (`0` functions over 15 cognitive / 12 cyclomatic). Two initial nested-closure test drafts exceeded thresholds (`23`/`19` cognitive, `21` cyclomatic) and were refactored into small top-level helpers before committing so 0 new findings remain.
  - Changed logic lives in JS (not analyzed by Go tools) and uses small single-purpose functions (`extractLimits`, `appendUsagesWindows`, `ratioQuota`, `resetTimeOf`, `hasPeriod`, `sortByPeriod`).
  - Pre-existing repo-wide `gocognit -over 15 .` (98 lines) / `gocyclo -over 12 .` (94 lines) findings are unchanged (no pre-existing tracked `.go` file modified; `Active()` complexity unchanged).

### 6.6 `bugs.md` lifecycle (`bugs.md` guideline compliance)

1. Logged both bugs with detailed fix plans (test approach + validation steps) under `bugs.md` `# To fix`.
2. Executed and validated both plans (including filmstrip terminal validation per guideline 5).
3. Moved both closed items to `docs/archive/`:
   - `docs/archive/bugs.2026-12-27-kimi-monthly-quota.md`
   - `docs/archive/bugs.2026-12-27-provider-active-selection-race.md`
4. Restored `bugs.md` to byte-identical `HEAD` content: guidelines only, `# To fix` empty. No unrelated `bugs.md` entries existed at session start and none were touched.

---

## 7. Additional observations and recommendations (non-blocking)

1. **Coexisting `kimi` (Moonshot open platform) + `kimi-code` configs**: as traced in §1.3, `providerConfigFor("kimi")` (`plugin.js:75`) short-circuits on `providers["kimi"]` before identity matching. If a user configures both a Moonshot open-platform key (`api.moonshot.cn/v1`) and a Kimi for Coding subscription (`kimi-code`), `kimi-code`'s active footer/`/quota` could fetch Moonshot platform's `/v1/usages` instead. Not triggered on this user's machine (no Moonshot platform provider configured), and changing generic `providerConfigFor` multi-match semantics affects other multi-alias fetchers (`zai`/`codex`/`opencode`), so it is documented here rather than mixed into this fix. Recommended follow-up: when `activeProvider` (or `fetcherIdForProvider`) maps to fetcher `kimi` via a specific config entry, resolve that config entry's `id` for `sessionContext` instead of re-matching by fetcher id `"kimi"`.
2. **Duplicate-looking `21%|21%` in compact footer when monthly ratios round to the same integer**: the footer segment is positional percentages without labels (`[3%|21%|21%]` for the exact live ratios). That matches `colorizedSegment`'s existing convention for any provider with two windows at the same percentage, and `/quota` labels them distinctly (`Monthly` vs `Monthly code`). Left generic footer code unchanged to avoid cross-provider regressions. Optional future enhancement: a segment hover/detail tooltip or compacting duplicate adjacent monthly percentages when equal.
3. **Missing plan label in live response**: `user.membership.level` was absent from the live `/usages` body, so `/quota` shows `Kimi` without a tier suffix. Goa does not invent a plan tier. If Kimi exposes membership level on another read-only metadata field/header later, `planLabel` can be extended separately.
4. **Endpoint URL assumptions**: `kimi.js` appends `/usages` to `baseUrl || endpoint`. Users pointing `endpoint` at a full `.../chat/completions` URL would produce `.../chat/completions/usages` — not the case for Kimi presets (`.../coding/v1`) or the user's config, noted only as config hygiene.
5. **To see the fix in a running Goa installation**: rebuild `goa` (`go build ./cmd/goa`) so `go:embed` includes `provider-quota@1.4.1`, then restart. On startup `MaterializeBundled` materializes `~/.goa/plugins/bundled/provider-quota@1.4.1` and `pruneBundledVersions` deletes the stale `provider-quota@1.4.0` directory. Run `/quota:refresh` (or `Ctrl+Shift+Q`) to fetch fresh quotas immediately.

## 8. Security and environment hygiene notes

- **Secrets**: real Kimi `api_key` was read only into process memory for the single authorized `GET` and into a header variable; it was never printed, logged, or written to any file. All test fixtures use synthetic strings (`sk-kimi-x`, `sk-kimi-test`, `sk-kimi-filmstrip-test`, etc.). Staged diff scanned for token-like patterns before commit.
- **No external writes**: zero `POST`/mutating calls to any external endpoint — only the single read-only `GET` to `https://api.kimi.com/coding/v1/usages`.
- **Servers / processes**: no `goa server`, browser, or background process was started. All filmstrip tests used `httptest` on `127.0.0.1` closed via `t.Cleanup` and in-memory `uiScenario` TUI engines (no PTYs or Chrome instances). Verified no leftover `goa` test servers running.
- **Disk space**: `internal/app` test compilation initially failed with `no space left on device` because `~/Library/Caches/go-build` had grown to **59 GB** (only 189 MB free on `/`). Ran `go clean -cache -testcache` (Go's rebuildable build/test cache only — no source, user, or agent files removed), reclaiming ~60 GB. Untracked `bugs-mcp.md` and `tmpdocdump/` were left untouched and unstaged, as required.
