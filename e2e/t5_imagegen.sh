#!/usr/bin/env bash
# T5 — Image generation: the shipped generate_image tool, end to end.
#
# The chat model is the deterministic mock LLM, not a local model: what this
# scenario validates is the path *below* the model — schema withholding + the
# `tool` proxy, the
# capability gate, the model-set resolution, the codec, the wire, the file and
# the result text. A scripted mock makes that reproducible and free, and it
# keeps the point of the design visible: the chat model only asks, the provider
# draws.
#
# The image provider comes from the REAL home config (the credential lives
# there), so this refuses to run on a machine without one and says which config
# line to add instead of blaming the tool. A Codex/ChatGPT login costs nothing
# per image, which is why it is the recommended setup; a paid provider requires
# GOA_IMAGE_E2E=1.
#
# Env:
#   GOA_IMAGE_E2E=1        allow spending on a paid image provider
#   GOA_IMAGE_E2E_MODEL    pin the model ref (default: the set's default)
#   GOA_IMAGE_E2E_TIMEOUT  generation budget (default 5m)
#
# Exit: 0 pass, 1 fail.
source "$(dirname "$0")/lib.sh"

fails=0
TIMEOUT="${GOA_IMAGE_E2E_TIMEOUT:-5m}"
MARKER="T5-IMAGE-GEN-SCENARIO"
DIR="$E2E_ROOT/t5"
PROJ="$DIR/proj"
LOG="$DIR/headless.log"
mkdir -p "$PROJ/.goa" "$DIR"

# ---------- the image provider, taken from the real home config ----------
# Only a provider that declares an image `api:` or is a known image host counts;
# the chat providers in the home config are irrelevant to this scenario. The
# detector is a file rather than a heredoc piped into `read`, because a quoted
# heredoc inside a process substitution cannot carry the quotes a YAML reader
# needs without breaking bash's own parsing.
cat > "$DIR/detect_image_provider.py" <<'PY'
import re, sys, pathlib

# A deliberately small YAML reader: the home config is a list-of-maps under
# `providers:` and `models:`, which is all this needs. PyYAML is not a
# dependency of the e2e suite, and requiring it would turn "no image provider"
# into "module not found".
try:
    lines = pathlib.Path(sys.argv[1]).read_text().splitlines()
except OSError:
    print("")
    sys.exit(0)

QUOTES = chr(34) + chr(39)


def unquote(value):
    return value.strip().strip(QUOTES)


section, records, cur = "", {}, None
for line in lines:
    if line and not line[0].isspace():
        m = re.match(r"([A-Za-z_]+):", line)
        section = m.group(1) if m else ""
        cur = None
        continue
    if section not in ("providers", "models"):
        continue
    m = re.match(r"\s+-\s+([A-Za-z_]+):\s*(.*)$", line)
    if m:
        cur = {m.group(1): unquote(m.group(2))}
        records.setdefault(section, []).append(cur)
        continue
    m = re.match(r"\s+([A-Za-z_]+):\s*(.*)$", line)
    if m and cur is not None:
        cur.setdefault(m.group(1), unquote(m.group(2)))

providers = records.get("providers", [])
models = records.get("models", [])

# A Codex/ChatGPT account renders with its own chat model, so it is free per
# image and needs no image model named.
for p in providers:
    pid = p.get("id", "")
    endpoint = p.get("endpoint") or p.get("base_url") or ""
    if pid == "openai-codex" or "chatgpt.com" in endpoint:
        ids = [m.get("id") for m in models if m.get("provider") == pid and m.get("id")]
        if ids:
            print(pid, "%s/%s" % (pid, ids[0]), "1")
            sys.exit(0)

image_apis = {"openai-images", "openrouter-images", "openrouter-chat-images",
              "google-images", "google-imagen", "openai-responses-images"}
for p in providers:
    if (p.get("api") or "") in image_apis:
        print(p.get("id", ""), "-", "0")
        sys.exit(0)
print("-")
PY

DETECTED=$(python3 "$DIR/detect_image_provider.py" "${GOA_CONFIG:-$HOME/.goa/config.yaml}")
IMAGE_PROVIDER=$(printf '%s' "$DETECTED" | cut -d' ' -f1)
IMAGE_MODEL=$(printf '%s' "$DETECTED" | cut -d' ' -f2)
FREE_IMAGE=$(printf '%s' "$DETECTED" | cut -d' ' -f3)
if [ "$IMAGE_MODEL" = "-" ]; then IMAGE_MODEL=""; fi

log "building goa"
(cd "$(dirname "$0")/.." && go build -o "$GOA_BIN" ./cmd/goa/)

trap 'stop_mock_llm' EXIT

if [ -z "${IMAGE_PROVIDER// /}" ]; then
  note "no image-capable provider in ${GOA_CONFIG:-$HOME/.goa/config.yaml} — skipping"
  record T5 SKIP "no image-capable provider configured"
  exit 0
fi

if [ "$FREE_IMAGE" != "1" ] && [ "${GOA_IMAGE_E2E:-0}" != "1" ]; then
  note "provider '$IMAGE_PROVIDER' bills per image; set GOA_IMAGE_E2E=1 to allow the spend"
  record T5 SKIP "paid provider; GOA_IMAGE_E2E=1 not set"
  exit 0
fi
log "image provider: $IMAGE_PROVIDER ${IMAGE_MODEL:+($IMAGE_MODEL)} free=$FREE_IMAGE"

# ---------- hermetic chat provider: the mock, scripted ----------
MODEL_JSON=""
MODELS_LINE=""
if [ -n "${IMAGE_MODEL// /}" ]; then
  REF="${GOA_IMAGE_E2E_MODEL:-$IMAGE_MODEL}"
  MODEL_JSON="\"model\": \"$REF\","
  MODELS_LINE="models: [\"$REF\"]"
fi
cat > "$DIR/mock-script.json" <<JSON
{"rules": [
  {"match": "$MARKER", "tool_once": true,
   "tool": {"id": "call_t5_search", "name": "tool", "args": {"operation": "search", "query": "select:generate_image"}}},
  {"match": "$MARKER", "tool_once": true,
   "tool": {"id": "call_t5_exec", "name": "tool", "args": {"operation": "exec", "name": "generate_image", "args": {$MODEL_JSON
            "prompt": "a small red square centred on a plain white background",
            "path": "generated-images/t5.png"}}}},
  {"match": "$MARKER", "reply": "T5 image scenario complete."}
]}
JSON
MOCK_SCRIPT="$DIR/mock-script.json" start_mock_llm "$DIR/mock-llm.log"

cat > "$PROJ/.goa/config.yaml" <<YAML
active_provider: mock-chat
active_model: mock
providers:
  - id: mock-chat
    name: Mock chat (scripted)
    endpoint: $MOCK_LLM_URL
    preferred: true
models:
  - id: mock
    name: mock
    provider: mock-chat
    model: mock
memory:
  enabled: false
telegram:
  enabled: false
mode:
  default:
    major: coder
  defaults:
    coder: yolo
execution:
  mode: yolo
thinking_levels:
  default: off
  main_agent: off
tools:
  image_generation:
    enabled: true
    $MODELS_LINE
    output_dir: generated-images
YAML

# ---------- run ----------
# The scenario must start from a CLEAN artifact: with a file left over from an
# earlier run the tool correctly refuses with `file_exists`, and T5.3/T5.4 would
# then pass on stale bytes instead of on what this run wrote.
IMG="$PROJ/generated-images/t5.png"
if [ -e "$IMG" ]; then
  note "clearing stale artifact t5.png from a previous run"
  rm -f "$IMG"
fi
if [ -e "$IMG" ]; then
  fail "T5.0 could not clear $IMG"; record T5 FAIL "stale artifact not removable"; exit 1
fi

log "T5 run: scripted tool search -> tool exec generate_image (timeout $TIMEOUT)"
( cd "$PROJ" && "$GOA_BIN" --prompt "$MARKER: use the tools to make one image." \
    --yes --timeout "$TIMEOUT" --no-memory --no-plugins --plain ) > "$LOG" 2>&1 || true

# 1. the withheld schema was actually retrievable through the proxy's search
if grep -qE "^-- tool call tool id=" "$LOG" && grep -q '"generate_image"' "$LOG"; then
  pass "T5.1 generate_image schema returned by tool search"
else
  fail "T5.1 no tool search returning the generate_image schema"; fails=$((fails+1))
fi

# 2. the tool itself ran through the proxy (a real call, not model prose).
#    Non-delta tool-call lines are projected to the inner name, so a search-only
#    turn (`-- tool call tool ...`) must never satisfy this assertion.
if grep -qE "^-- tool call generate_image id=" "$LOG"; then
  pass "T5.2 generate_image was invoked through the proxy"
else
  fail "T5.2 no generate_image call (see $LOG)"; fails=$((fails+1))
fi

if [ -f "$IMG" ]; then
  pass "T5.3 image written at the requested path ($(wc -c < "$IMG" | tr -d ' ') B)"
else
  fail "T5.3 $IMG was not created"; fails=$((fails+1))
fi

if [ -f "$IMG" ] && python3 - "$IMG" <<'PY'
import sys, struct
data = open(sys.argv[1], 'rb').read()
if data[:8] == b'\x89PNG\r\n\x1a\n':
    w, h = struct.unpack('>II', data[16:24])
    sys.exit(0 if w > 0 and h > 0 else 1)
if data[:2] == b'\xff\xd8':
    sys.exit(0)
if data[:4] == b'RIFF' and data[8:12] == b'WEBP':
    sys.exit(0)
sys.exit(1)
PY
then
  pass "T5.4 the bytes are a decodable image with real dimensions"
else
  fail "T5.4 the file is not a decodable PNG/JPEG/WebP"; fails=$((fails+1))
fi

# 3. the result text carries the path and no retry happened (at-most-once billing)
if grep -q "Saved:" "$LOG" && grep -qiE "Generated [0-9]+ image" "$LOG"; then
  pass "T5.5 result text reports the saved path and the image count"
else
  fail "T5.5 result text missing 'Saved:'/'Generated N image'"; fails=$((fails+1))
fi

GEN_CALLS="$(grep -cE "^-- tool call generate_image id=" "$LOG" || true)"
if grep -qiE "retrying image|retry [0-9]+/[0-9]+" "$LOG" || [ "$GEN_CALLS" != "1" ]; then
  fail "T5.6 image call count/retries wrong (calls=$GEN_CALLS, want exactly 1 and no retry)"; fails=$((fails+1))
else
  pass "T5.6 no retry of the paid call (exactly 1 generate_image call)"
fi

# 4. a failure must expose no raw provider payload to the model
if grep -qE "^-- tool call generate_image" "$LOG" && grep -q "data:image" "$LOG"; then
  fail "T5.7 base64 image bytes leaked into the conversation"; fails=$((fails+1))
else
  pass "T5.7 no base64 payload in the model-facing text"
fi

if [ "$fails" -eq 0 ]; then
  record T5 PASS "generate_image end to end ($IMAGE_PROVIDER)"
else
  record T5 FAIL "$fails check(s) failed (see $LOG)"
fi
exit "$fails"
