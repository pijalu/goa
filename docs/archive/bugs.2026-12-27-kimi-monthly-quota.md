# Archived bug — Kimi monthly limit missing from /quota and footer quota segment

- Logged in `bugs.md` `# To fix`: 2026-12-27
- Closed & moved to `docs/archive/` (`bugs.md` guideline 4): 2026-12-27
- Full review report and fix plan: [`docs/kimi-monthly-quota-review.2026-12-26.md`](../kimi-monthly-quota-review.2026-12-26.md) (kept at that path as the canonical review/fix plan document)

## Observed behavior

Kimi (Kimi for Coding, provider `kimi-code` / `https://api.kimi.com/coding/v1`) shows a monthly limit (two monthly windows on the account: monthly total and monthly code), but Goa's `/quota` rendered only `Session (5h)` and `Weekly`, and the footer quota segment never showed monthly usage.

## Root cause

Live read-only `GET https://api.kimi.com/coding/v1/usages` (HTTP 200, user key from `~/.goa/config.yaml`, key never printed) confirmed Kimi's API **does** expose the monthly limits — under a top-level `usages` map:
`usages.limit_month_total.used_ratio = 0.209`, `usages.limit_month_code.used_ratio = 0.205` (`reset_time: "2027-01-18T00:00:00Z"`), plus `usages.limit_5h.used_ratio = 0.0323`.

Pre-fix `plugins/bundled/provider-quota/fetchers/kimi.js` `extractLimits` (`HEAD` lines 46–77) only mapped `body.limits` and `body.usage`; `body.usages` was completely ignored. Neither `plugin.js` `/quota` row rendering (`appendProviderRows`/`renderLimitRow`) nor its label formatter dropped monthly labels — the monthly windows never existed in `entry.limits`.

Secondary binding gap: `fetcherAliases` (`plugin.js` pre-fix line 132) matched only `kimicode`, `kimiforcoding`, `moonshot`, so models.dev preset ids `kimi-code-plan-cn` and `kimi-code-plan-global` did not bind to the `kimi` fetcher.

## Fix executed

- `plugins/bundled/provider-quota/fetchers/kimi.js`:
  - `USAGES_WINDOWS` descriptor table mapping `limit_5h` → `Session (5h)` (5h period), `limit_month_total` → `Monthly` (~30d period), `limit_month_code` → `Monthly code` (~30d period).
  - `ratioQuota` normalizes `used_ratio` onto a 100-point `used/limit` scale (skips non-finite/negative ratios) and reads `reset_time` via `resetTimeOf` (also added to `quota` and supporting `resetTime`/`reset_time`/`reset_at`).
  - `limit_5h` is skipped when `limits[]` already reported a 5h window (`hasPeriod`), preventing duplicate session rows.
  - `sortByPeriod` orders all emitted windows shortest-period first with deterministic insertion-order tie-break (so `Monthly` stays before `Monthly code`).
  - `windowMs` supports `TIME_UNIT_WEEK` and `TIME_UNIT_MONTH`.
- `plugins/bundled/provider-quota/plugin.js`: `fetcherAliases` matches `ident.indexOf("kimicode") === 0` (covers `kimi-code`, `kimi-code-plan-cn`, `kimi-code-plan-global`) alongside existing `kimiforcoding` and `moonshot`.
- `plugins/bundled/provider-quota/plugin.yaml`: version bumped `1.4.0` → `1.4.1` (`MaterializeBundled` re-materializes and `pruneBundledVersions` removes stale `@1.4.0` dir).

## Test approach and validation evidence

1. **TDD RED before fix** — `go test -count=1 -timeout 120s ./plugins -run 'TestFetcherKimi_|TestQuota_Kimi'` on unfixed code (`/tmp/kimi_monthly_red.log`): 6 new tests failed, including `TestFetcherKimi_ParsesUsagesMonthlyRatioWindows` (`expected 4 distinct windows ... got 2`), `TestQuota_KimiMonthlyWindowsRenderInCommandAndFooterSegment`, `TestQuota_KimiLiveRatiosShownInCommandAndSegment` (`/quota` showed only `Session (5h)` 3% and `Weekly` 0%), and `TestQuota_KimiProviderIdentitiesBindToUsagesEndpoint` (monthly rows missing for all identities; `kimi-code-plan-global` completely unsupported).
2. **GREEN**:
   - `go test -count=1 -race -cover -timeout 300s ./plugins` → `ok github.com/pijalu/goa/plugins` (coverage 79.8%).
   - `go test -count=1 -race -timeout 300s ./internal/app` → `ok github.com/pijalu/goa/internal/app` (51.4s).
3. **Actual terminal / filmstrip verification (`bugs.md` guideline 5)** — `TestQuotaPlugin_KimiMonthlyLimitsInTUI_Filmstrip` (`internal/app/plugins_quota_filmstrip_test.go`) loads the real embedded `provider-quota` plugin through the production load path, queries a local `127.0.0.1` `httptest` server (no external traffic, fake test key, closed via `t.Cleanup`), dispatches `/quota` through `handleSlashCommand`, pushes footer segments on the engine loop, and captures `tui.Filmstrip`. Visible frame verified `Monthly` (`21%`) and `Monthly code` (`55%`) rows and footer `no-model • [3%|21%|55%]`. Passed with `-race` (0.07s).
4. **Live wire-bytes verification (offline replay, zero extra network calls)** — fixed `fetchers/kimi.js` run under goja against the saved real live response body produced:
   - `Session (5h)` used=3/100 (3%)
   - `Weekly` used=0/100 (0%)
   - `Monthly` used=20.9/100 (21%, reset `2027-01-18T00:00:00Z`)
   - `Monthly code` used=20.5/100 (21%, reset `2027-01-18T00:00:00Z`)
5. **Quality gates** — `go vet ./...` exit 0; `staticcheck ./plugins ./provider ./internal/app` exit 0; `gocognit -over 15` and `gocyclo -over 12` on all touched/new Go files → 0 new findings. Repo-wide `staticcheck ./...` reports 11 pre-existing warnings in unrelated files (`core/sessionstore_meta_test.go`, `internal/webui/*` at HEAD `8d7b5e42`, none touched by this fix).
