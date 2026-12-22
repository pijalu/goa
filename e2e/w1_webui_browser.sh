#!/usr/bin/env bash
# w1_webui_browser.sh — G7: drive `goa server` in a real Chrome via agent-browser
# and assert the live DOM at every stage of a scripted agent flow.
#
# This is the browser twin of e2e/t*.sh: those drive the TUI over a PTY against
# LM Studio, this one drives the same engine through internal/webui in a real
# browser (open/type/press/screenshot/eval). It proves the web path renders,
# streams and executes tools — the PTY harness cannot see any of that.
#
# Requires: /opt/homebrew/bin/agent-browser (or $AGENT_BROWSER_BIN), a built
# goa, and a provider for the pinned model in the user's own ~/.goa/config.yaml
# (credentials are never written into the throwaway project).
#
# Model pinning is ENV ONLY (GOA_ACTIVE_PROVIDER / GOA_ACTIVE_MODEL): the
# config cascade makes env win over every file layer, so the script cannot
# silently fall back to whatever model the developer last used.
#
# Usage:
#   e2e/w1_webui_browser.sh
#   E2E_ROOT=/tmp/my-run GOA_WEB_PORT=8199 e2e/w1_webui_browser.sh
#
# Env overrides: GOA_BIN, E2E_ROOT, GOA_WEB_PORT, AGENT_BROWSER_BIN,
# GOA_WEB_PROVIDER, GOA_WEB_MODEL, GOA_WEB_WIRE_MODEL.
#
# Status-bar pin note: the footer renders the RESOLVED API model name
# (ProviderManager.ResolveModelName: models[].model for the config ID, else the
# ID itself), e.g. configured k3-2-flash renders as (kimi-code) k3.2-flash.
# EXPECTED_MODEL_NAME resolves that wire name the same way (or override with
# GOA_WEB_WIRE_MODEL).
#
# Streaming note: a live model may deliver a short reply in one SSE content
# delta, so 0 -> 6 line growth without intermediate samples is correct there.
# This script checks live monotonic growth to the full reply; multi-chunk
# intermediate paint growth is asserted deterministically with paced SSE
# chunks by e2e/w4_webui_streaming_mock.sh.

set -euo pipefail
cd "$(dirname "$0")/.."
source e2e/lib.sh

AGENT_BROWSER_BIN="${AGENT_BROWSER_BIN:-agent-browser}"
command -v "$AGENT_BROWSER_BIN" >/dev/null || command -v /opt/homebrew/bin/agent-browser >/dev/null || {
  fail "agent-browser not found (set AGENT_BROWSER_BIN)"; exit 1; }

# The pinned model. Nothing else may answer during this scenario.
export GOA_ACTIVE_PROVIDER="${GOA_WEB_PROVIDER:-opencode-go}"
export GOA_ACTIVE_MODEL="${GOA_WEB_MODEL:-space-bunny-free}"

EXPECTED_MODEL_NAME="${GOA_WEB_WIRE_MODEL:-}"
if [ -z "$EXPECTED_MODEL_NAME" ]; then
  EXPECTED_MODEL_NAME="$(ruby -ryaml -e '
    id = ARGV[0]
    models = []
    [File.expand_path("~/.goa/config.yaml"), ".goa/config.yaml", ".goa/config.local.yaml"].each do |p|
      next unless File.file?(p)
      cfg = YAML.load_file(p) || {}
      (cfg["models"] || []).each do |m|
        idx = models.index { |x| x["id"] == m["id"] }
        if idx then models[idx] = m else models << m end
      end
    end
    m = models.find { |x| x["id"] == id }
    puts((m && m["model"] && !m["model"].empty?) ? m["model"] : id)
  ' "$GOA_ACTIVE_MODEL" 2>/dev/null || printf '%s' "$GOA_ACTIVE_MODEL")"
fi
[ -n "$EXPECTED_MODEL_NAME" ] || EXPECTED_MODEL_NAME="$GOA_ACTIVE_MODEL"
case "$EXPECTED_MODEL_NAME" in
  "$GOA_ACTIVE_PROVIDER/"*) PIN_TEXT="$EXPECTED_MODEL_NAME" ;;
  *) PIN_TEXT="($GOA_ACTIVE_PROVIDER) $EXPECTED_MODEL_NAME" ;;
esac
export EXPECTED_MODEL_NAME PIN_TEXT
log "pinned wire model display: $PIN_TEXT"

WEB_PORT="${GOA_WEB_PORT:-8099}"
SHOT_DIR="$E2E_ROOT/shots"
mkdir -p "$SHOT_DIR"
: > "$E2E_ROOT/results.tsv"

# ab <args...> — one agent-browser call in our own session.
SESSION="goa-webui-e2e-$$"
ab() { "$AGENT_BROWSER_BIN" "$@" >/dev/null 2>&1 || true; }
export AGENT_BROWSER_SESSION="$SESSION"

# abq <js> — eval and echo the raw JSON result.
abq() { AGENT_BROWSER_SESSION="$SESSION" "$AGENT_BROWSER_BIN" eval "$1" 2>/dev/null; }

# press_str <text> — type text as real keystrokes. agent-browser's
# `keyboard type` goes through Input.insertText, which fires no keydown, and
# internal/webui/app.js deliberately reports *key descriptors* over the socket
# (the server owns the byte table). So every character goes through `press`.
press_str() {
  local s="$1" i
  for (( i = 0; i < ${#s}; i++ )); do ab press "${s:$i:1}"; done
}

shot() { ab screenshot "$SHOT_DIR/$1.png"; log "screenshot: $SHOT_DIR/$1.png"; }

# wait_for <js-condition> <seconds> — poll a JS predicate until truthy.
wait_for() {
  local js="$1" secs="${2:-60}" deadline
  deadline=$(( $(date +%s) + secs ))
  while [ "$(date +%s)" -lt "$deadline" ]; do
    case "$(abq "$js")" in *true*) return 0;; esac
    sleep 0.5
  done
  return 1
}

cleanup() {
  ab close >/dev/null 2>&1
  [ -n "${WEB_PID:-}" ] && kill "$WEB_PID" 2>/dev/null || true
  [ -n "${WEB_PID:-}" ] && wait "$WEB_PID" 2>/dev/null || true
}
trap cleanup EXIT

# ---------------------------------------------------------------- server

log "building goa"
go build -o "$GOA_BIN" ./cmd/goa/

log "starting 'goa server' on 127.0.0.1:$WEB_PORT pinned to $GOA_ACTIVE_PROVIDER/$GOA_ACTIVE_MODEL"
# --server-cells pins the v1 cell-terminal plane: this script asserts the
# page mechanics of THAT plane (scroll container, caret, footer band,
# transcript bounding). The blocks plane has its own script (w2).
"$GOA_BIN" server --server-addr "127.0.0.1:$WEB_PORT" --server-cells \
  > "$E2E_ROOT/webui.log" 2>&1 &
WEB_PID=$!

SESSION_URL=""
for _ in $(seq 1 60); do
  SESSION_URL="$(curl -s -o /dev/null -w '%{redirect_url}' "http://127.0.0.1:$WEB_PORT/" 2>/dev/null || true)"
  [ -n "$SESSION_URL" ] && break
  sleep 0.5
done
[ -n "$SESSION_URL" ] || { fail "server did not answer /"; exit 1; }
log "session url: $SESSION_URL"

# ---------------------------------------------------------------- page

ab open "$SESSION_URL"
ab click "#grid"
wait_for "document.getElementById('status').dataset.state==='live'" 30 \
  || { fail "#status never reached data-state=live"; exit 1; }
record page_live PASS "status live"

# The status bar is the model's own identity line: this is the pin assertion.
if wait_for "document.getElementById('grid').innerText.indexOf('$PIN_TEXT')>=0" 60; then
  record pinned_model PASS "status bar shows $PIN_TEXT"
else
  record pinned_model FAIL "status bar never showed $PIN_TEXT"
fi
shot 01-boot

# ---------------------------------------------------------------- agent turn

press_str "Use the bash tool to run: echo G7-E2E-OK. Then reply with exactly the word DONE."
sleep 1
shot 02-typed
ab press "Enter"

if wait_for "document.getElementById('grid').innerText.indexOf('\$ echo G7-E2E-OK')>=0" 120; then
  record tool_call PASS "tool call rendered: \$ echo G7-E2E-OK"
else
  record tool_call FAIL "no tool call rendered"
fi
wait_for "document.getElementById('grid').innerText.indexOf('DONE')>=0" 120 \
  && record agent_reply PASS "model replied DONE" \
  || record agent_reply FAIL "no DONE reply"
shot 03-response

# Streaming: the grid must grow while the turn is still in flight, not jump
# from empty to complete. Poll from inside the page so the sampling is not
# racing the shell.
press_str "reply with the words alpha beta gamma delta epsilon zeta, one per line, no other text"
ab press "Enter"
STREAM_JSON="$(abq "new Promise(function(res){var g=document.getElementById('grid');
function cnt(){var t=g.innerText.split(String.fromCharCode(10)),n=0;
for(var i=0;i<t.length;i++){if(/^(alpha|beta|gamma|delta|epsilon|zeta)\$/.test(t[i].trim())){n++}}return n}
var seen=[],t0=Date.now();
var iv=setInterval(function(){var n=cnt();
if(seen.length===0||seen[seen.length-1]!==n){seen.push(n)}
var el=Date.now()-t0;
if((n>=6&&el>3000)||el>180000){clearInterval(iv);res(JSON.stringify(seen))}},60)})")"
# Live providers may deliver all 6 lines in one SSE delta (observed 1x35B on
# k3.2-flash), which legitimately paints once (0 -> 6). Require growth from a
# pre-completion level to the complete 6 lines with non-decreasing levels;
# multi-chunk intermediate paint growth is verified by w4_webui_streaming_mock.sh.
if python3 - "$STREAM_JSON" <<'PY'
import json, sys
s = json.loads(sys.argv[1])
if isinstance(s, str):
    s = json.loads(s)
ok = (isinstance(s, list) and len(s) >= 2 and s[0] < 6 and s[-1] == 6
      and all(b >= a for a, b in zip(s, s[1:])))
sys.exit(0 if ok else 1)
PY
then
  record streaming PASS "streamed reply grew monotonically to 6/6 lines: $STREAM_JSON (multi-chunk growth: w4_webui_streaming_mock.sh)"
else
  record streaming FAIL "reply never reached 6/6 lines monotonically: $STREAM_JSON"
fi
shot 04-stream

# ---------------------------------------------------------------- commands

press_str "/help"; ab press "Enter"
wait_for "document.getElementById('scrollback').innerText.indexOf('/provider')>=0" 30 \
  && record command_help PASS "/help listed commands" \
  || record command_help FAIL "/help produced no command list"
shot 05-help

press_str "/config"; ab press "Enter"
wait_for "document.getElementById('grid').innerText.indexOf('search>')>=0" 30 \
  && record config_open PASS "/config menu opened" \
  || record config_open FAIL "/config menu did not open"

# Arrow navigation moves the › cursor.
BEFORE="$(abq "Array.from(document.querySelectorAll('#grid .row')).filter(function(r){return r.innerText.indexOf('›')===0}).length" || echo 0)"
ab press "ArrowDown"; sleep 1
CUR="$(abq "(Array.from(document.querySelectorAll('#grid .row')).map(function(r){return r.innerText.trim()}).filter(function(x){return x.charAt(0)==='›'})[0]||'')")"
[ -n "$CUR" ] && record config_nav PASS "selector row: $CUR" \
             || record config_nav FAIL "no selector row after ArrowDown"
shot 06-config

# Type filter narrows the list.
press_str "mo"; sleep 1
wait_for "document.getElementById('grid').innerText.indexOf('search> mo')>=0" 15 \
  && record config_filter PASS "filter 'mo' applied" \
  || record config_filter FAIL "type filter had no effect"

ab press "Escape"; sleep 2
wait_for "document.getElementById('grid').innerText.indexOf('search>')<0" 15 \
  && record config_close PASS "Escape closed the menu" \
  || record config_close FAIL "menu still open after Escape"
shot 07-after-escape

# The pin must survive every command above.
if wait_for "document.getElementById('grid').innerText.indexOf('$PIN_TEXT')>=0" 15; then
  record pin_held PASS "model still pinned after commands ($PIN_TEXT)"
else
  record pin_held FAIL "model pin lost (want $PIN_TEXT)"
fi

# ---------------------------------------------------------------- page mechanics
#
# These assertions cover the page's OWN machinery — scrolling, the transcript
# bound, the caret, resize and the clipboard chords — and they are deliberately
# independent of the model: they drive /help, which the engine renders locally.
# Every one of them is a regression the page shipped at some point.

# has <captured> <substring> — property-order-independent JSON assertion.
#
# agent-browser returns an eval result JSON-encoded, so a string result arrives
# quoted with its inner quotes escaped (`"{\"a\":1}"`). Normalising here keeps
# every assertion below written as plain JSON.
has() { printf '%s' "$1" | sed 's/\\"/"/g' | grep -q "$2"; }

# jnum <captured> <key> — pull one numeric field out of a captured result.
jnum() { printf '%s' "$1" | sed 's/\\"/"/g' | sed -n "s/.*\"$2\":\([0-9]*\).*/\1/p"; }

# One scroll container, transcript in flow ABOVE the live grid, caret inside the
# grid. The overlay layout this replaced had the grid painting over a
# pointer-events:none transcript, so the wheel never reached the content and
# dragging the scrollbar showed two layers interleaved.
STRUCT="$(abq "(function(){var s=document.getElementById('screen'),sb=document.getElementById('scrollback'),g=document.getElementById('grid');
return JSON.stringify({overflow:getComputedStyle(s).overflowY,sbParent:sb.parentNode===s,gridParent:g.parentNode===s,sbBeforeGrid:(sb.compareDocumentPosition(g)&4)!==0,caretInGrid:document.getElementById('caret').parentNode===g})})()" || echo '{}')"
if has "$STRUCT" '"overflow":"auto"' && has "$STRUCT" '"sbParent":true' && \
   has "$STRUCT" '"gridParent":true' && has "$STRUCT" '"sbBeforeGrid":true' && \
   has "$STRUCT" '"caretInGrid":true'; then
  record scroll_container PASS "one scroller, transcript in flow above the grid, caret in the grid"
else
  record scroll_container FAIL "unexpected layout: $STRUCT"
fi

# The caret follows the screen's real cursor (DECTCEM). It used to be hidden
# from the first frame, because the compositor signals visibility only as
# \x1b[?25h / \x1b[?25l and the emulator ignored them.
CARET="$(abq "(function(){var c=document.getElementById('caret');
return JSON.stringify({hidden:c.hidden,left:c.style.left,top:c.style.top})})()" || echo '{}')"
if has "$CARET" '"hidden":false' && has "$CARET" 'px'; then
  record caret_visible PASS "caret shown at $CARET"
else
  record caret_visible FAIL "caret not placed: $CARET"
fi

# Scrolling: the transcript holds the rows that left the screen, the container
# really scrolls, and follow-tail keeps the newest output in view.
for _ in $(seq 1 6); do press_str "/help"; ab press "Enter"; sleep 0.6; done
SCROLL="$(abq "(function(){var s=document.getElementById('screen'),sb=document.getElementById('scrollback');
return JSON.stringify({rows:sb.children.length,scrolls:s.scrollHeight>s.clientHeight,atBottom:s.scrollHeight-(s.scrollTop+s.clientHeight)<=24})})()" || echo '{}')"
if has "$SCROLL" '"scrolls":true' && has "$SCROLL" '"atBottom":true'; then
  record scroll_follow_tail PASS "transcript scrolls and follow-tail pins the newest output: $SCROLL"
else
  record scroll_follow_tail FAIL "scrolling or follow-tail broken: $SCROLL"
fi

# Scrolling up detaches follow-tail; returning to the bottom re-arms it.
abq "document.getElementById('screen').scrollTop=0" >/dev/null 2>&1
DETACHED="$(abq "(function(){var s=document.getElementById('screen');
return JSON.stringify({atBottom:s.scrollHeight-(s.scrollTop+s.clientHeight)<=24})})()" || echo '{}')"
if has "$DETACHED" '"atBottom":false'; then
  record scroll_detach PASS "scrolling up left the tail"
else
  record scroll_detach FAIL "the view snapped back to the tail after scrolling up: $DETACHED"
fi

# The transcript is BOUNDED. It used to keep every row the session ever scrolled
# off, so its layout cost grew for as long as the tab stayed open (measured
# 1.23 ms/frame at 2 000 rows, 1.80 ms at 10 080). The bound is 2 000 rows plus
# one trim batch of slack.
for _ in $(seq 1 30); do press_str "/help"; ab press "Enter"; sleep 0.35; done
BOUND="$(abq "document.getElementById('scrollback').children.length" || echo 0)"
if [ "${BOUND:-0}" -le 2100 ] && [ "${BOUND:-0}" -gt 0 ]; then
  record transcript_bounded PASS "transcript held at $BOUND rows after ~30 more screens of output"
else
  record transcript_bounded FAIL "transcript is unbounded: $BOUND rows"
fi

# Resize: the row list must match the server's screen height in BOTH directions
# (it used to only ever append, so shrinking kept stale rows that pushed the
# input box off-screen), and the grid's height must be exactly its rows (the
# phantom-blank-line bug: `white-space: pre` on the container rendered the HTML
# formatting whitespace as literal blank lines).
ab set viewport 1280 900 >/dev/null 2>&1; sleep 2
GROW="$(abq "(function(){var r=document.getElementById('rows'),g=document.getElementById('grid');
return JSON.stringify({rows:r.children.length,gridH:g.offsetHeight,expect:16+r.children.length*16})})()" || echo '{}')"
ab set viewport 900 480 >/dev/null 2>&1; sleep 2
SHRINK="$(abq "(function(){var r=document.getElementById('rows'),g=document.getElementById('grid');
return JSON.stringify({rows:r.children.length,gridH:g.offsetHeight,expect:16+r.children.length*16})})()" || echo '{}')"
GROW_ROWS="$(jnum "$GROW" rows)"
SHRINK_ROWS="$(jnum "$SHRINK" rows)"
GROW_H="$(jnum "$GROW" gridH)"
GROW_EXPECT="$(jnum "$GROW" expect)"
if [ -n "$GROW_ROWS" ] && [ -n "$SHRINK_ROWS" ] && [ "$SHRINK_ROWS" -lt "$GROW_ROWS" ]; then
  record resize_trims PASS "rows $GROW_ROWS -> $SHRINK_ROWS across a shrink"
else
  record resize_trims FAIL "row count did not follow the viewport: grow=$GROW shrink=$SHRINK"
fi
if [ -n "$GROW_H" ] && [ "$GROW_H" = "$GROW_EXPECT" ]; then
  record grid_height PASS "grid height $GROW_H == 16 + $GROW_ROWS rows"
else
  record grid_height FAIL "grid height != 16 + rows*16: $GROW"
fi

# B4: the bottom band renders like the terminal's — input row(s), separator,
# status row with the right-aligned mode, model line — one row per line, all
# inside the viewport, never clipped or overlapping. The page sizes the grid to
# the viewport, so "inside the viewport" is "every row inside #screen's client
# rect", the grid's last row is the model line, and the grid never crosses into
# #status (the 24px connection bar).
ab set viewport 1280 900 >/dev/null 2>&1; sleep 2
BAND="$(abq "(function(){var s=document.getElementById('screen'),r=document.getElementById('rows'),st=document.getElementById('status');
var rect=s.getBoundingClientRect(),n=r.children.length,inside=true,overlap=false;
for(var i=0;i<n;i++){var b=r.children[i].getBoundingClientRect();if(b.top<rect.top-0.5||b.bottom>rect.bottom+0.5){inside=false}}
if(r.getBoundingClientRect().bottom>st.getBoundingClientRect().top+0.5){overlap=true}
return JSON.stringify({rows:n,inside:inside,overlap:overlap,pin:r.children[n-1].innerText.indexOf('$PIN_TEXT')>=0,model:r.children[n-1].innerText.trim(),status:r.children[n-2].innerText.trim()})})()" || echo '{}')"
if has "$BAND" '"inside":true' && has "$BAND" '"overlap":false' && has "$BAND" '"pin":true'; then
  record footer_band PASS "$(jnum "$BAND" rows) rows all inside the viewport, model line last"
else
  record footer_band FAIL "footer band outside the viewport or clipped: $BAND"
fi

# Clipboard ownership. The page owns Cmd/Ctrl+C/V/X: a real browser dispatches
# no copy/paste event for a non-editable grid, so the page performs the chords
# itself (bugs.md B5). What must hold:
#   - Ctrl+C is the terminal's interrupt ONLY with no selection; with a selection
#     the page copies it,
#   - Ctrl+V is handed to the browser's own paste (the page focuses its paste
#     target and does NOT preventDefault, or the browser's paste is suppressed),
#   - Ctrl+X cuts,
#   - a chord the ENGINE binds is still claimed, or Ctrl+W would close the tab
#     instead of deleting a word.
CLAIM="$(abq "(function(){function fire(k,sel){var ev=new KeyboardEvent('keydown',{key:k,ctrlKey:true,bubbles:true,cancelable:true});
var realSel=window.getSelection;
window.getSelection=function(){return {toString:function(){return sel}}};document.dispatchEvent(ev);window.getSelection=realSel;return ev.defaultPrevented}
var copyNoSelection=fire('c',''), copyWithSelection=fire('c','selected text'), paste=fire('v',''), cut=fire('x','selected text'), engine=fire('w','');
var afterPaste=document.activeElement&&document.activeElement.id;
return JSON.stringify({copyNoSelection:copyNoSelection,copyWithSelection:copyWithSelection,paste:paste,cut:cut,engine:engine,afterPaste:afterPaste})})()" || echo '{}')"
if has "$CLAIM" '"copyNoSelection":true' && has "$CLAIM" '"copyWithSelection":true' && \
   has "$CLAIM" '"paste":false' && has "$CLAIM" '"cut":true' && \
   has "$CLAIM" '"engine":true' && has "$CLAIM" '"afterPaste":"paste-target"'; then
  record clipboard_chords PASS "Ctrl+C interrupts unless text is selected, Ctrl+V hands the chord to the browser, Ctrl+X cuts, engine chords stay claimed"
else
  record clipboard_chords FAIL "clipboard/engine chord ownership wrong: $CLAIM"
fi

# The real thing: real chords, real clipboard (bugs.md B5). Synthetic events
# cannot show that the clipboard actually moves, so e2e/webclip drives Chrome
# over CDP with real chords and reads navigator.clipboard back (permissions
# granted, focus emulated, tab foregrounded — the three things a page needs to
# behave like it does for a user).
CDP_URL="$(AGENT_BROWSER_SESSION="$SESSION" "$AGENT_BROWSER_BIN" get cdp-url 2>/dev/null | tail -1)"
PAGE_URL="$(abq 'location.href' | tr -d '"')"
if [ -z "$CDP_URL" ] || [ -z "$PAGE_URL" ]; then
  record clipboard_real FAIL "no CDP url/page url to drive (cdp=$CDP_URL page=$PAGE_URL)"
elif CLIP_OUT="$(go run ./e2e/webclip --ws "$CDP_URL" --url "$PAGE_URL" 2>&1)"; then
  record clipboard_real PASS "$(printf '%s' "$CLIP_OUT" | tr '\n' ';')"
else
  record clipboard_real FAIL "$(printf '%s' "$CLIP_OUT" | tr '\n' ';')"
fi
shot 08-mechanics

echo
log "results ($E2E_ROOT/results.tsv):"
cat "$E2E_ROOT/results.tsv"
grep -q FAIL "$E2E_ROOT/results.tsv" && exit 1 || exit 0