#!/usr/bin/env bash
# imagegen_probe.sh — validate image generation against the provider config you
# already have, without the generate_image tool being implemented.
#
# Free by default: lists the host's image models and their real per-image price.
# Generation costs money, so it is opt-in via GOA_IMAGE_SPEND=1.
#
# Usage:
#   e2e/imagegen_probe.sh                    # free: discovery + pricing
#   GOA_IMAGE_SPEND=1 e2e/imagegen_probe.sh  # + one real generation
#
# Env:
#   GOA_IMAGE_ENDPOINT   default https://openrouter.ai/api/v1 (from config)
#   GOA_IMAGE_API_KEY    default: key of the matching provider in ~/.goa/config.yaml
#   GOA_IMAGE_MODEL      default recraft/recraft-v4.1-flash-v2 (cheapest verified)
#   GOA_IMAGE_MAX_USD    default 0.05 — refuse to generate above this price
#
# Exit: 0 pass, 1 fail, 2 usage/missing credential.
set -uo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
# Isolate the probe's results from a real e2e run (lib.sh would otherwise append
# to /tmp/goa-e2e/last/results.tsv).
E2E_ROOT="${E2E_ROOT:-/tmp/goa-e2e/imagegen-probe}"
# shellcheck source=e2e/lib.sh
source "$HERE/lib.sh"

CONFIG="${GOA_CONFIG:-$HOME/.goa/config.yaml}"
ENDPOINT="${GOA_IMAGE_ENDPOINT:-https://openrouter.ai/api/v1}"
MODEL="${GOA_IMAGE_MODEL:-recraft/recraft-v4.1-flash-v2}"
MAX_USD="${GOA_IMAGE_MAX_USD:-0.05}"

# --- credential ---------------------------------------------------------------
# GOA_IMAGE_API_KEY wins; otherwise take the api_key of the provider whose
# endpoint matches, so this script validates the user's existing config rather
# than a parallel one.
if [[ -z "${GOA_IMAGE_API_KEY:-}" ]]; then
  if [[ ! -f "$CONFIG" ]]; then
    fail "no GOA_IMAGE_API_KEY and no config at $CONFIG"
    exit 2
  fi
  GOA_IMAGE_API_KEY="$(python3 - "$CONFIG" "$ENDPOINT" <<'PY'
import re, sys, urllib.parse
path, want = sys.argv[1], sys.argv[2]
want_host = urllib.parse.urlsplit(want).hostname or want
cur, key, host_ok = None, None, False
def flush():
    global key
    if host_ok and cur and cur.get("api_key"):
        key = cur["api_key"]
for line in open(path):
    s = line.strip()
    if s.startswith("- id:"):
        flush()
        cur, host_ok = {"id": s.split(":", 1)[1].strip()}, False
        continue
    if cur is None:
        continue
    for f in ("endpoint", "base_url", "api_key"):
        if s.startswith(f + ":"):
            cur[f] = s.split(":", 1)[1].strip().strip('"').strip("'")
    ep = cur.get("endpoint") or cur.get("base_url") or ""
    if ep and want_host and want_host in ep:
        host_ok = True
flush()
print(key or "")
PY
)"
fi
if [[ -z "${GOA_IMAGE_API_KEY:-}" ]]; then
  fail "no API key for $ENDPOINT (set GOA_IMAGE_API_KEY or configure that provider in $CONFIG)"
  exit 2
fi
AUTH=(-H "Authorization: Bearer $GOA_IMAGE_API_KEY")

# Heredocs occupy stdin, so payloads are handed to python as files.
TMPDIR_PROBE="$(mktemp -d)"
trap 'rm -rf "$TMPDIR_PROBE"' EXIT

# --- 1. discovery (free) ------------------------------------------------------
log "image models: GET $ENDPOINT/images/models"
models_file="$TMPDIR_PROBE/models.json"
curl -sS -m 30 "${AUTH[@]}" "$ENDPOINT/images/models" -o "$models_file" || {
  fail "image models request failed"; exit 1; }
count="$(python3 -c 'import json,sys; print(len(json.load(open(sys.argv[1])).get("data") or []))' "$models_file" 2>/dev/null || echo 0)"
if [[ "$count" == "0" || -z "$count" ]]; then
  fail "host advertises no image models — generate_image would be gated off"
  exit 1
fi
pass "host advertises $count image models"

# --- 2. pricing (free, bounded) ----------------------------------------------
# Per-image price lives on the per-model endpoints route; sample the models that
# matter and rank them so the allowlist can be written with real numbers.
log "pricing: GET $ENDPOINT/images/models/{id}/endpoints (sampled)"
priced="$(python3 - "$ENDPOINT" "$GOA_IMAGE_API_KEY" "$MODEL" "$models_file" <<'PY'
import json, sys, urllib.request
endpoint, key, focus, path = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4]
ids = [m["id"] for m in (json.load(open(path)).get("data") or [])]
# Always price the focus model, then a bounded sample of the rest.
sample = [focus] + [i for i in ids if i != focus][:9]
rows = []
for mid in sample:
    try:
        req = urllib.request.Request(f"{endpoint}/images/models/{mid}/endpoints",
                                     headers={"Authorization": f"Bearer {key}"})
        with urllib.request.urlopen(req, timeout=20) as r:
            d = json.load(r)
    except Exception:
        continue
    best = None
    for ep in (d.get("endpoints") or []):
        for p in (ep.get("pricing") or []):
            if p.get("billable") == "output_image" and p.get("unit") == "image":
                c = p.get("cost_usd")
                if c is not None and (best is None or c < best):
                    best = c
    if best is not None:
        rows.append((best, mid))
rows.sort()
for c, mid in rows:
    print(f"{c}\t{mid}")
PY
)"
if [[ -z "$priced" ]]; then
  note "no per-image pricing published; skipping cost gate"
else
  while IFS=$'\t' read -r cost mid; do
    printf '    $%-8s %s\n' "$cost" "$mid"
  done <<<"$priced"
  focus_price="$(awk -F'\t' -v m="$MODEL" '$2==m {print $1}' <<<"$priced")"
  if [[ -z "$focus_price" ]]; then
    note "$MODEL has no per-image price (priced per megapixel/token) — spend gate inconclusive"
    focus_price="0"
  fi
  if python3 -c "import sys; sys.exit(0 if float('$focus_price') <= float('$MAX_USD') else 1)"; then
    pass "$MODEL at \$$focus_price/image is within the \$$MAX_USD cap"
  else
    fail "$MODEL at \$$focus_price/image exceeds the \$$MAX_USD cap (raise GOA_IMAGE_MAX_USD)"
    [[ "${GOA_IMAGE_SPEND:-0}" == "1" ]] && exit 1
  fi
fi

# --- 3. generation (paid, opt-in) --------------------------------------------
if [[ "${GOA_IMAGE_SPEND:-0}" != "1" ]]; then
  note "skipping generation (set GOA_IMAGE_SPEND=1 to spend on one image)"
  record "imagegen_probe" PASS "discovery + pricing ($count models)"
  exit 0
fi

log "generate: POST $ENDPOINT/images model=$MODEL (this spends money)"
rc=0
body="$(python3 - "$MODEL" <<'PY'
import json, sys
print(json.dumps({"model": sys.argv[1], "prompt": "a flat red square on white, no text", "n": 1}))
PY
)"
resp_file="$TMPDIR_PROBE/gen.json"
curl -sS -m 240 "${AUTH[@]}" -H 'Content-Type: application/json' -d "$body" "$ENDPOINT/images" -o "$resp_file" || {
  fail "generation request failed"; exit 1; }

python3 - "$resp_file" <<'PY' || rc=$?
import base64, json, sys, urllib.request

d = json.load(open(sys.argv[1]))
err = d.get("error") if isinstance(d, dict) else None
if err:
    code = err.get("code")
    msg = (err.get("message") or "").strip()
    # 402/403 with a key-limit message: the credential is valid but capped.
    limited = code in (402, 403) and any(
        k in msg.lower() for k in ("limit exceeded", "quota", "credit", "insufficient"))
    print(f"    provider error code={code}: {msg[:200]}")
    sys.exit(3 if limited else 1)
items = d.get("data") or []
if not items:
    print("no images in response:", json.dumps(d)[:300], file=sys.stderr)
    sys.exit(1)
item = items[0]
raw = None
if item.get("b64_json"):
    raw = base64.b64decode(item["b64_json"])
elif item.get("url"):
    with urllib.request.urlopen(item["url"], timeout=120) as r:
        raw = r.read()
if not raw:
    print("neither b64_json nor url in data[0]", file=sys.stderr)
    sys.exit(1)
magic = raw[:4]
ok = magic.startswith(b"\x89PNG") or magic.startswith(b"\xff\xd8\xff") or raw[:4] == b"RIFF"
print(f"    bytes={len(raw)} magic={magic!r} media_type={item.get('media_type')}")
cost = ((d.get("usage") or {}).get("cost"))
if cost is not None:
    print(f"    usage.cost=${cost}")
sys.exit(0 if ok else 1)
PY
if [[ $rc -eq 3 ]]; then
  fail "generation refused: the API key is spend-capped (raise its limit to run the paid tier)"
  record "imagegen_probe" FAIL "key spend limit blocks generation"
  exit 3
fi
if [[ $rc -ne 0 ]]; then
  fail "generation returned no decodable image"
  record "imagegen_probe" FAIL "generation (no image)"
  exit 1
fi
pass "generated image decoded (PNG/JPEG magic verified)"
record "imagegen_probe" PASS "discovery + pricing + one generation ($MODEL)"
